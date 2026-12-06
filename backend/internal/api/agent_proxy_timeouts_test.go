package api

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"conman-backend/internal/config"

	"github.com/go-chi/chi/v5"
)

// agentGitBudget mirrors the agent's own git timeout
// (agent/internal/stack/gitrepo.go DefaultGitTimeout). It is duplicated rather
// than imported because agent/ and backend/ are separate Go modules. The
// control plane has to sit *above* this number, otherwise the proxy cancels a
// clone the agent is still happily running — the bug these tests exist for.
const agentGitBudget = 120 * time.Second

func withAgentTestConfig(t *testing.T) {
	t.Helper()
	oldConfig := config.AppConfig
	config.AppConfig = &config.Config{
		AgentToken:           "strong-agent-psk-0123456789abcdef",
		AgentScrapeAllowlist: "agent.example.test",
	}
	t.Cleanup(func() { config.AppConfig = oldConfig })
}

// observedProxyClient is the budget the proxy actually chose for a request.
// Both numbers are captured at selection time, before the stub transport
// replaces the real one, so they describe the production client and not the fake.
type observedProxyClient struct {
	timeout               time.Duration
	responseHeaderTimeout time.Duration
}

// newTimeoutProbeHandler returns a handler that records the client the proxy
// actually selected and then swaps that client's transport for a stub. The
// probe runs on the production fallback path — proxyHTTPClient stays nil
// exactly as it is in production — so the assertions describe the real
// selection logic without dialling out or weakening the SSRF guard.
func newTimeoutProbeHandler(t *testing.T, seen *observedProxyClient) *AgentHandler {
	t.Helper()
	return &AgentHandler{
		agents: map[string]*AgentState{
			"agent-1": {
				ID:        "agent-1",
				Name:      "test-agent",
				ScrapeURL: "https://agent.example.test:5073",
			},
		},
		proxyClientProbe: func(client *http.Client) {
			seen.timeout = client.Timeout
			seen.responseHeaderTimeout = agentProxyResponseHeaderTimeout(client)
			client.Transport = roundTripperFunc(func(r *http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"success":true}`)),
					Request:    r,
				}, nil
			})
		},
	}
}

type proxyRouteCase struct {
	name    string
	method  string
	pattern string
	path    string
	call    func(*AgentHandler, http.ResponseWriter, *http.Request)
}

func runProxyRouteCase(t *testing.T, tc proxyRouteCase) observedProxyClient {
	t.Helper()
	var seen observedProxyClient
	h := newTimeoutProbeHandler(t, &seen)

	r := chi.NewRouter()
	r.Method(tc.method, tc.pattern, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		tc.call(h, w, req)
	}))

	rec := httptest.NewRecorder()
	var body io.Reader
	if tc.method != http.MethodGet {
		body = strings.NewReader(`{}`)
	}
	r.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, body))
	if rec.Code != http.StatusOK {
		t.Fatalf("%s: status = %d, want 200: %s", tc.name, rec.Code, rec.Body.String())
	}
	if seen.timeout == 0 {
		t.Fatalf("%s: proxy never selected a client", tc.name)
	}
	return seen
}

// TestStackImportExportUsesLongProxyClient is the regression test for the
// original defect: the stack import / export / git-push handlers were proxied
// with the 30s client, which is shorter than the agent's own 120s git budget,
// so the control plane cancelled healthy clones and pushes. Reverting any of
// these handlers from proxyLongRequest back to proxyRequest fails this test.
func TestStackImportExportUsesLongProxyClient(t *testing.T) {
	withAgentTestConfig(t)

	cases := []proxyRouteCase{
		{"ProxyImportStackArchive", http.MethodPost, "/agents/{id}/stacks/import/archive", "/agents/agent-1/stacks/import/archive",
			func(h *AgentHandler, w http.ResponseWriter, r *http.Request) { h.ProxyImportStackArchive(w, r) }},
		{"ProxyImportStackDirectory", http.MethodPost, "/agents/{id}/stacks/import/directory", "/agents/agent-1/stacks/import/directory",
			func(h *AgentHandler, w http.ResponseWriter, r *http.Request) { h.ProxyImportStackDirectory(w, r) }},
		{"ProxyImportStackGit", http.MethodPost, "/agents/{id}/stacks/import/git", "/agents/agent-1/stacks/import/git",
			func(h *AgentHandler, w http.ResponseWriter, r *http.Request) { h.ProxyImportStackGit(w, r) }},
		{"ProxyCommitStackImport", http.MethodPost, "/agents/{id}/stacks/import/commit", "/agents/agent-1/stacks/import/commit",
			func(h *AgentHandler, w http.ResponseWriter, r *http.Request) { h.ProxyCommitStackImport(w, r) }},
		{"ProxyExportStackArchive", http.MethodGet, "/agents/{id}/stacks/{stackName}/export/archive", "/agents/agent-1/stacks/my-web/export/archive",
			func(h *AgentHandler, w http.ResponseWriter, r *http.Request) { h.ProxyExportStackArchive(w, r) }},
		{"ProxyExportStackGit", http.MethodPost, "/agents/{id}/stacks/{stackName}/export/git", "/agents/agent-1/stacks/my-web/export/git",
			func(h *AgentHandler, w http.ResponseWriter, r *http.Request) { h.ProxyExportStackGit(w, r) }},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			client := runProxyRouteCase(t, tc)

			if client.timeout <= agentGitBudget {
				t.Errorf("client.Timeout = %s, want > agent git budget %s; the proxy would cancel a healthy clone",
					client.timeout, agentGitBudget)
			}
			// The transport header budget matters on its own: an agent that is
			// cloning has not sent response headers yet, so a low
			// ResponseHeaderTimeout cancels exactly what the long client exists
			// to allow, no matter how large client.Timeout is.
			if client.responseHeaderTimeout <= agentGitBudget {
				t.Errorf("ResponseHeaderTimeout = %s, want > agent git budget %s; the transport aborts before the agent answers",
					client.responseHeaderTimeout, agentGitBudget)
			}
		})
	}
}

// TestSystemDFUsesLongProxyClient covers the same defect one page over. Disk
// usage looks like a read but is a full `du` walk of every volume, so it is
// bounded by the size of the host's storage, not by ConMan: 10s for ~70 volumes
// on a dev machine and easily minutes on a real fleet host. On the short client
// the control plane aborted healthy scans at 15s, and since the Volumes page
// treats a failed df as "sizes unknown", the operator just saw N/A forever with
// a perfectly valid licence. Reverting ProxySystemDF to proxyRequest fails this.
func TestSystemDFUsesLongProxyClient(t *testing.T) {
	withAgentTestConfig(t)

	client := runProxyRouteCase(t, proxyRouteCase{
		"ProxySystemDF", http.MethodGet, "/agents/{id}/system/df", "/agents/agent-1/system/df",
		func(h *AgentHandler, w http.ResponseWriter, r *http.Request) { h.ProxySystemDF(w, r) },
	})

	if client.timeout <= agentGitBudget {
		t.Errorf("client.Timeout = %s, want > %s; a disk scan on a busy host outruns that",
			client.timeout, agentGitBudget)
	}
	if client.responseHeaderTimeout <= agentGitBudget {
		t.Errorf("ResponseHeaderTimeout = %s, want > %s; df sends no headers until the whole scan is done",
			client.responseHeaderTimeout, agentGitBudget)
	}
}

// TestOrdinaryAgentCallsKeepShortProxyClient keeps the fix honest: widening the
// budget for import/export must not quietly widen it everywhere. A status or
// list read against a wedged agent still has to fail in seconds.
func TestOrdinaryAgentCallsKeepShortProxyClient(t *testing.T) {
	withAgentTestConfig(t)

	cases := []proxyRouteCase{
		{"ProxyListStacks", http.MethodGet, "/agents/{id}/stacks", "/agents/agent-1/stacks",
			func(h *AgentHandler, w http.ResponseWriter, r *http.Request) { h.ProxyListStacks(w, r) }},
		{"ProxyExportStackSummary", http.MethodGet, "/agents/{id}/stacks/{stackName}/export/summary", "/agents/agent-1/stacks/my-web/export/summary",
			func(h *AgentHandler, w http.ResponseWriter, r *http.Request) { h.ProxyExportStackSummary(w, r) }},
		{"ProxyGetStackConfig", http.MethodGet, "/agents/{id}/stacks/{stackName}/config", "/agents/agent-1/stacks/my-web/config",
			func(h *AgentHandler, w http.ResponseWriter, r *http.Request) { h.ProxyGetStackConfig(w, r) }},
		{"ProxyGetStackConfigFile", http.MethodGet, "/agents/{id}/stacks/{stackName}/config/file", "/agents/agent-1/stacks/my-web/config/file?path=nginx%2Fnginx.conf",
			func(h *AgentHandler, w http.ResponseWriter, r *http.Request) { h.ProxyGetStackConfigFile(w, r) }},
		{"ProxyInspectContainer", http.MethodGet, "/agents/{id}/containers/{containerId}/inspect", "/agents/agent-1/containers/abc123/inspect",
			func(h *AgentHandler, w http.ResponseWriter, r *http.Request) { h.ProxyInspectContainer(w, r) }},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			client := runProxyRouteCase(t, tc)

			if client.timeout > agentProxyShortTimeout {
				t.Errorf("client.Timeout = %s, want <= %s; reads must keep failing fast",
					client.timeout, agentProxyShortTimeout)
			}
			if client.responseHeaderTimeout > agentProxyShortHeaderTimeout {
				t.Errorf("ResponseHeaderTimeout = %s, want <= %s", client.responseHeaderTimeout, agentProxyShortHeaderTimeout)
			}
		})
	}
}

// TestLongAndShortProxyClientsAreDistinct exercises the seam directly, so the
// two budgets cannot collapse back into one client if someone routes both
// paths through the same call again.
func TestLongAndShortProxyClientsAreDistinct(t *testing.T) {
	withAgentTestConfig(t)

	longClient := probeClientFor(t, true)
	shortClient := probeClientFor(t, false)

	if longClient.timeout <= shortClient.timeout {
		t.Errorf("long client Timeout = %s, want > short client Timeout %s", longClient.timeout, shortClient.timeout)
	}
	if longClient.responseHeaderTimeout <= shortClient.responseHeaderTimeout {
		t.Errorf("long ResponseHeaderTimeout = %s, want > short %s",
			longClient.responseHeaderTimeout, shortClient.responseHeaderTimeout)
	}
}

func probeClientFor(t *testing.T, longRunning bool) observedProxyClient {
	t.Helper()
	var seen observedProxyClient
	h := newTimeoutProbeHandler(t, &seen)

	r := chi.NewRouter()
	r.Get("/agents/{id}/stacks", func(w http.ResponseWriter, req *http.Request) {
		h.proxyRequestWithClient(w, req, http.MethodGet, "/api/stacks", nil, longRunning)
	})
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/agents/agent-1/stacks", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if seen.timeout == 0 {
		t.Fatal("proxy never selected a client")
	}
	return seen
}

// TestProxyBudgetsBracketAgentBudget states the invariant the whole chain
// depends on, expressed against the agent's budget rather than against the
// constants themselves: the long path outlives the agent's git work, the short
// path still gives up well before it.
func TestProxyBudgetsBracketAgentBudget(t *testing.T) {
	target, err := url.Parse("https://agent.example.test:5073")
	if err != nil {
		t.Fatal(err)
	}

	longClient := newAgentProxyClient(target, "agent.example.test", false, true)
	defer longClient.CloseIdleConnections()
	if longClient.Timeout <= agentGitBudget {
		t.Errorf("long client Timeout = %s, want > %s", longClient.Timeout, agentGitBudget)
	}
	if got := agentProxyResponseHeaderTimeout(longClient); got <= agentGitBudget {
		t.Errorf("long client ResponseHeaderTimeout = %s, want > %s", got, agentGitBudget)
	}

	shortClient := newAgentProxyClient(target, "agent.example.test", false, false)
	defer shortClient.CloseIdleConnections()
	if shortClient.Timeout >= agentGitBudget {
		t.Errorf("short client Timeout = %s, want < agent budget %s so reads still fail fast", shortClient.Timeout, agentGitBudget)
	}
}
