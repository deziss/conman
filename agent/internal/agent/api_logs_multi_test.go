package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	goruntime "runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	conmanruntime "conman-agent/internal/runtime"
	"conman-agent/pkg/protocol"

	"github.com/gorilla/websocket"
)

// fakeMultiStream is a LogStream fed by the test. Close unblocks Next, as the
// real providers do. finish(err) ends the stream after the queued lines.
type fakeMultiStream struct {
	ch     chan conmanruntime.LogLine
	done   chan struct{}
	endErr error
	once   sync.Once
}

func newFakeMultiStream() *fakeMultiStream {
	return &fakeMultiStream{ch: make(chan conmanruntime.LogLine, 10000), done: make(chan struct{})}
}

func (s *fakeMultiStream) Next() (conmanruntime.LogLine, error) {
	select {
	case l, ok := <-s.ch:
		if !ok {
			if s.endErr != nil {
				return conmanruntime.LogLine{}, s.endErr
			}
			return conmanruntime.LogLine{}, io.EOF
		}
		return l, nil
	case <-s.done:
		return conmanruntime.LogLine{}, io.EOF
	}
}

func (s *fakeMultiStream) Close() error {
	s.once.Do(func() { close(s.done) })
	return nil
}

func (s *fakeMultiStream) push(stream, msg string) {
	s.ch <- conmanruntime.LogLine{TS: time.Now(), Stream: stream, Msg: msg}
}

// finish ends the stream after everything already pushed. A non-nil err is
// returned by Next once the queue is drained.
func (s *fakeMultiStream) finish(err error) {
	s.endErr = err
	close(s.ch)
}

func (s *fakeMultiStream) closed() bool {
	select {
	case <-s.done:
		return true
	default:
		return false
	}
}

// fakeLogsRuntime hands out fakeMultiStreams. Only ContainerLogs and
// Capabilities are implemented; any other call panics on the nil embed.
type fakeLogsRuntime struct {
	conmanruntime.ContainerRuntime
	mu      sync.Mutex
	streams map[string]*fakeMultiStream
	errs    map[string]error
	nsByID  map[string]string
}

func newFakeLogsRuntime() *fakeLogsRuntime {
	return &fakeLogsRuntime{
		streams: map[string]*fakeMultiStream{},
		errs:    map[string]error{},
		nsByID:  map[string]string{},
	}
}

func (f *fakeLogsRuntime) Capabilities(context.Context) map[string]protocol.Capability {
	return map[string]protocol.Capability{
		protocol.CapContainerLogs: {Supported: false, Reason: "fake: no log source"},
	}
}

func (f *fakeLogsRuntime) ContainerLogs(ctx context.Context, id string, _ conmanruntime.LogsOptions) (conmanruntime.LogStream, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.errs[id]; err != nil {
		return nil, err
	}
	ns, _ := conmanruntime.NamespaceFromContext(ctx)
	f.nsByID[id] = ns
	s := newFakeMultiStream()
	f.streams[id] = s
	return s, nil
}

