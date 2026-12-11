package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"conman-backend/internal/config"
	"conman-backend/pkg/protocol"

	"github.com/go-chi/chi/v5"
)

// fakeEventAgent answers GET /api/events the way the agent is specified to:
// events with seq > after_seq, as a JSON array. It can be told to ignore the
// cursor (to simulate an overlapping response) or to answer 404 (an old agent).
type fakeEventAgent struct {
	mu          sync.Mutex
	events      []protocol.ContainerEvent
	ignoreAfter bool
	notFound    bool
	// object selects the {"events","last_seq","boot_id"} response shape;
	// otherwise the bare-array form is served.
	object    bool
	bootID    string
	hosts     map[string]int
	lastAfter string
	lastToken string
}

func (f *fakeEventAgent) client() *http.Client {
	return &http.Client{Transport: roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.hosts == nil {
			f.hosts = make(map[string]int)
		}
		f.hosts[r.URL.Host]++
		if r.URL.Path != "/api/events" {
			return &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
		}
		f.lastAfter = r.URL.Query().Get("after_seq")
		f.lastToken = r.Header.Get("X-Agent-Token")
		if f.notFound {
			return &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
		}
		after, _ := strconv.ParseUint(f.lastAfter, 10, 64)
		var out []protocol.ContainerEvent
		for _, ev := range f.events {
			if f.ignoreAfter || ev.Seq > after {
				out = append(out, ev)
			}
		}
		var body []byte
		if f.object {
			var maxSeq uint64
			for _, ev := range f.events {
				if ev.Seq > maxSeq {
					maxSeq = ev.Seq
				}
			}
			body, _ = json.Marshal(map[string]any{
				"events":   out,
				"last_seq": maxSeq,
				"boot_id":  f.bootID,
			})
		} else {
			body, _ = json.Marshal(out)
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(string(body))),
			Request:    r,
		}, nil
	})}
}

func pollTestEvents(seqs ...uint64) []protocol.ContainerEvent {
	out := make([]protocol.ContainerEvent, 0, len(seqs))
	for _, s := range seqs {
		out = append(out, protocol.ContainerEvent{Seq: s, Action: "start", ContainerID: "c" + strconv.FormatUint(s, 10)})
	}
	return out
}

func pollTestHandler(t *testing.T, fake *fakeEventAgent) *AgentHandler {
	t.Helper()
	oldConfig := config.AppConfig
	config.AppConfig = &config.Config{
		AgentToken:           "strong-agent-psk-0123456789abcdef",
		AgentScrapeAllowlist: "agent.example.test,push.example.test",
	}
	t.Cleanup(func() { config.AppConfig = oldConfig })
	return &AgentHandler{
		agents: map[string]*AgentState{
			"hybrid-1": {ID: "hybrid-1", Mode: "hybrid", ScrapeURL: "https://agent.example.test:5073", Events: []protocol.ContainerEvent{}},
			"scrape-1": {ID: "scrape-1", Mode: "scrape", ScrapeURL: "https://agent.example.test:5074", Events: []protocol.ContainerEvent{}},
			"push-1":   {ID: "push-1", Mode: "push", ScrapeURL: "https://push.example.test:5073", Events: []protocol.ContainerEvent{}},
			"nourl-1":  {ID: "nourl-1", Mode: "scrape", Events: []protocol.ContainerEvent{}},
		},
		proxyHTTPClient: fake.client(),
	}
}

func (h *AgentHandler) eventsFor(id string) []protocol.ContainerEvent {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return append([]protocol.ContainerEvent(nil), h.agents[id].Events...)
}

