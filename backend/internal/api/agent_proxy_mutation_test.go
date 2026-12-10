package api

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"conman-backend/internal/config"
	"conman-backend/internal/models"
	"conman-backend/pkg/protocol"

	"github.com/glebarez/sqlite"
	"github.com/go-chi/chi/v5"
	"gorm.io/gorm"
)

// fakeMutationAgent is an in-process agent behind a real HTTP server. The
// proxy's SSRF guard refuses loopback addresses, so the proxy client is pointed
// at the httptest listener through a dialer override; the scrape URL itself
// stays on the allowlisted host.
type fakeMutationAgent struct {
	mutationStatus int
	refreshStatus  int
	refreshBody    protocol.AgentReport

	refreshCalls  atomic.Int32
	mutationCalls atomic.Int32
	mu            sync.Mutex
	seenPaths     []string
}

func (f *fakeMutationAgent) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.seenPaths = append(f.seenPaths, r.Method+" "+r.URL.Path)
	f.mu.Unlock()

	switch r.URL.Path {
	case "/api/refresh":
		f.refreshCalls.Add(1)
		if f.refreshStatus != http.StatusOK {
			w.WriteHeader(f.refreshStatus)
			_, _ = io.WriteString(w, "refresh not available")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(f.refreshBody)
	default:
		f.mutationCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(f.mutationStatus)
		_, _ = io.WriteString(w, `{"success":true,"path":"`+r.URL.RequestURI()+`"}`)
	}
}

func (f *fakeMutationAgent) refreshSeen() bool {
	return f.refreshCalls.Load() > 0
}

func (f *fakeMutationAgent) paths() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.seenPaths...)
}

// newMutationTestHandler builds a handler through NewAgentHandler so the
// refresh path exercises the real applyReport and its write workers.
func newMutationTestHandler(t *testing.T, fake *fakeMutationAgent) (*AgentHandler, *httptest.Server) {
	t.Helper()
	oldConfig := config.AppConfig
	config.AppConfig = &config.Config{
		AgentToken:             "strong-agent-psk-0123456789abcdef",
		AgentScrapeAllowlist:   "agent.example.test",
		AgentAllowInsecureHTTP: true,
	}
	t.Cleanup(func() { config.AppConfig = oldConfig })

	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	srvAddr := srv.Listener.Addr().String()

	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&models.Agent{}, &models.AgentSnapshot{}); err != nil {
		t.Fatal(err)
	}

	h := NewAgentHandler(db, nil, nil, nil)
	t.Cleanup(func() { _ = h.Close(context.Background()) })
	h.agents["agent-1"] = &AgentState{
		ID:        "agent-1",
		Name:      "test-agent",
		ScrapeURL: "http://agent.example.test:5073",
		Containers: []protocol.Container{
			{ID: "old1", Name: "stale-ctr"},
		},
	}
	h.proxyHTTPClient = &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(ctx, "tcp", srvAddr)
			},
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return h, srv
}

func freshReport() protocol.AgentReport {
	return protocol.AgentReport{
		AgentID:    "agent-1",
		Containers: []protocol.Container{{ID: "new1", Name: "fresh-ctr"}},
	}
}

func containerNames(h *AgentHandler, agentID string) []string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	var names []string
	if a, ok := h.agents[agentID]; ok {
		for _, c := range a.Containers {
			names = append(names, c.Name)
		}
	}
	return names
}

func TestProxyMutationRefreshesStateBeforeResponse(t *testing.T) {
	fake := &fakeMutationAgent{mutationStatus: http.StatusOK, refreshStatus: http.StatusOK, refreshBody: freshReport()}
	h, _ := newMutationTestHandler(t, fake)

	router := chi.NewRouter()
	router.Post("/agents/{id}/containers/{containerId}/start", h.ProxyStartContainer)

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/agents/agent-1/containers/c1/start", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	// The refresh is synchronous, so by the time ServeHTTP returns the live
	// state must already show the post-mutation inventory.
	if !fake.refreshSeen() {
		t.Fatalf("refresh was not called; agent saw %v", fake.paths())
	}
	names := containerNames(h, "agent-1")
	if len(names) != 1 || names[0] != "fresh-ctr" {
		t.Fatalf("live containers = %v, want [fresh-ctr] before the response returned", names)
	}
	if !strings.Contains(rec.Body.String(), `"success":true`) {
		t.Errorf("agent body not forwarded: %s", rec.Body.String())
	}
}

func TestProxyMutationSurvivesRefreshNotFound(t *testing.T) {
	fake := &fakeMutationAgent{mutationStatus: http.StatusOK, refreshStatus: http.StatusNotFound}
	h, _ := newMutationTestHandler(t, fake)

	router := chi.NewRouter()
	router.Post("/agents/{id}/containers/{containerId}/start", h.ProxyStartContainer)

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/agents/agent-1/containers/c1/start", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 unchanged: %s", rec.Code, rec.Body.String())
	}
	if want := `{"success":true,"path":"/api/containers/start?id=c1"}`; rec.Body.String() != want {
		t.Errorf("body = %q, want %q", rec.Body.String(), want)
	}
	if !fake.refreshSeen() {
		t.Error("refresh should still have been attempted")
	}
	if names := containerNames(h, "agent-1"); len(names) != 1 || names[0] != "stale-ctr" {
		t.Errorf("live state changed on failed refresh: %v", names)
	}
}

func TestProxyMutationFailureSkipsRefresh(t *testing.T) {
	fake := &fakeMutationAgent{mutationStatus: http.StatusInternalServerError, refreshStatus: http.StatusOK, refreshBody: freshReport()}
	h, _ := newMutationTestHandler(t, fake)

	router := chi.NewRouter()
	router.Post("/agents/{id}/containers/{containerId}/start", h.ProxyStartContainer)

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/agents/agent-1/containers/c1/start", nil))

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500 passed through", rec.Code)
	}
	if fake.refreshSeen() {
		t.Errorf("refresh called after a failed mutation; agent saw %v", fake.paths())
	}
}

func TestProxyLongMutationRefreshesAsynchronously(t *testing.T) {
	fake := &fakeMutationAgent{mutationStatus: http.StatusOK, refreshStatus: http.StatusOK, refreshBody: freshReport()}
	h, _ := newMutationTestHandler(t, fake)

	router := chi.NewRouter()
	router.Post("/agents/{id}/stacks/import/commit", h.ProxyCommitStackImport)

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/agents/agent-1/stacks/import/commit", strings.NewReader(`{}`)))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}

	deadline := time.Now().Add(2 * time.Second)
	for {
		names := containerNames(h, "agent-1")
		if len(names) == 1 && names[0] == "fresh-ctr" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("async refresh did not arrive within 2s; live containers = %v, agent saw %v", names, fake.paths())
		}
		time.Sleep(10 * time.Millisecond)
	}
}