func (f *fakeLogsRuntime) stream(t *testing.T, id string) *fakeMultiStream {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		f.mu.Lock()
		s := f.streams[id]
		f.mu.Unlock()
		if s != nil {
			return s
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("no log stream opened for %q", id)
	return nil
}

func newMultiLogServer(t *testing.T, rt conmanruntime.ContainerRuntime) *httptest.Server {
	t.Helper()
	a := &Agent{cfg: &Config{ServerToken: testServerToken}, runtime: rt}
	srv := httptest.NewServer(a.scrapeHandler())
	t.Cleanup(srv.Close)
	return srv
}

// dialMultiLogs opens /api/logs/multi with the query string already encoded.
func dialMultiLogs(t *testing.T, srv *httptest.Server, rawQuery string) *websocket.Conn {
	t.Helper()
	url := "ws" + strings.TrimPrefix(srv.URL, "http") + "/api/logs/multi?" + rawQuery
	conn, _, err := websocket.DefaultDialer.Dial(url, http.Header{"X-Agent-Token": []string{testServerToken}})
	if err != nil {
		t.Fatalf("dial %s: %v", rawQuery, err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func sendMultiOp(t *testing.T, conn *websocket.Conn, op any) {
	t.Helper()
	data, err := json.Marshal(op)
	if err != nil {
		t.Fatal(err)
	}
	if err := conn.WriteMessage(websocket.TextMessage, data); err != nil {
		t.Fatalf("send op: %v", err)
	}
}

// multiFrame decodes every server->agent frame shape in the contract.
type multiFrame struct {
	Type   string             `json:"type"`
	Lines  []multiLogWireLine `json:"lines"`
	C      string             `json:"c"`
	N      uint64             `json:"n"`
	State  string             `json:"state"`
	Reason string             `json:"reason"`
}

// multiCollector accumulates frames as they arrive.
type multiCollector struct {
	lines    map[string][]string
	dropped  map[string]uint64
	sources  []multiFrame
	maxFrame int
	frames   int
}

func newMultiCollector() *multiCollector {
	return &multiCollector{lines: map[string][]string{}, dropped: map[string]uint64{}}
}

func (c *multiCollector) add(f multiFrame) {
	c.frames++
	switch f.Type {
	case "lines":
		if len(f.Lines) > c.maxFrame {
			c.maxFrame = len(f.Lines)
		}
		for _, l := range f.Lines {
			c.lines[l.C] = append(c.lines[l.C], l.M)
		}
	case "dropped":
		c.dropped[f.C] += f.N
	case "source":
		c.sources = append(c.sources, f)
	}
}

func (c *multiCollector) hasSource(id, state string) bool {
	for _, s := range c.sources {
		if s.C == id && s.State == state {
			return true
		}
	}
	return false
}

func (c *multiCollector) sourceFrame(id, state string) (multiFrame, bool) {
	for _, s := range c.sources {
		if s.C == id && s.State == state {
			return s, true
		}
	}
	return multiFrame{}, false
}

func (c *multiCollector) totalLines() int {
	n := 0
	for _, v := range c.lines {
		n += len(v)
	}
	return n
}

// collect reads frames into c until done reports true or the timeout passes.
func collect(t *testing.T, conn *websocket.Conn, c *multiCollector, timeout time.Duration, done func(*multiCollector) bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for !done(c) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out; lines=%d dropped=%v sources=%+v", c.totalLines(), c.dropped, c.sources)
		}
		_ = conn.SetReadDeadline(deadline)
		_, msg, err := conn.ReadMessage()
		if err != nil {
			t.Fatalf("read: %v (lines=%d dropped=%v)", err, c.totalLines(), c.dropped)
		}
		var f multiFrame
		if err := json.Unmarshal(msg, &f); err != nil {
			t.Fatalf("bad frame %q: %v", msg, err)
		}
		c.add(f)
	}
}

func TestMultiLogsRequiresAgentToken(t *testing.T) {
	srv := newMultiLogServer(t, newFakeLogsRuntime())
	url := "ws" + strings.TrimPrefix(srv.URL, "http") + "/api/logs/multi?targets=a"
	_, resp, err := websocket.DefaultDialer.Dial(url, nil)
	if err == nil {
		t.Fatal("dial without token succeeded")
	}
	if resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status = %v, want 401", resp)
	}
}

func TestMultiLogsRejectsBadQueriesBeforeUpgrade(t *testing.T) {
	srv := newMultiLogServer(t, newFakeLogsRuntime())

	var many []string
	for i := 0; i <= multiLogMaxTargets; i++ {
		many = append(many, fmt.Sprintf("c%d", i))
	}
	cases := map[string]string{
		"too many targets": "targets=" + strings.Join(many, ","),
		"space in id":      "targets=a%20b",
		"leading dash":     "targets=-rm",
		"duplicate":        "targets=a,a",
		"tail too large":   "targets=a&tail=5001",
		"tail negative":    "targets=a&tail=-1",
		"bad since":        "targets=a&since=yesterday",
		"bad follow":       "targets=a&follow=yes",
		"bad stream":       "targets=a&streams=stdout,trace",
	}
	for name, q := range cases {
		t.Run(name, func(t *testing.T) {
			url := "ws" + strings.TrimPrefix(srv.URL, "http") + "/api/logs/multi?" + q
			_, resp, err := websocket.DefaultDialer.Dial(url, http.Header{"X-Agent-Token": []string{testServerToken}})
			if err == nil {
				t.Fatal("upgrade succeeded for an invalid query")
			}
			if resp == nil || resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("status = %v, want 400", resp)
			}
		})
	}
}

