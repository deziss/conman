package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"conman-backend/internal/config"
	"conman-backend/internal/replicas"
	"conman-backend/pkg/protocol"
)

// replicaClientHarness is a replica AgentClient over a fake agent. Every request
// the client makes is recorded, and the test decides the answer.
type replicaClientHarness struct {
	client  replicas.AgentClient
	handler *AgentHandler
	reqs    []*http.Request
	bodies  []string
}

func newReplicaClientHarness(t *testing.T, answer func(r *http.Request) (*http.Response, error)) *replicaClientHarness {
	t.Helper()
	old := config.AppConfig
	config.AppConfig = &config.Config{
		AgentToken:             "strong-agent-psk-0123456789abcdef",
		AgentScrapeAllowlist:   "agent.example.test",
		AgentAllowInsecureHTTP: true,
	}
	t.Cleanup(func() { config.AppConfig = old })

	hn := &replicaClientHarness{}
	h := &AgentHandler{agents: map[string]*AgentState{
		"a1": {ID: "a1", Name: "host-1", ScrapeURL: "http://agent.example.test:5073"},
	}}
	h.proxyHTTPClient = &http.Client{Transport: roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		body := ""
		if r.Body != nil {
			raw, _ := io.ReadAll(r.Body)
			body = string(raw)
		}
		hn.reqs = append(hn.reqs, r)
		hn.bodies = append(hn.bodies, body)
		return answer(r)
	})}
	hn.handler = h
	hn.client = NewReplicaAgentClient(h)
	return hn
}

func reply(status int, body string) func(*http.Request) (*http.Response, error) {
	return func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: status,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(body)),
			Request:    r,
		}, nil
	}
}

func TestReplicaClientHasImage(t *testing.T) {
	digest := "registry.example.com/app@sha256:" + strings.Repeat("ab", 32)
	for _, tc := range []struct {
		name    string
		status  int
		want    bool
		wantErr bool
	}{
		{"present", http.StatusOK, true, false},
		{"absent", http.StatusNotFound, false, false},
		{"not supported", http.StatusNotImplemented, false, true},
		{"agent error", http.StatusInternalServerError, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hn := newReplicaClientHarness(t, reply(tc.status, `{}`))
			got, err := hn.client.HasImage(context.Background(), "a1", digest)
			if got != tc.want || (err != nil) != tc.wantErr {
				t.Fatalf("HasImage = %v, %v; want %v, err=%v", got, err, tc.want, tc.wantErr)
			}
			r := hn.reqs[0]
			if r.Method != http.MethodGet || r.URL.Path != "/api/images/inspect" || r.URL.Query().Get("id") != digest {
				t.Fatalf("request = %s %s, want GET /api/images/inspect?id=<ref>", r.Method, r.URL.RequestURI())
			}
			if r.Header.Get("X-Agent-Token") == "" {
				t.Fatal("agent token not sent")
			}
		})
	}
}

func TestReplicaClientPull(t *testing.T) {
	progress := `{"status":"Pulling from library/nginx","id":"latest"}` + "\n" +
		`{"status":"Downloading","progressDetail":{"current":1,"total":9},"id":"abc"}` + "\n" +
		`{"status":"Status: Downloaded newer image for nginx:latest"}` + "\n"
	for _, tc := range []struct {
		name    string
		status  int
		body    string
		wantErr string // substring; empty means success
	}{
		{"docker progress stream", 200, progress, ""},
		{"containerd single reply", 200, `{"status":"Pulled nginx"}`, ""},
		{"empty body", 200, ``, ""},
		{"error inside a 200 stream", 200, progress + `{"errorDetail":{"message":"manifest for nginx:nope not found"},"error":"manifest for nginx:nope not found"}` + "\n", "manifest for nginx:nope not found"},
		{"bare error field", 200, `{"error":"pull access denied"}`, "pull access denied"},
		{"stream cut off", 200, `{"status":"Downloading"`, "ended early"},
		{"agent 500", 500, "Failed to pull image: unauthorized\n", "agent returned 500: Failed to pull image: unauthorized"},
		{"not supported", 501, `{"error":"not supported"}`, "agent returned 501"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hn := newReplicaClientHarness(t, reply(tc.status, tc.body))
			err := hn.client.Pull(context.Background(), "a1", "nginx:1.27")
			switch {
			case tc.wantErr == "" && err != nil:
				t.Fatalf("Pull = %v, want success", err)
			case tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)):
				t.Fatalf("Pull = %v, want an error containing %q", err, tc.wantErr)
			}
			r := hn.reqs[0]
			if r.Method != http.MethodPost || r.URL.Path != "/api/images/pull" {
				t.Fatalf("request = %s %s", r.Method, r.URL.RequestURI())
			}
			var sent struct {
				Image string `json:"image"`
			}
			if err := json.Unmarshal([]byte(hn.bodies[0]), &sent); err != nil || sent.Image != "nginx:1.27" {
				t.Fatalf("body = %q (%v), want the exact image reference", hn.bodies[0], err)
			}
		})
	}
}

