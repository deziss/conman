package agent

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	conmanruntime "conman-agent/internal/runtime"
	"conman-agent/pkg/protocol"

	"github.com/gorilla/websocket"
)

// logStreamRuntime is a manager runtime whose service logs are a fixed list of
// lines. It records the options each call received.
type logStreamRuntime struct {
	swarmManagerRuntime
	lines   []conmanruntime.LogLine
	err     error
	mu      sync.Mutex
	gotID   string
	gotOpts conmanruntime.LogsOptions
}

func (r *logStreamRuntime) SwarmServiceLogs(_ context.Context, id string, opts conmanruntime.LogsOptions) (conmanruntime.LogStream, error) {
	r.mu.Lock()
	r.gotID, r.gotOpts = id, opts
	r.mu.Unlock()
	if r.err != nil {
		return nil, r.err
	}
	return &fixedLogStream{lines: r.lines}, nil
}

type fixedLogStream struct {
	lines []conmanruntime.LogLine
}

func (s *fixedLogStream) Next() (conmanruntime.LogLine, error) {
	if len(s.lines) == 0 {
		return conmanruntime.LogLine{}, io.EOF
	}
	l := s.lines[0]
	s.lines = s.lines[1:]
	return l, nil
}

func (s *fixedLogStream) Close() error { return nil }

// dialSwarmLogs opens the logs WebSocket against the handler through a real
// httptest server, so the upgrade path runs.
func dialSwarmLogs(t *testing.T, a *Agent, rawQuery string) (*websocket.Conn, *http.Response, error) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(a.handleSwarmServiceLogs))
	t.Cleanup(srv.Close)
	u := "ws" + strings.TrimPrefix(srv.URL, "http") + "/api/swarm/services/logs?" + rawQuery
	return websocket.DefaultDialer.Dial(u, nil)
}

func TestSwarmServiceLogsStreamsLinesAsFrames(t *testing.T) {
	ts := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	rt := &logStreamRuntime{lines: []conmanruntime.LogLine{
		{TS: ts, Msg: "started"},
		{TS: ts.Add(time.Second), Msg: "listening on 80"},
	}}
	a := newRouteTestAgent(t)
	a.runtime = rt

	conn, _, err := dialSwarmLogs(t, a, "id=svc1&tail=20&since=2026-12-11T11:00:00Z")
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	var frames []string
	for {
		_, msg, err := conn.ReadMessage()
		if err != nil {
			break
		}
		frames = append(frames, string(msg))
	}
	if len(frames) != 2 {
		t.Fatalf("frames = %q, want two", frames)
	}
	if frames[0] != ts.Format(time.RFC3339Nano)+" started\n" || frames[1] != ts.Add(time.Second).Format(time.RFC3339Nano)+" listening on 80\n" {
		t.Fatalf("frames = %q, want \"<rfc3339> <line>\\n\" shape", frames)
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if rt.gotID != "svc1" || !rt.gotOpts.Follow || !rt.gotOpts.Timestamps || rt.gotOpts.Tail != "20" || rt.gotOpts.Since != "2026-12-11T11:00:00Z" {
		t.Fatalf("runtime got id=%q opts=%+v", rt.gotID, rt.gotOpts)
	}
}

func TestSwarmServiceLogsDefaultsTailTo100(t *testing.T) {
	rt := &logStreamRuntime{}
	a := newRouteTestAgent(t)
	a.runtime = rt
	conn, _, err := dialSwarmLogs(t, a, "id=svc1")
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	conn.Close()
	time.Sleep(50 * time.Millisecond)
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if rt.gotOpts.Tail != "100" {
		t.Fatalf("tail = %q, want 100", rt.gotOpts.Tail)
	}
}

func TestSwarmServiceLogsRuntimeErrorIsSentAsFrame(t *testing.T) {
	rt := &logStreamRuntime{err: io.ErrUnexpectedEOF}
	a := newRouteTestAgent(t)
	a.runtime = rt
	conn, _, err := dialSwarmLogs(t, a, "id=svc1")
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, msg, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if !strings.Contains(string(msg), "Error getting service logs") {
		t.Fatalf("frame = %q, want the error prefix", msg)
	}
}

func TestSwarmServiceLogsRejectsBadIDBeforeUpgrade(t *testing.T) {
	rt := &logStreamRuntime{}
	a := newRouteTestAgent(t)
	a.runtime = rt
	for _, q := range []string{"", "id=-lead", "id=a%2Fb"} {
		rec := httptest.NewRecorder()
		u := &url.URL{Path: "/api/swarm/services/logs", RawQuery: q}
		a.handleSwarmServiceLogs(rec, httptest.NewRequest(http.MethodGet, u.String(), nil))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("query %q: status = %d, want 400", q, rec.Code)
		}
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if rt.gotID != "" {
		t.Fatalf("invalid id reached the runtime: %q", rt.gotID)
	}
}

func TestSwarmServiceLogsWorkerReturns501BeforeUpgrade(t *testing.T) {
	a := newRouteTestAgent(t)
	a.runtime = swarmWorkerRuntime{}
	rec := httptest.NewRecorder()
	a.handleSwarmServiceLogs(rec, httptest.NewRequest(http.MethodGet, "/api/swarm/services/logs?id=svc1", nil))
	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("status = %d, want 501", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), protocol.CapSwarmServices) {
		t.Fatalf("body = %q, want the swarm capability named", rec.Body.String())
	}
}