func TestEventPollerIngestsOnlyNewEventsAndSkipsPushOnlyAgents(t *testing.T) {
	fake := &fakeEventAgent{events: pollTestEvents(1, 2, 3)}
	h := pollTestHandler(t, fake)

	h.PollAgentEvents(context.Background())
	if got := len(h.eventsFor("hybrid-1")); got != 3 {
		t.Fatalf("first poll ingested %d events, want 3", got)
	}
	if got := h.agents["hybrid-1"].LastSeq; got != 3 {
		t.Errorf("LastSeq = %d, want 3", got)
	}
	if fake.lastAfter != "0" {
		t.Errorf("first poll after_seq = %q, want 0", fake.lastAfter)
	}
	if fake.lastToken != config.AppConfig.AgentToken {
		t.Errorf("poll did not authenticate with the agent PSK")
	}

	// Nothing new: the cursor moves the agent's answer to empty, and nothing is re-ingested.
	h.PollAgentEvents(context.Background())
	if got := len(h.eventsFor("hybrid-1")); got != 3 {
		t.Errorf("idle poll changed event count to %d, want 3", got)
	}
	if fake.lastAfter != "3" {
		t.Errorf("second poll after_seq = %q, want 3", fake.lastAfter)
	}

	if n := fake.hosts["push.example.test:5073"]; n != 0 {
		t.Errorf("push-only agent was polled %d time(s), want 0", n)
	}
	if h.agents["push-1"].LastSeq != 0 || len(h.eventsFor("push-1")) != 0 {
		t.Errorf("push-only agent received polled events")
	}
	if n := fake.hosts["agent.example.test:5074"]; n != 2 {
		t.Errorf("scrape agent polled %d time(s), want 2 (one per round)", n)
	}
}

func TestEventPollerDedupesOverlapAndPushRaces(t *testing.T) {
	fake := &fakeEventAgent{events: pollTestEvents(1, 2, 3)}
	h := pollTestHandler(t, fake)
	h.PollAgentEvents(context.Background())

	// The agent now holds 1..5 and answers ignoring the cursor, so the response
	// overlaps what was already ingested. Seq 4 arrives by push first.
	fake.mu.Lock()
	fake.events = pollTestEvents(1, 2, 3, 4, 5)
	fake.ignoreAfter = true
	fake.mu.Unlock()

	router := chi.NewRouter()
	router.Post("/agents/{id}/events", h.ReceiveEvent)
	body, _ := json.Marshal(pollTestEvents(4)[0])
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/agents/hybrid-1/events", strings.NewReader(string(body))))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("push status = %d, want 202", rec.Code)
	}

	h.PollAgentEvents(context.Background())

	events := h.eventsFor("hybrid-1")
	if len(events) != 5 {
		t.Fatalf("ingested %d events, want exactly 5 (one per seq)", len(events))
	}
	seen := map[uint64]int{}
	for _, ev := range events {
		seen[ev.Seq]++
	}
	for seq := uint64(1); seq <= 5; seq++ {
		if seen[seq] != 1 {
			t.Errorf("seq %d ingested %d times, want 1", seq, seen[seq])
		}
	}
	if h.agents["hybrid-1"].LastSeq != 5 {
		t.Errorf("LastSeq = %d, want 5", h.agents["hybrid-1"].LastSeq)
	}
}

func TestEventPushWithoutSeqIsNeverDeduplicated(t *testing.T) {
	h := &AgentHandler{agents: map[string]*AgentState{
		"old-1": {ID: "old-1", Mode: "push", Events: []protocol.ContainerEvent{}},
	}}
	ev := protocol.ContainerEvent{Action: "start", ContainerID: "c1"}
	if !h.ingestEvent("old-1", ev) || !h.ingestEvent("old-1", ev) {
		t.Fatal("seq 0 events must always be ingested")
	}
	if got := len(h.eventsFor("old-1")); got != 2 {
		t.Errorf("events = %d, want 2", got)
	}
	if h.agents["old-1"].LastSeq != 0 {
		t.Errorf("LastSeq moved on seq 0 events: %d", h.agents["old-1"].LastSeq)
	}
}

func TestEventPollerToleratesOldAgentWithoutEndpoint(t *testing.T) {
	fake := &fakeEventAgent{notFound: true}
	h := pollTestHandler(t, fake)

	h.PollAgentEvents(context.Background())
	h.PollAgentEvents(context.Background())

	if got := len(h.eventsFor("hybrid-1")); got != 0 {
		t.Errorf("events = %d, want 0 from an agent without /api/events", got)
	}
	if !h.pollFailing["hybrid-1"] {
		t.Errorf("unreachable agent should be marked as failing")
	}
}

