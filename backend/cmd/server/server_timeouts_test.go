package main

import (
	"net/http"
	"testing"
	"time"

	"conman-backend/internal/api"
)

// TestHTTPServerWriteTimeoutClearsAgentGitBudget guards the outer link of the
// proxy chain. The listener used to run a global 30s WriteTimeout, which
// severed the connection while the agent was still inside its own 120s git
// budget — the client-side fix alone would not have helped. If someone pastes
// `WriteTimeout: 30 * time.Second` back into main(), this fails.
func TestHTTPServerWriteTimeoutClearsAgentGitBudget(t *testing.T) {
	const agentGitBudget = 120 * time.Second

	srv := newHTTPServer("0", http.NotFoundHandler())

	if srv.WriteTimeout <= agentGitBudget {
		t.Errorf("WriteTimeout = %s, want > agent git budget %s; the listener would cut a healthy clone response",
			srv.WriteTimeout, agentGitBudget)
	}
	// The proxy must still be the hop that reports the failure, so the
	// listener has to be the more patient of the two.
	if srv.WriteTimeout <= api.AgentProxyLongTimeout {
		t.Errorf("WriteTimeout = %s, want > proxy long budget %s so the proxy error wins",
			srv.WriteTimeout, api.AgentProxyLongTimeout)
	}
	// ReadTimeout bounds request-body reads too, and the import archive upload
	// rides the same connection as the commit that follows it.
	if srv.ReadTimeout <= agentGitBudget {
		t.Errorf("ReadTimeout = %s, want > agent git budget %s", srv.ReadTimeout, agentGitBudget)
	}
	// Replacing a small WriteTimeout with no bound at all would be the wrong
	// fix; header parsing stays bounded against slow-loris clients.
	if srv.ReadHeaderTimeout <= 0 {
		t.Error("ReadHeaderTimeout must stay bounded")
	}
	if srv.IdleTimeout <= 0 {
		t.Error("IdleTimeout must stay bounded")
	}
}