// A digest reference is sent exactly as the template has it.
func TestReplicaClientPullSendsDigestReferenceUnchanged(t *testing.T) {
	ref := "registry.example.com:5000/team/app:v1@sha256:" + strings.Repeat("cd", 32)
	hn := newReplicaClientHarness(t, reply(200, `{"status":"ok"}`))
	if err := hn.client.Pull(context.Background(), "a1", ref); err != nil {
		t.Fatal(err)
	}
	var sent struct {
		Image string `json:"image"`
	}
	_ = json.Unmarshal([]byte(hn.bodies[0]), &sent)
	if sent.Image != ref {
		t.Fatalf("sent %q, want %q", sent.Image, ref)
	}
}

func TestReplicaClientPullUnknownAgent(t *testing.T) {
	hn := newReplicaClientHarness(t, reply(200, `{}`))
	if err := hn.client.Pull(context.Background(), "nope", "nginx"); !errors.Is(err, errReplicaAgentUnknown) {
		t.Fatalf("Pull = %v, want errReplicaAgentUnknown", err)
	}
	if len(hn.reqs) != 0 {
		t.Fatal("a request was sent for an unregistered agent")
	}
}

// The caller's context ends a pull in progress.
func TestReplicaClientPullStopsWithContext(t *testing.T) {
	hn := newReplicaClientHarness(t, func(r *http.Request) (*http.Response, error) {
		<-r.Context().Done()
		return nil, r.Context().Err()
	})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := hn.client.Pull(ctx, "a1", "nginx")
	if err == nil || time.Since(start) > 2*time.Second {
		t.Fatalf("Pull returned %v after %s, want a prompt error", err, time.Since(start))
	}
}

// A pull gets the pull budget, not the 30s every other call gets; without that
// a pull of a large image would be cut off by the proxy client.
func TestAgentRequestBudgets(t *testing.T) {
	hn := newReplicaClientHarness(t, reply(200, `{}`))
	hn.handler.proxyHTTPClient = nil
	_, short, err := hn.handler.agentRequest(context.Background(), "a1", http.MethodGet, "/api/images/inspect?id=x", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	if short.Timeout != agentProxyShortTimeout {
		t.Fatalf("ordinary call timeout = %s, want %s", short.Timeout, agentProxyShortTimeout)
	}
	_, long, err := hn.handler.agentRequest(context.Background(), "a1", http.MethodPost, "/api/images/pull", []byte(`{}`), replicas.PullTimeout)
	if err != nil {
		t.Fatal(err)
	}
	if long.Timeout != replicas.PullTimeout || agentProxyResponseHeaderTimeout(long) != replicas.PullTimeout {
		t.Fatalf("pull budget = %s / headers %s, want %s", long.Timeout, agentProxyResponseHeaderTimeout(long), replicas.PullTimeout)
	}
}

// Refresh applies the agent's fresh report to the backend's state.
func TestReplicaClientRefreshAppliesReport(t *testing.T) {
	rep := protocol.AgentReport{AgentID: "a1", Containers: []protocol.Container{{ID: "c1", Name: "shop-web-0", State: "exited"}}}
	body, _ := json.Marshal(rep)
	hn := newReplicaClientHarness(t, reply(200, string(body)))
	before := time.Now()
	if err := hn.client.Refresh(context.Background(), "a1"); err != nil {
		t.Fatal(err)
	}
	r := hn.reqs[0]
	if r.Method != http.MethodPost || r.URL.Path != "/api/refresh" {
		t.Fatalf("request = %s %s", r.Method, r.URL.RequestURI())
	}
	hn.handler.mu.RLock()
	a := hn.handler.agents["a1"]
	got, last := a.Containers, a.LastReport
	hn.handler.mu.RUnlock()
	if len(got) != 1 || got[0].State != "exited" || last.Before(before) {
		t.Fatalf("state after refresh: containers=%+v last_report=%s", got, last)
	}
}

func TestReplicaClientRefreshFailure(t *testing.T) {
	hn := newReplicaClientHarness(t, reply(404, `not found`))
	if err := hn.client.Refresh(context.Background(), "a1"); err == nil {
		t.Fatal("Refresh succeeded against an agent that answered 404")
	}
}
