package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"sync"
	"time"

	"conman-backend/internal/config"
	"conman-backend/pkg/protocol"
)

// eventPollInterval is how often scrape and hybrid agents are asked for events
// they have not yet delivered.
const eventPollInterval = 5 * time.Second

// eventPollMaxBytes bounds one poll response. Agents keep a ring of a few
// thousand events, so this is generous while still refusing a runaway body.
const eventPollMaxBytes = 4 << 20

// RunEventPoller polls scrape and hybrid agents for runtime events every
// eventPollInterval until ctx is done. Push-only agents are never polled.
func (h *AgentHandler) RunEventPoller(ctx context.Context) {
	h.runEventPoller(ctx, eventPollInterval)
}

func (h *AgentHandler) runEventPoller(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			h.PollAgentEvents(ctx)
		}
	}
}

// PollAgentEvents performs one polling round over every scrape or hybrid agent
// that has a ScrapeURL. Agents are polled concurrently so one unreachable host
// does not delay the others, and the round returns only when every poll has
// finished.
func (h *AgentHandler) PollAgentEvents(ctx context.Context) {
	type target struct{ id, scrapeURL string }
	var targets []target
	h.mu.RLock()
	for id, a := range h.agents {
		if (a.Mode == "scrape" || a.Mode == "hybrid") && a.ScrapeURL != "" {
			targets = append(targets, target{id: id, scrapeURL: a.ScrapeURL})
		}
	}
	h.mu.RUnlock()

	type result struct {
		id       string
		ingested int
		err      error
	}
	results := make(chan result, len(targets))
	var wg sync.WaitGroup
	for _, t := range targets {
		wg.Add(1)
		go func(id, scrapeURL string) {
			defer wg.Done()
			n, err := h.pollAgentEvents(ctx, id, scrapeURL)
			results <- result{id: id, ingested: n, err: err}
		}(t.id, t.scrapeURL)
	}
	wg.Wait()
	close(results)

	// Failure logging is edge-triggered: an agent that stays unreachable is
	// logged once, not once per tick.
	if h.pollFailing == nil {
		h.pollFailing = make(map[string]bool)
	}
	for r := range results {
		if r.err != nil {
			if !h.pollFailing[r.id] {
				log.Printf("Event poll failed for agent %s: %v", shortID(r.id), r.err)
			}
			h.pollFailing[r.id] = true
			continue
		}
		if h.pollFailing[r.id] {
			log.Printf("Event poll recovered for agent %s", shortID(r.id))
			delete(h.pollFailing, r.id)
		}
	}
}

// eventsResponse is the body of GET /api/events. Agents answer with an object;
// a bare array (no boot_id) is still accepted so an older agent keeps working.
type eventsResponse struct {
	Events []protocol.ContainerEvent `json:"events"`
	BootID string                    `json:"boot_id"`
}

// decodeEventsResponse accepts either {"events":[...],"last_seq":N,"boot_id":"..."}
// or a bare [...] array, which carries no boot_id.
func decodeEventsResponse(body []byte) (eventsResponse, error) {
	trimmed := bytes.TrimLeft(body, " \t\r\n")
	if len(trimmed) > 0 && trimmed[0] == '[' {
		var events []protocol.ContainerEvent
		if err := json.Unmarshal(trimmed, &events); err != nil {
			return eventsResponse{}, err
		}
		return eventsResponse{Events: events}, nil
	}
	var out eventsResponse
	if err := json.Unmarshal(trimmed, &out); err != nil {
		return eventsResponse{}, err
	}
	return out, nil
}

// pollAgentEvents fetches GET {ScrapeURL}/api/events?after_seq=N for one agent
// and ingests what it returns in sequence order. The server-side LastSeq is the
// cursor; ingestEvent drops anything at or below it, so a response that
// overlaps an earlier one, or a push that raced the poll, is harmless.
//
// If the response reports a different boot_id, the agent restarted. LastSeq is
// reset and the same window is requested again from 0, so events from the new
// boot are not skipped because their sequence numbers fall under the old cursor.
func (h *AgentHandler) pollAgentEvents(ctx context.Context, agentID, scrapeURL string) (int, error) {
	for attempt := 0; attempt < 2; attempt++ {
		h.mu.RLock()
		agent, ok := h.agents[agentID]
		var after uint64
		if ok {
			after = agent.LastSeq
		}
		h.mu.RUnlock()
		if !ok {
			return 0, nil
		}

		resp, err := h.fetchAgentEvents(ctx, scrapeURL, after)
		if err != nil {
			return 0, err
		}
		if h.observeBootID(agentID, resp.BootID) && after != 0 {
			continue
		}

		events := resp.Events
		sort.SliceStable(events, func(i, j int) bool { return events[i].Seq < events[j].Seq })
		ingested := 0
		for _, ev := range events {
			if h.ingestEvent(agentID, ev) {
				ingested++
			}
		}
		return ingested, nil
	}
	return 0, nil
}

// observeBootID stores the agent's boot_id and reports whether it changed. A
// change resets LastSeq to 0. An empty boot_id (bare-array agents) is ignored.
func (h *AgentHandler) observeBootID(agentID, bootID string) bool {
	if bootID == "" {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	agent, ok := h.agents[agentID]
	if !ok || agent.BootID == bootID {
		return false
	}
	agent.BootID = bootID
	agent.LastSeq = 0
	return true
}

// fetchAgentEvents performs one GET /api/events?after_seq=N request.
func (h *AgentHandler) fetchAgentEvents(ctx context.Context, scrapeURL string, after uint64) (eventsResponse, error) {
	token, allowlist, allowInsecureHTTP := currentAgentSecurityConfig()
	if !config.IsStrongAgentToken(token) {
		return eventsResponse{}, fmt.Errorf("agent authentication is not configured")
	}
	query := url.Values{"after_seq": {strconv.FormatUint(after, 10)}}
	target, err := buildAgentTargetURL(scrapeURL, "/api/events", query, allowlist, allowInsecureHTTP)
	if err != nil {
		return eventsResponse{}, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return eventsResponse{}, err
	}
	req.Header.Set("X-Agent-Token", token)
	req.Header.Set("Accept", "application/json")

	client := h.proxyHTTPClient
	if client == nil {
		client = newAgentProxyClient(target, allowlist, allowInsecureHTTP, false)
	}
	resp, err := client.Do(req)
	if err != nil {
		return eventsResponse{}, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return eventsResponse{}, fmt.Errorf("agent answered %d for /api/events", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, eventPollMaxBytes))
	if err != nil {
		return eventsResponse{}, fmt.Errorf("read /api/events: %w", err)
	}
	out, err := decodeEventsResponse(body)
	if err != nil {
		return eventsResponse{}, fmt.Errorf("decode /api/events: %w", err)
	}
	return out, nil
}

func shortID(id string) string {
	return id[:min(len(id), 8)]
}