func TestMultiLogsBatchesAndKeepsOrderPerContainer(t *testing.T) {
	rt := newFakeLogsRuntime()
	srv := newMultiLogServer(t, rt)
	conn := dialMultiLogs(t, srv, "targets=a,b&follow=1")
	sa, sb := rt.stream(t, "a"), rt.stream(t, "b")

	const n = 300
	for i := 0; i < n; i++ {
		sa.push("stdout", fmt.Sprintf("a-%06d", i))
		sb.push("stdout", fmt.Sprintf("b-%06d", i))
	}

	c := newMultiCollector()
	collect(t, conn, c, 5*time.Second, func(c *multiCollector) bool { return c.totalLines() == 2*n })

	if c.maxFrame > multiLogBatchLines {
		t.Fatalf("lines frame carried %d lines, max is %d", c.maxFrame, multiLogBatchLines)
	}
	if c.maxFrame < 2 {
		t.Fatalf("no batching: largest lines frame had %d line(s) for %d lines", c.maxFrame, 2*n)
	}
	for _, id := range []string{"a", "b"} {
		got := c.lines[id]
		if len(got) != n {
			t.Fatalf("%s: got %d lines, want %d", id, len(got), n)
		}
		for i, m := range got {
			if want := fmt.Sprintf("%s-%06d", id, i); m != want {
				t.Fatalf("%s line %d = %q, want %q (order broken)", id, i, m, want)
			}
		}
	}
}

func TestMultiLogsFlushesPartialBatchOnTimer(t *testing.T) {
	rt := newFakeLogsRuntime()
	srv := newMultiLogServer(t, rt)
	conn := dialMultiLogs(t, srv, "targets=a&follow=1")
	sa := rt.stream(t, "a")

	for i := 0; i < 3; i++ {
		sa.push("stdout", fmt.Sprintf("m%d", i))
	}
	start := time.Now()
	c := newMultiCollector()
	collect(t, conn, c, 2*time.Second, func(c *multiCollector) bool { return c.totalLines() == 3 })
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("partial batch took %v to flush; the 100ms timer should fire", elapsed)
	}
	if c.maxFrame != 3 {
		t.Fatalf("expected one frame of 3 lines, largest frame had %d", c.maxFrame)
	}
}

func TestMultiLogsRateCapDropsAndReports(t *testing.T) {
	frozen := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	orig := multiLogNow
	multiLogNow = func() time.Time { return frozen }
	defer func() { multiLogNow = orig }()

	rt := newFakeLogsRuntime()
	srv := newMultiLogServer(t, rt)
	conn := dialMultiLogs(t, srv, "targets=a&follow=1")
	sa := rt.stream(t, "a")

	const total = 2500
	for i := 0; i < total; i++ {
		sa.push("stdout", strconv.Itoa(i))
	}
	sa.finish(nil)

	c := newMultiCollector()
	collect(t, conn, c, 5*time.Second, func(c *multiCollector) bool {
		return c.hasSource("a", "closed") && c.totalLines() == multiLogLineRate && c.dropped["a"] == total-multiLogLineRate
	})
	// Lines beyond the cap in this window are the ones dropped, not the head.
	if got := c.lines["a"][0]; got != "0" {
		t.Fatalf("first accepted line = %q, want 0", got)
	}
}

func TestMultiLogsAddAndRemoveWithoutReconnect(t *testing.T) {
	rt := newFakeLogsRuntime()
	srv := newMultiLogServer(t, rt)
	conn := dialMultiLogs(t, srv, "follow=1")

	sendMultiOp(t, conn, map[string]any{"op": "add", "targets": []map[string]string{{"id": "a"}, {"id": "b"}}})
	sa, sb := rt.stream(t, "a"), rt.stream(t, "b")
	sa.push("stdout", "a1")
	sb.push("stdout", "b1")

	c := newMultiCollector()
	collect(t, conn, c, 3*time.Second, func(c *multiCollector) bool {
		return len(c.lines["a"]) == 1 && len(c.lines["b"]) == 1
	})

	sendMultiOp(t, conn, map[string]any{"op": "remove", "ids": []string{"a"}})
	collect(t, conn, c, 3*time.Second, func(c *multiCollector) bool { return c.hasSource("a", "closed") })
	if s, _ := c.sourceFrame("a", "closed"); s.Reason != "removed" {
		t.Fatalf("closed reason = %q, want removed", s.Reason)
	}
	if !sa.closed() {
		t.Fatal("removed stream was not closed")
	}

	// Lines pushed after removal must not appear; b keeps flowing on the same socket.
	sa.push("stdout", "a2")
	sb.push("stdout", "b2")
	collect(t, conn, c, 3*time.Second, func(c *multiCollector) bool { return len(c.lines["b"]) == 2 })
	if got := c.lines["a"]; len(got) != 1 {
		t.Fatalf("removed container still streaming: %v", got)
	}
}

