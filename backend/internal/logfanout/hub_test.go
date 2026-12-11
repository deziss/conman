package logfanout

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/docker/docker/pkg/stdcopy"
	"github.com/gorilla/websocket"
)

type stubResolver struct {
	mu  sync.Mutex
	res Resolution
}

func (s *stubResolver) Resolve(_ context.Context, _ Spec) (Resolution, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.res, nil
}

func (s *stubResolver) set(r Resolution) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.res = r
}

func testDial(ctx context.Context, scrapeURL, path string, q url.Values) (*websocket.Conn, error) {
	u := "ws" + strings.TrimPrefix(scrapeURL, "http") + path + "?" + q.Encode()
	conn, _, err := websocket.DefaultDialer.DialContext(ctx, u, nil)
	return conn, err
}

func newTestManager(t *testing.T, res *stubResolver, mut func(*Config)) *Manager {
	t.Helper()
	cfg := Config{
		Resolver:     res,
		Dial:         testDial,
		FlushEvery:   20 * time.Millisecond,
		RefreshEvery: 50 * time.Millisecond,
		IdleTTL:      time.Minute,
		// Fake agents stamp with the test's clock, so nothing is backfill.
		BackfillWindow: time.Nanosecond,
		Logf:           func(string, ...any) {},
	}
	if mut != nil {
		mut(&cfg)
	}
	m, err := NewManager(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	return m
}

func mem(host, id, name string) Member {
	return Member{ID: id, Name: name, Workload: "web", HostID: host, HostName: host + "-name"}
}

func agentInfo(id, url string) AgentInfo {
	return AgentInfo{ID: id, Name: id, ScrapeURL: url}
}

func nowTS() string { return time.Now().UTC().Format(time.RFC3339Nano) }

func line(c, s, m string) map[string]string {
	return map[string]string{"c": c, "t": nowTS(), "s": s, "m": m}
}

// readFrame waits for the next frame of the wanted type.
func readFrame(t *testing.T, sub *Subscription, typ string, timeout time.Duration) Frame {
	t.Helper()
	deadline := time.After(timeout)
	for {
		select {
		case f, ok := <-sub.C:
			if !ok {
				t.Fatalf("subscription closed while waiting for %q", typ)
			}
			if f.Type == typ {
				return f
			}
		case <-deadline:
			t.Fatalf("timed out waiting for %q frame", typ)
		}
	}
}

type decodedLine struct {
	C, T, S, M string
	Late       bool `json:"late"`
}

// collectLines reads lines frames until want messages arrived or timeout.
func collectLines(t *testing.T, sub *Subscription, want int, timeout time.Duration) []decodedLine {
	t.Helper()
	var got []decodedLine
	deadline := time.After(timeout)
	for len(got) < want {
		select {
		case f, ok := <-sub.C:
			if !ok {
				return got
			}
			if f.Type != "lines" {
				continue
			}
			var body struct {
				Lines []decodedLine `json:"lines"`
			}
			json.Unmarshal(f.Data, &body)
			got = append(got, body.Lines...)
		case <-deadline:
			return got
		}
	}
	return got
}

func TestHubMergesAgentsAndStableColours(t *testing.T) {
	a1, a2 := newFakeAgent(t), newFakeAgent(t)
	res := &stubResolver{res: Resolution{
		Members: []Member{mem("h1", "a", "api"), mem("h2", "b", "worker")},
		Agents:  map[string]AgentInfo{"h1": agentInfo("h1", a1.URL()), "h2": agentInfo("h2", a2.URL())},
	}}
	m := newTestManager(t, res, nil)
	sub, err := m.Subscribe(context.Background(), Spec{Key: "k"})
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()

	src := waitSources(t, sub, 2)
	var body struct {
		Containers []struct {
			ID     string `json:"id"`
			Color  int    `json:"color"`
			HostID string `json:"host_id"`
		} `json:"containers"`
	}
	json.Unmarshal(src.Data, &body)
	if len(body.Containers) != 2 {
		t.Fatalf("sources = %s", src.Data)
	}
	colours := map[string]int{}
	for _, c := range body.Containers {
		colours[c.ID] = c.Color
	}
	if colours["a"] == colours["b"] {
		t.Errorf("containers share a colour: %v", colours)
	}

	waitFor(t, func() bool { return a1.Connections() == 1 && a2.Connections() == 1 })
	a1.Lines("a", line("a", "stdout", "from api"))
	a2.Lines("b", line("b", "stdout", "from worker"))
	got := collectLines(t, sub, 2, 3*time.Second)
	seen := map[string]bool{}
	for _, l := range got {
		seen[l.M] = true
	}
	if !seen["from api"] || !seen["from worker"] {
		t.Fatalf("lines = %+v", got)
	}
}

func TestStreamsAndGrepFilterServerSide(t *testing.T) {
	ag := newFakeAgent(t)
	res := &stubResolver{res: Resolution{
		Members: []Member{mem("h1", "a", "api")},
		Agents:  map[string]AgentInfo{"h1": agentInfo("h1", ag.URL())},
	}}
	m := newTestManager(t, res, nil)
	sub, err := m.Subscribe(context.Background(), Spec{Key: "k", Grep: "ERR", Streams: []string{"stdout"}})
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	waitFor(t, func() bool { return ag.Connections() == 1 })
	ag.Lines("a",
		line("a", "stdout", "ERR keep"),
		line("a", "stdout", "info drop"),
		line("a", "stderr", "ERR drop stream"),
	)
	got := collectLines(t, sub, 1, 3*time.Second)
	if len(got) != 1 || got[0].M != "ERR keep" {
		t.Fatalf("filtered lines = %+v", got)
	}
	// The query carried the streams filter to the agent too.
	qs := ag.Queries()
	if len(qs) == 0 || qs[0].Get("streams") != "stdout" || qs[0].Get("follow") != "1" {
		t.Errorf("agent query = %v", qs)
	}
}

func TestSkewIsReportedAndLateLinesFlagged(t *testing.T) {
	ag := newFakeAgent(t)
	res := &stubResolver{res: Resolution{
		Members: []Member{mem("h1", "a", "api")},
		Agents:  map[string]AgentInfo{"h1": agentInfo("h1", ag.URL())},
	}}
	m := newTestManager(t, res, nil)
	sub, err := m.Subscribe(context.Background(), Spec{Key: "k"})
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	waitFor(t, func() bool { return ag.Connections() == 1 })

	// Agent clock 10s ahead of the server.
	ahead := time.Now().Add(10 * time.Second).UTC().Format(time.RFC3339Nano)
	ag.Lines("a", map[string]string{"c": "a", "t": ahead, "s": "stdout", "m": "future"})
	skew := readFrame(t, sub, "skew", 3*time.Second)
	var sk struct {
		Agent string `json:"agent"`
		MS    int64  `json:"ms"`
	}
	json.Unmarshal(skew.Data, &sk)
	if sk.Agent != "h1" || sk.MS > -9000 || sk.MS < -11000 {
		t.Fatalf("skew frame = %s", skew.Data)
	}
	if got := collectLines(t, sub, 1, 3*time.Second); len(got) != 1 || got[0].M != "future" {
		t.Fatalf("skewed line not delivered: %+v", got)
	}
}

func TestDroppedAndSourceFramesPassThrough(t *testing.T) {
	ag := newFakeAgent(t)
	res := &stubResolver{res: Resolution{
		Members: []Member{mem("h1", "a", "api")},
		Agents:  map[string]AgentInfo{"h1": agentInfo("h1", ag.URL())},
	}}
	m := newTestManager(t, res, nil)
	sub, _ := m.Subscribe(context.Background(), Spec{Key: "k"})
	defer sub.Close()
	waitFor(t, func() bool { return ag.Connections() == 1 })

	ag.Dropped("a", 7)
	readFrame(t, sub, "dropped", 3*time.Second)
	ag.Source("a", "error", "501 no log source")
	st := readFrame(t, sub, "status", 3*time.Second)
	if !strings.Contains(string(st.Data), "501 no log source") {
		t.Errorf("status = %s", st.Data)
	}
	ag.Source("a", "open", "")
	ag.Source("a", "closed", "removed")
}

func TestMembershipAddRemoveSendsOpsAndUpdatesSources(t *testing.T) {
	ag := newFakeAgent(t)
	agents := map[string]AgentInfo{"h1": agentInfo("h1", ag.URL())}
	res := &stubResolver{res: Resolution{Members: []Member{mem("h1", "a", "api")}, Agents: agents}}
	m := newTestManager(t, res, nil)
	sub, _ := m.Subscribe(context.Background(), Spec{Key: "k"})
	defer sub.Close()
	waitFor(t, func() bool { return ag.Connections() == 1 })

	// Add b on the same host: one add op on the existing socket, no new connection.
	res.set(Resolution{Members: []Member{mem("h1", "a", "api"), mem("h1", "b", "worker")}, Agents: agents})
	waitFor(t, func() bool { return contains(ag.Ops(), "add:b") })
	if ag.Connections() != 1 {
		t.Errorf("connections = %d after add, want 1", ag.Connections())
	}
	// A sources frame lists both.
	waitSources(t, sub, 2)

	// Remove a: remove op, and its lines are no longer delivered.
	res.set(Resolution{Members: []Member{mem("h1", "b", "worker")}, Agents: agents})
	waitFor(t, func() bool { return contains(ag.Ops(), "remove:a") })
	waitSources(t, sub, 1)
	ag.Lines("a", line("a", "stdout", "ghost"))
	ag.Lines("b", line("b", "stdout", "real"))
	got := collectLines(t, sub, 1, 3*time.Second)
	for _, l := range got {
		if l.M == "ghost" {
			t.Fatal("line from removed container delivered")
		}
	}
}

func TestDuplicateIDOnSameHostIsNotFollowedTwice(t *testing.T) {
	ag := newFakeAgent(t)
	dup := Member{ID: "same", Name: "x", HostID: "h1", Namespace: "k8s.io"}
	dup2 := Member{ID: "same", Name: "y", HostID: "h1", Namespace: "default"}
	res := &stubResolver{res: Resolution{
		Members: []Member{dup, dup2},
		Agents:  map[string]AgentInfo{"h1": agentInfo("h1", ag.URL())},
	}}
	m := newTestManager(t, res, nil)
	sub, _ := m.Subscribe(context.Background(), Spec{Key: "k"})
	defer sub.Close()
	waitFor(t, func() bool { return ag.Connections() == 1 })
	readFrameContaining(t, sub, "status", "not streamed")
	for _, q := range ag.Queries() {
		if strings.Count(q.Get("targets"), "same") != 1 {
			t.Errorf("targets = %q, want the id once", q.Get("targets"))
		}
	}
}

func TestPushOnlyAgentReportsUnreachable(t *testing.T) {
	res := &stubResolver{res: Resolution{
		Members: []Member{mem("h9", "p", "pushed")},
		Agents:  map[string]AgentInfo{"h9": {ID: "h9", ScrapeURL: ""}},
	}}
	m := newTestManager(t, res, nil)
	sub, _ := m.Subscribe(context.Background(), Spec{Key: "k"})
	defer sub.Close()
	st := readFrame(t, sub, "status", 3*time.Second)
	if !strings.Contains(string(st.Data), `"state":"unreachable"`) || !strings.Contains(string(st.Data), "push-only") {
		t.Errorf("status = %s", st.Data)
	}
}

func TestLocalAdapterProducesSameLineShape(t *testing.T) {
	var buf bytes.Buffer
	ts := time.Now().UTC().Format(time.RFC3339Nano)
	_, _ = stdcopy.NewStdWriter(&buf, stdcopy.Stdout).Write([]byte(ts + " hello out\n"))
	_, _ = stdcopy.NewStdWriter(&buf, stdcopy.Stderr).Write([]byte(ts + " hello err\n"))
	res := &stubResolver{res: Resolution{
		Members: []Member{mem("local", "c1", "local-app")},
		Agents:  map[string]AgentInfo{"local": {ID: "local", Mode: "local"}},
	}}
	var gotOpts LocalLogOptions
	m := newTestManager(t, res, func(c *Config) {
		c.Local = func(_ context.Context, id string, o LocalLogOptions) (io.ReadCloser, error) {
			gotOpts = o
			if id != "c1" {
				t.Errorf("opened %q", id)
			}
			return io.NopCloser(bytes.NewReader(buf.Bytes())), nil
		}
	})
	sub, _ := m.Subscribe(context.Background(), Spec{Key: "k", Tail: 7})
	defer sub.Close()
	got := collectLines(t, sub, 2, 3*time.Second)
	var out, errs int
	for _, l := range got {
		if l.C != "c1" {
			t.Errorf("line container = %q", l.C)
		}
		switch l.S {
		case "stdout":
			out++
		case "stderr":
			errs++
		}
	}
	if out != 1 || errs != 1 {
		t.Fatalf("lines = %+v", got)
	}
	if gotOpts.Tail != "7" || !gotOpts.Follow {
		t.Errorf("local options = %+v", gotOpts)
	}
}

func TestNewSubscriberGetsBufferedLinesThenLive(t *testing.T) {
	ag := newFakeAgent(t)
	res := &stubResolver{res: Resolution{
		Members: []Member{mem("h1", "a", "api")},
		Agents:  map[string]AgentInfo{"h1": agentInfo("h1", ag.URL())},
	}}
	m := newTestManager(t, res, nil)
	first, _ := m.Subscribe(context.Background(), Spec{Key: "k"})
	defer first.Close()
	waitFor(t, func() bool { return ag.Connections() == 1 })
	ag.Lines("a", line("a", "stdout", "before"))
	collectLines(t, first, 1, 3*time.Second)

	second, err := m.Subscribe(context.Background(), Spec{Key: "k", Tail: 10})
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	replay := collectLines(t, second, 1, 3*time.Second)
	if len(replay) != 1 || replay[0].M != "before" {
		t.Fatalf("replay = %+v", replay)
	}
	ag.Lines("a", line("a", "stdout", "after"))
	if got := collectLines(t, second, 1, 3*time.Second); len(got) != 1 || got[0].M != "after" {
		t.Fatalf("live = %+v", got)
	}
	if m.HubCount() != 1 {
		t.Errorf("hubs = %d, want the two subscribers to share one", m.HubCount())
	}
}

func TestSlowSubscriberIsDroppedWithoutBlockingTheHub(t *testing.T) {
	ag := newFakeAgent(t)
	res := &stubResolver{res: Resolution{
		Members: []Member{mem("h1", "a", "api")},
		Agents:  map[string]AgentInfo{"h1": agentInfo("h1", ag.URL())},
	}}
	m := newTestManager(t, res, func(c *Config) { c.SubscriberBuffer = 2 })
	slow, _ := m.Subscribe(context.Background(), Spec{Key: "k"})
	defer slow.Close()
	fast, _ := m.Subscribe(context.Background(), Spec{Key: "k"})
	defer fast.Close()

	// The fast subscriber reads from the start, so only the slow one can fall behind.
	const total = 40
	done := make(chan int)
	go func() {
		n := 0
		for n < total {
			f, ok := <-fast.C
			if !ok {
				break
			}
			if f.Type == "lines" {
				var body struct {
					Lines []decodedLine `json:"lines"`
				}
				json.Unmarshal(f.Data, &body)
				n += len(body.Lines)
			}
		}
		done <- n
	}()
	waitFor(t, func() bool { return ag.Connections() == 1 })
	for i := 0; i < total; i++ {
		ag.Lines("a", line("a", "stdout", "x"))
		time.Sleep(15 * time.Millisecond)
	}
	select {
	case n := <-done:
		if n != total {
			t.Errorf("fast subscriber got %d lines, want %d", n, total)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("fast subscriber stalled: hub is blocked by the slow one")
	}
	deadline := time.After(3 * time.Second)
	for !slow.Dropped() {
		select {
		case <-deadline:
			t.Fatal("slow subscriber was not dropped")
		case <-time.After(10 * time.Millisecond):
		}
	}
	for range slow.C {
	}
}

func TestIdleHubIsReapedAfterTTL(t *testing.T) {
	res := &stubResolver{res: Resolution{}}
	m := newTestManager(t, res, func(c *Config) { c.IdleTTL = 150 * time.Millisecond })
	sub, _ := m.Subscribe(context.Background(), Spec{Key: "k"})
	sub.Close()
	if m.HubCount() != 1 {
		t.Fatalf("hub reaped before TTL: count=%d", m.HubCount())
	}
	waitFor(t, func() bool { return m.HubCount() == 0 })

	// A resubscribe inside the TTL keeps the hub alive.
	sub, _ = m.Subscribe(context.Background(), Spec{Key: "k2"})
	sub.Close()
	time.Sleep(50 * time.Millisecond)
	again, _ := m.Subscribe(context.Background(), Spec{Key: "k2"})
	defer again.Close()
	time.Sleep(200 * time.Millisecond)
	if m.HubCount() != 1 {
		t.Errorf("active hub was reaped: count=%d", m.HubCount())
	}
}

func TestIdleHubClosesAgentConnection(t *testing.T) {
	ag := newFakeAgent(t)
	res := &stubResolver{res: Resolution{
		Members: []Member{mem("h1", "a", "api")},
		Agents:  map[string]AgentInfo{"h1": agentInfo("h1", ag.URL())},
	}}
	m := newTestManager(t, res, func(c *Config) { c.IdleTTL = 100 * time.Millisecond })
	sub, _ := m.Subscribe(context.Background(), Spec{Key: "k"})
	waitFor(t, func() bool { return ag.Connections() == 1 })
	sub.Close()
	waitFor(t, func() bool { return m.HubCount() == 0 && ag.Connections() == 0 })
}

func TestMaxHubsRejectsNewFiltersAndSharesExisting(t *testing.T) {
	res := &stubResolver{res: Resolution{}}
	m := newTestManager(t, res, func(c *Config) { c.MaxHubs = 1 })
	a, err := m.Subscribe(context.Background(), Spec{Key: "a"})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if _, err := m.Subscribe(context.Background(), Spec{Key: "b"}); !errors.Is(err, ErrTooManyHubs) {
		t.Fatalf("second hub err = %v, want ErrTooManyHubs", err)
	}
	same, err := m.Subscribe(context.Background(), Spec{Key: "a", Grep: "x"})
	if err == nil {
		same.Close()
		t.Fatal("different grep is a different hub and must be rejected at the cap")
	}
	shared, err := m.Subscribe(context.Background(), Spec{Key: "a"})
	if err != nil {
		t.Fatalf("existing hub refused at cap: %v", err)
	}
	shared.Close()
}

func TestInvalidSpecIsRejectedBeforeAnyHub(t *testing.T) {
	m := newTestManager(t, &stubResolver{}, nil)
	if _, err := m.Subscribe(context.Background(), Spec{Key: "k", Grep: "["}); !errors.Is(err, ErrInvalidSpec) {
		t.Fatalf("err = %v", err)
	}
	if m.HubCount() != 0 {
		t.Errorf("hub created for invalid spec")
	}
}

func TestScopeNotFoundFromResolverIsReported(t *testing.T) {
	res := &errResolver{err: ErrScopeNotFound}
	m := newTestManager(t, &stubResolver{}, func(c *Config) { c.Resolver = res })
	sub, _ := m.Subscribe(context.Background(), Spec{Key: "gone"})
	defer sub.Close()
	// The refresh error is logged and the hub keeps running with no members.
	time.Sleep(100 * time.Millisecond)
	if m.HubCount() != 1 {
		t.Errorf("hub count = %d", m.HubCount())
	}
}

type errResolver struct{ err error }

func (e *errResolver) Resolve(context.Context, Spec) (Resolution, error) {
	return Resolution{}, e.err
}

func contains(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("condition not met within 5s")
}

// waitSources drains frames until a sources frame lists n containers and
// returns it.
func waitSources(t *testing.T, sub *Subscription, n int) Frame {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case f := <-sub.C:
			if f.Type != "sources" {
				continue
			}
			var body struct {
				Containers []json.RawMessage `json:"containers"`
			}
			json.Unmarshal(f.Data, &body)
			if len(body.Containers) == n {
				return f
			}
		case <-deadline:
			t.Fatalf("no sources frame with %d containers", n)
		}
	}
}

// readFrameContaining waits for a frame of typ whose payload contains substr.
func readFrameContaining(t *testing.T, sub *Subscription, typ, substr string) Frame {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case f := <-sub.C:
			if f.Type == typ && strings.Contains(string(f.Data), substr) {
				return f
			}
		case <-deadline:
			t.Fatalf("no %q frame containing %q", typ, substr)
		}
	}
}
