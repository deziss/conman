package api

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"conman-backend/internal/config"

	"github.com/go-chi/chi/v5"
)

// lifecycleAgent records what reached the agent and answers with a fixed
// response, so the proxy's path, body and status handling can be checked.
type lifecycleAgent struct {
	method, path, body, token string
	calls, refreshes          int
	status                    int
	respBody                  string
}

func (a *lifecycleAgent) client() *http.Client {
	return &http.Client{Transport: roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/api/refresh" {
			// Post-mutation state refresh, not the proxied call under test.
			a.refreshes++
		} else {
			a.calls++
			a.method = r.Method
			a.path = r.URL.RequestURI()
			a.token = r.Header.Get("X-Agent-Token")
			b, _ := io.ReadAll(r.Body)
			a.body = string(b)
		}
		status := a.status
		if status == 0 {
			status = http.StatusOK
		}
		return &http.Response{
			StatusCode: status,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(a.respBody)),
			Request:    r,
		}, nil
	})}
}

func lifecycleRouter(h *AgentHandler, allowed map[string]bool) chi.Router {
	perm := func(obj, act string) func(http.Handler) http.Handler {
		return func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if !allowed[obj+":"+act] {
					http.Error(w, "forbidden", http.StatusForbidden)
					return
				}
				next.ServeHTTP(w, r)
			})
		}
	}
	r := chi.NewRouter()
	h.RegisterRoutes(r, perm)
	return r
}

func lifecycleHandler(t *testing.T, agent *lifecycleAgent) *AgentHandler {
	t.Helper()
	oldConfig := config.AppConfig
	config.AppConfig = &config.Config{
		AgentToken:           "strong-agent-psk-0123456789abcdef",
		AgentScrapeAllowlist: "agent.example.test",
	}
	t.Cleanup(func() { config.AppConfig = oldConfig })
	return &AgentHandler{
		agents: map[string]*AgentState{
			"agent-1": {ID: "agent-1", Name: "host", Mode: "scrape", ScrapeURL: "https://agent.example.test:5073"},
		},
		proxyHTTPClient: agent.client(),
	}
}

func TestContainerLifecycleRoutesProxyToAgent(t *testing.T) {
	tests := []struct {
		name      string
		method    string
		path      string
		body      string
		wantAgent string
		wantBody  string
	}{
		{"kill with signal", http.MethodPost, "/agents/agent-1/containers/c1/kill", `{"signal":"SIGTERM"}`,
			"/api/containers/kill?id=c1", `{"signal":"SIGTERM"}`},
		{"kill without body", http.MethodPost, "/agents/agent-1/containers/c1/kill", ``,
			"/api/containers/kill?id=c1", ``},
		{"pause", http.MethodPost, "/agents/agent-1/containers/c1/pause", ``,
			"/api/containers/pause?id=c1", ``},
		{"unpause", http.MethodPost, "/agents/agent-1/containers/c1/unpause", ``,
			"/api/containers/unpause?id=c1", ``},
		{"create", http.MethodPost, "/agents/agent-1/containers/create", `{"name":"web","image":"nginx"}`,
			"/api/containers/create", `{"name":"web","image":"nginx"}`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			agent := &lifecycleAgent{status: http.StatusOK, respBody: `{"success":true}`}
			h := lifecycleHandler(t, agent)
			router := lifecycleRouter(h, map[string]bool{"containers:write": true})

			req := httptest.NewRequest(tt.method, tt.path, strings.NewReader(tt.body))
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
			}
			if agent.calls != 1 {
				t.Fatalf("agent calls = %d, want 1", agent.calls)
			}
			if agent.refreshes != 1 {
				t.Errorf("agent refreshes = %d, want 1 after a successful mutation", agent.refreshes)
			}
			if agent.method != http.MethodPost || agent.path != tt.wantAgent {
				t.Errorf("agent request = %s %s, want POST %s", agent.method, agent.path, tt.wantAgent)
			}
			if agent.body != tt.wantBody {
				t.Errorf("agent body = %q, want %q (must pass through unchanged)", agent.body, tt.wantBody)
			}
			if agent.token != config.AppConfig.AgentToken {
				t.Errorf("X-Agent-Token not set from configured PSK")
			}
		})
	}
}

func TestContainerLifecycleRoutesRequireContainersWrite(t *testing.T) {
	for _, path := range []string{
		"/agents/agent-1/containers/c1/kill",
		"/agents/agent-1/containers/c1/pause",
		"/agents/agent-1/containers/c1/unpause",
		"/agents/agent-1/containers/create",
	} {
		t.Run(path, func(t *testing.T) {
			agent := &lifecycleAgent{status: http.StatusOK, respBody: `{}`}
			h := lifecycleHandler(t, agent)
			// A read-only role holds containers:read but not containers:write.
			router := lifecycleRouter(h, map[string]bool{"containers:read": true})

			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{}`)))
			if rec.Code != http.StatusForbidden {
				t.Fatalf("status = %d, want 403 for read-only role", rec.Code)
			}
			if agent.calls != 0 {
				t.Errorf("forbidden request reached the agent %d time(s)", agent.calls)
			}
		})
	}
}

func TestContainerLifecycleRoutesPassThroughAgent501(t *testing.T) {
	const body = `{"error":"not supported","capability":"container.pause","reason":"containerd pause is not implemented"}`
	agent := &lifecycleAgent{status: http.StatusNotImplemented, respBody: body}
	h := lifecycleHandler(t, agent)
	router := lifecycleRouter(h, map[string]bool{"containers:write": true})

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/agents/agent-1/containers/c1/pause", nil))

	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("status = %d, want 501 passed through", rec.Code)
	}
	if rec.Body.String() != body {
		t.Errorf("body = %s, want agent body unchanged", rec.Body.String())
	}
}