func TestMultiLogsTargetCapAppliesToAdds(t *testing.T) {
	rt := newFakeLogsRuntime()
	srv := newMultiLogServer(t, rt)
	var ids []string
	for i := 0; i < multiLogMaxTargets; i++ {
		ids = append(ids, fmt.Sprintf("t%d", i))
	}
	conn := dialMultiLogs(t, srv, "targets="+strings.Join(ids, ",")+"&follow=1")
	rt.stream(t, "t0")

	sendMultiOp(t, conn, map[string]any{"op": "add", "targets": []map[string]string{{"id": "extra"}}})
	c := newMultiCollector()
	collect(t, conn, c, 3*time.Second, func(c *multiCollector) bool { return c.hasSource("extra", "error") })
	if s, _ := c.sourceFrame("extra", "error"); !strings.Contains(s.Reason, "too many targets") {
		t.Fatalf("reason = %q, want a too-many-targets message", s.Reason)
	}
}

func TestMultiLogsErrorSources(t *testing.T) {
	rt := newFakeLogsRuntime()
	rt.errs["nolog"] = fmt.Errorf("container logs: %w", conmanruntime.ErrNotSupported)
	rt.errs["missing"] = errors.New("no such container")
	srv := newMultiLogServer(t, rt)
	conn := dialMultiLogs(t, srv, "targets=nolog,missing,mid&follow=1")
	sm := rt.stream(t, "mid")
	sm.push("stdout", "before-failure")
	sm.finish(errors.New("boom"))

	sendMultiOp(t, conn, map[string]any{"op": "add", "targets": []map[string]string{{"id": "-rm"}}})

	c := newMultiCollector()
	collect(t, conn, c, 3*time.Second, func(c *multiCollector) bool {
		return c.hasSource("nolog", "error") && c.hasSource("missing", "error") &&
			c.hasSource("mid", "error") && c.hasSource("-rm", "error")
	})
	if s, _ := c.sourceFrame("nolog", "error"); !strings.Contains(s.Reason, "501") || !strings.Contains(s.Reason, "not supported") {
		t.Fatalf("unsupported reason = %q, want the 501 wording", s.Reason)
	}
	if s, _ := c.sourceFrame("missing", "error"); !strings.Contains(s.Reason, "no such container") {
		t.Fatalf("missing reason = %q", s.Reason)
	}
	if s, _ := c.sourceFrame("mid", "error"); s.Reason != "boom" {
		t.Fatalf("mid-stream reason = %q, want boom", s.Reason)
	}
	if got := c.lines["mid"]; len(got) != 1 || got[0] != "before-failure" {
		t.Fatalf("mid lines = %v; the line before the failure must still arrive", got)
	}
}

func TestMultiLogsStreamFilterAndNamespace(t *testing.T) {
	rt := newFakeLogsRuntime()
	srv := newMultiLogServer(t, rt)
	conn := dialMultiLogs(t, srv, "targets=a@k8s.io,b&follow=1&streams=stdout")
	sa, sb := rt.stream(t, "a"), rt.stream(t, "b")

	sa.push("stderr", "hidden-err")
	sa.push("stdout", "shown")
	sb.push("stdout", "b-end")
	sa.push("stdout", "a-end")

	c := newMultiCollector()
	collect(t, conn, c, 3*time.Second, func(c *multiCollector) bool { return c.totalLines() == 3 })
	for _, m := range c.lines["a"] {
		if m == "hidden-err" {
			t.Fatal("stderr line leaked through streams=stdout")
		}
	}
	rt.mu.Lock()
	nsA, nsB := rt.nsByID["a"], rt.nsByID["b"]
	rt.mu.Unlock()
	if nsA != "k8s.io" || nsB != "" {
		t.Fatalf("namespaces = a:%q b:%q, want a:k8s.io b:empty", nsA, nsB)
	}
}

func TestMultiLogsFollowZeroClosesWhenStreamsEnd(t *testing.T) {
	rt := newFakeLogsRuntime()
	srv := newMultiLogServer(t, rt)
	conn := dialMultiLogs(t, srv, "targets=a&follow=0&tail=5")
	sa := rt.stream(t, "a")
	sa.push("stdout", "one")
	sa.finish(nil)

	c := newMultiCollector()
	collect(t, conn, c, 3*time.Second, func(c *multiCollector) bool { return c.hasSource("a", "closed") })
	if got := c.lines["a"]; len(got) != 1 {
		t.Fatalf("lines = %v, want the one queued line", got)
	}
	// Once every stream has ended, the server closes the socket itself.
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, _, err := conn.ReadMessage(); err == nil {
		t.Fatal("socket stayed open after all follow=0 streams ended")
	}
}

