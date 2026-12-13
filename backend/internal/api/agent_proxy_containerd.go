package api

import (
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"conman-backend/internal/config"
)

// containerdSetupStreamTimeout bounds a containerd install end to end. It is the
// longest budget in the proxy chain because the work is a download, an
// extraction and a service registration on a remote machine.
const containerdSetupStreamTimeout = 15 * time.Minute

// ProxyContainerdStatus reads the agent's base-metal / containerd verdict. It is
// a plain read and reuses the standard proxy path.
func (h *AgentHandler) ProxyContainerdStatus(w http.ResponseWriter, r *http.Request) {
	h.proxyRequest(w, r, "GET", "/api/system/containerd/status")
}

// ProxyContainerdSetup streams the agent's NDJSON install progress to the caller.
//
// It can use neither proxyMutation (which buffers the whole body so it can
// refresh state afterwards) nor proxyLongMutation (which copies without
// flushing, so the browser would get the transcript only at the end). It
// performs the same SSRF-checked agent request and copies the body chunk by
// chunk, flushing each one, which is what keeps the progress live.
func (h *AgentHandler) ProxyContainerdSetup(w http.ResponseWriter, r *http.Request) {
	agentID := chi.URLParam(r, "id")
	user := getUserEmail(r)
	if h.Activity != nil {
		// Audit: the user action row plus a host-level activity entry, written
		// before the work starts so an install that wedges the agent is still
		// attributable.
		h.Activity.RecordUserAction(user, agentID, "", "", "host.containerd_setup")
		go h.Activity.RecordActivity(agentID, "", "host", "containerd_setup", "warning", "", "",
			"user:"+user, "user", fmt.Sprintf("User %s started a containerd install on host %s", user, agentID), "", "", nil, time.Now())
	}

	req, client, cleanup, ok := h.buildStreamRequest(w, r, "POST", "/api/system/containerd/setup")
	if !ok {
		return
	}
	defer cleanup()

	sr := &statusRecorder{ResponseWriter: w}
	if err := streamAgentResponse(client, req, sr); err != nil {
		log.Printf("containerd setup stream failed for agent %s: %v", agentID, err)
	}

	outcome := "completed"
	if !isSuccessStatus(sr.status) {
		outcome = fmt.Sprintf("ended with status %d", sr.status)
	}
	// A completed install changes what the host looks like, so refresh in the
	// background exactly like the other long mutations do.
	if isSuccessStatus(sr.status) {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), agentRefreshTimeout)
			defer cancel()
			if err := h.refreshAgent(ctx, agentID); err != nil {
				log.Printf("Agent refresh after containerd setup failed for agent %s: %v", agentID, err)
			}
		}()
	}
	if h.Activity != nil {
		level := "info"
		if !isSuccessStatus(sr.status) {
			level = "warning"
		}
		go h.Activity.RecordActivity(agentID, "", "host", "containerd_setup", level, "", "",
			"user:"+user, "user", fmt.Sprintf("User %s: containerd install %s", user, outcome), "", "", nil, time.Now())
	}
}

// buildStreamRequest constructs the outbound agent request exactly the way
// proxyRequestWithClient does — registered agent, scrape-URL allowlist,
// X-Agent-Token, header subset — and returns it ready to send plus the context
// cancel func. Errors are already written to w when ok is false.
func (h *AgentHandler) buildStreamRequest(w http.ResponseWriter, r *http.Request, method, targetPath string) (*http.Request, *http.Client, func(), bool) {
	agentID := chi.URLParam(r, "id")

	h.mu.RLock()
	registeredAgent, exists := h.agents[agentID]
	var agent AgentState
	if exists {
		agent = *registeredAgent
	}
	h.mu.RUnlock()

	if !exists {
		http.Error(w, "Agent not found", http.StatusNotFound)
		return nil, nil, nil, false
	}

	token, allowlist, allowInsecureHTTP := currentAgentSecurityConfig()
	if !config.IsStrongAgentToken(token) {
		http.Error(w, "Agent authentication is not configured", http.StatusServiceUnavailable)
		return nil, nil, nil, false
	}
	targetURL, err := buildAgentTargetURL(agent.ScrapeURL, targetPath, r.URL.Query(), allowlist, allowInsecureHTTP)
	if err != nil {
		http.Error(w, "Agent scrape URL is not allowed", http.StatusBadGateway)
		return nil, nil, nil, false
	}

	ctx, cancel := context.WithTimeout(r.Context(), containerdSetupStreamTimeout)
	req, err := http.NewRequestWithContext(ctx, method, targetURL.String(), r.Body)
	if err != nil {
		cancel()
		http.Error(w, "Invalid agent proxy request", http.StatusInternalServerError)
		return nil, nil, nil, false
	}
	for _, header := range []string{"Content-Type", "Accept"} {
		for _, value := range r.Header.Values(header) {
			req.Header.Add(header, value)
		}
	}
	req.Header.Set("X-Agent-Token", token)

	return req, newAgentProxyClient(targetURL, allowlist, allowInsecureHTTP, true), cancel, true
}

// streamAgentResponse sends req and copies the response to w, flushing after
// every chunk so an NDJSON progress stream stays live end to end.
func streamAgentResponse(client *http.Client, req *http.Request, w http.ResponseWriter) error {
	resp, err := client.Do(req)
	if err != nil {
		log.Printf("Agent stream request failed: %v", err)
		http.Error(w, "Failed to contact agent", http.StatusBadGateway)
		return err
	}
	defer resp.Body.Close()

	// Same response-header allowlist as the ordinary proxy: a compromised agent
	// must not inject Set-Cookie or caching headers under the dashboard origin.
	for _, k := range proxiedResponseHeaders {
		if v := resp.Header.Values(k); len(v) > 0 {
			w.Header()[k] = v
		}
	}
	if ct := resp.Header.Get("Content-Type"); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(resp.StatusCode)

	flusher, _ := w.(http.Flusher)
	buf := make([]byte, 4096)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return werr
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
		if rerr == io.EOF {
			return nil
		}
		if rerr != nil {
			return rerr
		}
	}
}