func TestEventPollerStopsWithContext(t *testing.T) {
	fake := &fakeEventAgent{events: pollTestEvents(1)}
	h := pollTestHandler(t, fake)
	ctx, cancel := context.WithCancel(context.Background())

	done := make(chan struct{})
	go func() {
		h.runEventPoller(ctx, time.Millisecond)
		close(done)
	}()
	time.Sleep(20 * time.Millisecond)
	cancel()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("poller did not stop after context cancellation")
	}
	if got := len(h.eventsFor("hybrid-1")); got != 1 {
		t.Errorf("events = %d, want 1", got)
	}
}

func TestEventPollerAcceptsObjectShapeAndRecordsBootID(t *testing.T) {
	fake := &fakeEventAgent{events: pollTestEvents(1, 2, 3), object: true, bootID: "boot-a"}
	h := pollTestHandler(t, fake)

	h.PollAgentEvents(context.Background())

	if got := len(h.eventsFor("hybrid-1")); got != 3 {
		t.Fatalf("object shape ingested %d events, want 3", got)
	}
	if h.agents["hybrid-1"].LastSeq != 3 {
		t.Errorf("LastSeq = %d, want 3", h.agents["hybrid-1"].LastSeq)
	}
	if h.agents["hybrid-1"].BootID != "boot-a" {
		t.Errorf("BootID = %q, want boot-a", h.agents["hybrid-1"].BootID)
	}
}

func TestEventPollerResetsCursorWhenBootIDChanges(t *testing.T) {
	fake := &fakeEventAgent{events: pollTestEvents(1, 2, 3), object: true, bootID: "boot-a"}
	h := pollTestHandler(t, fake)
	h.PollAgentEvents(context.Background())

	// The agent restarted: its sequence starts over at 1, under the old cursor of 3.
	fake.mu.Lock()
	fake.events = pollTestEvents(1, 2)
	fake.bootID = "boot-b"
	fake.mu.Unlock()

	h.PollAgentEvents(context.Background())

	if fake.lastAfter != "0" {
		t.Errorf("after a boot change the window must be re-requested from 0, last after_seq = %q", fake.lastAfter)
	}
	if got := len(h.eventsFor("hybrid-1")); got != 5 {
		t.Fatalf("events = %d, want 5 (3 from boot-a, 2 from boot-b)", got)
	}
	if h.agents["hybrid-1"].LastSeq != 2 {
		t.Errorf("LastSeq = %d, want 2 after the new boot", h.agents["hybrid-1"].LastSeq)
	}
	if h.agents["hybrid-1"].BootID != "boot-b" {
		t.Errorf("BootID = %q, want boot-b", h.agents["hybrid-1"].BootID)
	}
}

func TestEventPollerBareArrayFallbackKeepsCursorAndNoBootID(t *testing.T) {
	fake := &fakeEventAgent{events: pollTestEvents(1, 2)} // object=false: bare array
	h := pollTestHandler(t, fake)

	h.PollAgentEvents(context.Background())

	if got := len(h.eventsFor("hybrid-1")); got != 2 {
		t.Fatalf("bare array ingested %d events, want 2", got)
	}
	if h.agents["hybrid-1"].BootID != "" {
		t.Errorf("BootID = %q, want empty for a bare array", h.agents["hybrid-1"].BootID)
	}
	if h.agents["hybrid-1"].LastSeq != 2 {
		t.Errorf("LastSeq = %d, want 2", h.agents["hybrid-1"].LastSeq)
	}
}

func TestPushWithNewBootIDResetsCursor(t *testing.T) {
	h := &AgentHandler{agents: map[string]*AgentState{
		"hybrid-1": {ID: "hybrid-1", Mode: "hybrid", LastSeq: 5, BootID: "boot-a", Events: []protocol.ContainerEvent{}},
	}}

	newBoot := protocol.ContainerEvent{Seq: 1, Action: "start", ContainerID: "c1",
		Attributes: map[string]string{"boot_id": "boot-b"}}
	if !h.ingestEvent("hybrid-1", newBoot) {
		t.Fatal("event from a new boot must be ingested even though its seq is below the old cursor")
	}
	if h.agents["hybrid-1"].LastSeq != 1 || h.agents["hybrid-1"].BootID != "boot-b" {
		t.Errorf("after push: LastSeq=%d BootID=%q, want 1 and boot-b", h.agents["hybrid-1"].LastSeq, h.agents["hybrid-1"].BootID)
	}
	if h.ingestEvent("hybrid-1", newBoot) {
		t.Error("the same event pushed twice must be deduplicated")
	}
}