func TestMultiLogsInvalidControlFrameClosesSocket(t *testing.T) {
	rt := newFakeLogsRuntime()
	srv := newMultiLogServer(t, rt)
	conn := dialMultiLogs(t, srv, "targets=a&follow=1")
	rt.stream(t, "a")
	if err := conn.WriteMessage(websocket.TextMessage, []byte(`{"op":"explode"}`)); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	_, _, err := conn.ReadMessage()
	var ce *websocket.CloseError
	if !errors.As(err, &ce) || ce.Code != websocket.CloseUnsupportedData {
		t.Fatalf("read err = %v, want close 1003", err)
	}
}

// settledGoroutines waits for the goroutine count to stop changing, so the
// baseline is not taken while earlier tests are still winding down.
func settledGoroutines() int {
	prev := -1
	for i := 0; i < 100; i++ {
		n := goruntime.NumGoroutine()
		if n == prev {
			return n
		}
		prev = n
		time.Sleep(20 * time.Millisecond)
	}
	return prev
}

func TestMultiLogsShutdownLeavesNoGoroutines(t *testing.T) {
	base := settledGoroutines()

	rt := newFakeLogsRuntime()
	srv := newMultiLogServer(t, rt)
	var all []*fakeMultiStream

	// Four followed sockets, closed by the client while streaming.
	for i := 0; i < 4; i++ {
		ids := []string{fmt.Sprintf("c%d-x", i), fmt.Sprintf("c%d-y", i), fmt.Sprintf("c%d-z", i)}
		conn := dialMultiLogs(t, srv, "targets="+strings.Join(ids, ",")+"&follow=1")
		c := newMultiCollector()
		for _, id := range ids {
			s := rt.stream(t, id)
			all = append(all, s)
			s.push("stdout", "hello")
		}
		collect(t, conn, c, 3*time.Second, func(c *multiCollector) bool { return c.totalLines() == len(ids) })
		_ = conn.Close()
	}

	// One follow=0 socket that the server closes once its streams end.
	conn := dialMultiLogs(t, srv, "targets=e1,e2&follow=0")
	for _, id := range []string{"e1", "e2"} {
		s := rt.stream(t, id)
		all = append(all, s)
		s.finish(nil)
	}
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	for {
		if _, _, err := conn.ReadMessage(); err != nil {
			break
		}
	}

	deadline := time.Now().Add(5 * time.Second)
	for _, s := range all {
		for !s.closed() {
			if time.Now().After(deadline) {
				t.Fatal("a log stream was never closed after its socket ended")
			}
			time.Sleep(10 * time.Millisecond)
		}
	}

	srv.Close()
	deadline = time.Now().Add(5 * time.Second)
	for goruntime.NumGoroutine() > base {
		if time.Now().After(deadline) {
			buf := make([]byte, 1<<20)
			n := goruntime.Stack(buf, true)
			t.Fatalf("goroutines: base=%d now=%d\n%s", base, goruntime.NumGoroutine(), buf[:n])
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// The writer must never block the producers: a full queue evicts the oldest
// line and counts it for its container. Source frames are kept.
func TestMultiLogHubEvictsOldestWhenFull(t *testing.T) {
	h := newMultiLogHub()
	h.pushSource(multiLogWireSource{Type: "source", C: "a", State: "open"})
	// The source frame takes one slot, so the last `extra+1` pushes evict
	// `extra+1` lines.
	const extra = 10
	for i := 0; i < multiLogQueueCap+extra; i++ {
		h.pushLine(multiLogWireLine{C: "a", M: strconv.Itoa(i)})
	}
	if got := h.pending(); got != multiLogQueueCap {
		t.Fatalf("pending = %d, want cap %d", got, multiLogQueueCap)
	}
	if got := h.takeDropped()["a"]; got != extra+1 {
		t.Fatalf("dropped = %d, want %d", got, extra+1)
	}
	items := h.take(multiLogQueueCap)
	if items[0].source == nil || items[0].source.State != "open" {
		t.Fatal("source frame was evicted; only lines may be dropped while lines are queued")
	}
	if got := items[1].line.M; got != strconv.Itoa(extra+1) {
		t.Fatalf("second item = %q, want the oldest surviving line %d", got, extra+1)
	}
	if got := items[len(items)-1].line.M; got != strconv.Itoa(multiLogQueueCap+extra-1) {
		t.Fatalf("newest line = %q, want the most recent push", got)
	}
}

func TestMultiLogLimiterWindow(t *testing.T) {
	var l multiLogLimiter
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	accepted := 0
	for i := 0; i < multiLogLineRate+100; i++ {
		if l.allow(t0) {
			accepted++
		}
	}
	if accepted != multiLogLineRate {
		t.Fatalf("accepted %d in one window, want %d", accepted, multiLogLineRate)
	}
	if !l.allow(t0.Add(time.Second)) {
		t.Fatal("next window should accept again")
	}
}
