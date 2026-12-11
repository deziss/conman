package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// fakeLogAgent is a manager's logs endpoint: it records the query it was given
// and sends fixed text frames, then closes.
type fakeLogAgent struct {
	mu      sync.Mutex
	queries []url.Values
	frames  []string
}

func (f *fakeLogAgent) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.queries = append(f.queries, r.URL.Query())
	f.mu.Unlock()
	up := websocket.Upgrader{}
	conn, err := up.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	for _, fr := range f.frames {
		if err := conn.WriteMessage(websocket.TextMessage, []byte(fr)); err != nil {
			return
		}
	}
}

// swarmLogsHarness mounts StreamServiceLogs on an httptest server. The dial
// override sends the request to the fake agent named by the manager's host.
type swarmLogsHarness struct {
	server   *httptest.Server
	dialed   []string
	failures map[string]bool
	agents   map[string]*fakeLogAgent
	servers  map[string]*httptest.Server
}

func newSwarmLogsHarness(t *testing.T, managers map[string]*AgentState, failures ...string) *swarmLogsHarness {
	t.Helper()
	withSwarmConfig(t)
	hx := &swarmLogsHarness{failures: map[string]bool{}, agents: map[string]*fakeLogAgent{}, servers: map[string]*httptest.Server{}}
	for _, f := range failures {
		hx.failures[f] = true
	}
	for id := range managers {
		fa := &fakeLogAgent{frames: []string{"2026-12-11T12:00:00Z web line one", "2026-12-11T12:00:01Z web line two"}}
		hx.agents[id] = fa
		srv := httptest.NewServer(fa)
		t.Cleanup(srv.Close)
		hx.servers[id] = srv
	}
	h := &AgentHandler{agents: managers}
	h.wsDialOverride = func(ctx context.Context, scrapeURL, targetPath string, query url.Values) (*websocket.Conn, *http.Response, error) {
		var id string
		for mid, st := range managers {
			if st.ScrapeURL == scrapeURL {
				id = mid
			}
		}
		hx.dialed = append(hx.dialed, id)
		if hx.failures[id] {
			return nil, nil, errors.New("connection refused")
		}
		srv := hx.servers[id]
		u := "ws" + strings.TrimPrefix(srv.URL, "http") + targetPath + "?" + query.Encode()
		return websocket.DefaultDialer.DialContext(ctx, u, nil)
	}
	swarm := NewSwarmHandler(h)
	hx.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r = withChiParams(r, map[string]string{"clusterId": swarmTestClusterID, "serviceId": "svc-1"})
		swarm.StreamServiceLogs(w, r)
	}))
	t.Cleanup(hx.server.Close)
	return hx
}

func (hx *swarmLogsHarness) dial(t *testing.T, query string) (*websocket.Conn, *http.Response, error) {
	t.Helper()
	u := "ws" + strings.TrimPrefix(hx.server.URL, "http") + "/?" + query
	return websocket.DefaultDialer.Dial(u, nil)
}

func readFrames(t *testing.T, conn *websocket.Conn) []string {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	var out []string
	for {
		_, msg, err := conn.ReadMessage()
		if err != nil {
			return out
		}
		out = append(out, string(msg))
	}
}

func twoManagers() map[string]*AgentState {
	now := time.Now()
	svc := swarmService("svc-1", "shop_web", "shop", 2, 2)
	return map[string]*AgentState{
		"m1": swarmManagerState("m1", "m1.example.test", now, svc),
		"m2": swarmManagerState("m2", "m2.example.test", now.Add(-5*time.Second), svc),
	}
}

func TestSwarmLogsRelaysFramesFromFirstManager(t *testing.T) {
	hx := newSwarmLogsHarness(t, twoManagers())
	conn, _, err := hx.dial(t, "since=2026-12-11T11%3A00%3A00Z")
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	frames := readFrames(t, conn)
	if len(frames) != 2 || !strings.Contains(frames[0], "line one") || !strings.Contains(frames[1], "line two") {
		t.Fatalf("frames = %q, want both agent frames in order", frames)
	}
	// Managers are tried in host-id order; m1 answers, so m2 is never dialled.
	if len(hx.dialed) != 1 || hx.dialed[0] != "m1" {
		t.Fatalf("dialed = %v, want [m1]", hx.dialed)
	}
	q := hx.agents["m1"].queries[0]
	if q.Get("id") != "svc-1" || q.Get("tail") != "100" || q.Get("since") != "2026-12-11T11:00:00Z" {
		t.Fatalf("agent query = %v, want id, default tail 100 and since passed through", q)
	}
}

func TestSwarmLogsFailsOverOnDialError(t *testing.T) {
	hx := newSwarmLogsHarness(t, twoManagers(), "m1")
	conn, _, err := hx.dial(t, "tail=5")
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	if frames := readFrames(t, conn); len(frames) != 2 {
		t.Fatalf("frames = %q, want the second manager's two frames", frames)
	}
	if len(hx.dialed) != 2 || hx.dialed[0] != "m1" || hx.dialed[1] != "m2" {
		t.Fatalf("dialed = %v, want m1 then m2", hx.dialed)
	}
	if q := hx.agents["m2"].queries[0]; q.Get("tail") != "5" {
		t.Fatalf("tail not passed to the failover manager: %v", q)
	}
}

func TestSwarmLogsRejectsBadTailBeforeUpgrade(t *testing.T) {
	hx := newSwarmLogsHarness(t, twoManagers())
	_, resp, err := hx.dial(t, "tail=ten")
	if err == nil {
		t.Fatal("upgrade succeeded for an invalid tail")
	}
	if resp == nil || resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("response = %v, want 400 before the upgrade", resp)
	}
	if len(hx.dialed) != 0 {
		t.Fatalf("invalid request reached a manager: %v", hx.dialed)
	}
}

func TestSwarmLogsNoAgentAnswersReturns502(t *testing.T) {
	hx := newSwarmLogsHarness(t, twoManagers(), "m1", "m2")
	_, resp, err := hx.dial(t, "")
	if err == nil || resp == nil || resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("err = %v resp = %v, want a 502 when every manager refuses", err, resp)
	}
}

func TestSwarmLogsNoReachableManagerReturns503(t *testing.T) {
	stale := twoManagers()
	for _, st := range stale {
		st.LastReport = time.Now().Add(-time.Hour)
	}
	hx := newSwarmLogsHarness(t, stale)
	_, resp, err := hx.dial(t, "")
	if err == nil || resp == nil || resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("err = %v resp = %v, want 503 with no reachable manager", err, resp)
	}
	if len(hx.dialed) != 0 {
		t.Fatalf("stale managers were dialled: %v", hx.dialed)
	}
}
