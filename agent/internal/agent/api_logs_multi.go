package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	conmanruntime "conman-agent/internal/runtime"
	"conman-agent/pkg/protocol"

	"github.com/gorilla/websocket"
)

// WS /api/logs/multi fans the logs of many containers into one socket. The
// wire contract is docs/plans/2026-12-11-phase4-logs-contract.md.
//
// Concurrency layout, per connection:
//   - the handler goroutine owns the session map and runs the control loop;
//   - one reader goroutine parses server->agent control frames;
//   - one writer goroutine drains the hub queue and is the only ws writer;
//   - one goroutine per target reads LogStream.Next and pushes into the hub.
//
// Every goroutine is joined before the handler returns. The number of
// goroutines is therefore bounded by the target cap (200) plus three.
const (
	multiLogMaxTargets  = 200
	multiLogMaxTail     = 5000
	multiLogDefaultTail = 100
	multiLogLineRate    = 2000 // lines per second per container
	multiLogBatchLines  = 256  // lines per "lines" frame, and the early-flush threshold
	multiLogFlushEvery  = 100 * time.Millisecond
	multiLogQueueCap    = 4096 // pending items across all containers
	multiLogWriteWait   = 10 * time.Second
	multiLogMaxControl  = 64 << 10
	multiLogMaxIDLength = 128
)

// multiLogNow is the rate limiter's clock. Tests replace it to make the
// one-second windows deterministic.
var multiLogNow = time.Now

// multiLogTarget is one container to follow. NS is a containerd namespace and
// is empty for runtimes without namespaces.
type multiLogTarget struct {
	ID string `json:"id"`
	NS string `json:"ns,omitempty"`
}

// multiLogOp is a server->agent control frame.
type multiLogOp struct {
	Op      string           `json:"op"`
	Targets []multiLogTarget `json:"targets,omitempty"`
	IDs     []string         `json:"ids,omitempty"`
}

type multiLogWireLine struct {
	C string `json:"c"`
	T string `json:"t"`
	S string `json:"s"`
	M string `json:"m"`
}

type multiLogWireLines struct {
	Type  string             `json:"type"`
	Lines []multiLogWireLine `json:"lines"`
}

type multiLogWireDropped struct {
	Type string `json:"type"`
	C    string `json:"c"`
	N    uint64 `json:"n"`
}

type multiLogWireSource struct {
	Type   string `json:"type"`
	C      string `json:"c"`
	State  string `json:"state"`
	Reason string `json:"reason,omitempty"`
}

// multiLogItem is one queued frame: exactly one field is set.
type multiLogItem struct {
	line   *multiLogWireLine
	source *multiLogWireSource
}

// multiLogHub is the bounded queue between the per-container readers and the
// single writer. It never blocks a producer. When full it evicts the oldest
// line and counts it as dropped for that container, so a slow client loses
// history instead of stalling the log streams. Source frames are only evicted
// when the queue holds nothing else.
type multiLogHub struct {
	mu      sync.Mutex
	items   []multiLogItem
	dropped map[string]uint64
	notify  chan struct{} // capacity 1; signalled when a full batch is pending
}

func newMultiLogHub() *multiLogHub {
	return &multiLogHub{dropped: map[string]uint64{}, notify: make(chan struct{}, 1)}
}

func (h *multiLogHub) pushLine(l multiLogWireLine) {
	h.mu.Lock()
	if len(h.items) >= multiLogQueueCap {
		h.evictLocked()
	}
	h.items = append(h.items, multiLogItem{line: &l})
	pending := len(h.items)
	h.mu.Unlock()
	if pending >= multiLogBatchLines {
		h.wake()
	}
}

func (h *multiLogHub) pushSource(s multiLogWireSource) {
	h.mu.Lock()
	if len(h.items) >= multiLogQueueCap {
		h.evictLocked()
	}
	h.items = append(h.items, multiLogItem{source: &s})
	pending := len(h.items)
	h.mu.Unlock()
	if pending >= multiLogBatchLines {
		h.wake()
	}
}

func (h *multiLogHub) addDropped(c string, n uint64) {
	h.mu.Lock()
	h.dropped[c] += n
	h.mu.Unlock()
}

func (h *multiLogHub) wake() {
	select {
	case h.notify <- struct{}{}:
	default:
	}
}

// evictLocked removes one item to make room. Caller holds h.mu.
func (h *multiLogHub) evictLocked() {
	for i := range h.items {
		if h.items[i].line == nil {
			continue
		}
		h.dropped[h.items[i].line.C]++
		h.removeLocked(i)
		return
	}
	// Only control frames are queued. Drop the oldest so memory stays bounded.
	h.removeLocked(0)
}

func (h *multiLogHub) removeLocked(i int) {
	if i == 0 {
		h.items[0] = multiLogItem{}
		h.items = h.items[1:]
	} else {
		h.items = append(h.items[:i], h.items[i+1:]...)
	}
	if len(h.items) == 0 {
		h.items = nil
	}
}

// take removes up to max items from the head of the queue, preserving order.
func (h *multiLogHub) take(max int) []multiLogItem {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := max
	if len(h.items) < n {
		n = len(h.items)
	}
	if n == 0 {
		return nil
	}
	out := make([]multiLogItem, n)
	copy(out, h.items[:n])
	h.items = h.items[n:]
	if len(h.items) == 0 {
		h.items = nil
	}
	return out
}

func (h *multiLogHub) pending() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.items)
}

func (h *multiLogHub) takeDropped() map[string]uint64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.dropped) == 0 {
		return nil
	}
	d := h.dropped
	h.dropped = map[string]uint64{}
	return d
}

// multiLogLimiter is a fixed one-second window of multiLogLineRate lines.
type multiLogLimiter struct {
	started     bool
	windowStart time.Time
	count       int
}

func (l *multiLogLimiter) allow(now time.Time) bool {
	if !l.started || now.Sub(l.windowStart) >= time.Second {
		l.started = true
		l.windowStart = now
		l.count = 0
	}
	if l.count >= multiLogLineRate {
		return false
	}
	l.count++
	return true
}

type multiLogSession struct {
	target  multiLogTarget
	cancel  context.CancelFunc
	removed atomic.Bool
}

type multiLogControl struct {
	op  multiLogOp
	err error
}

// multiLogRun holds the state of one WS connection.
type multiLogRun struct {
	agent    *Agent
	ws       *websocket.Conn
	ctx      context.Context
	cancel   context.CancelFunc
	hub      *multiLogHub
	follow   bool
	tail     string
	since    string
	streams  map[string]bool
	sessions map[string]*multiLogSession // owned by the control loop
	exited   chan *multiLogSession
	ctrl     chan multiLogControl
	finish   chan struct{} // closed to flush once more and stop
	writerOK chan struct{} // closed when the writer has returned
	wg       sync.WaitGroup
}

// handleStreamLogsMulti serves WS /api/logs/multi. Every query error is
// reported before the upgrade, as a plain HTTP 400.
func (a *Agent) handleStreamLogsMulti(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	targets, err := parseMultiLogTargets(q.Get("targets"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	tail, err := parseMultiLogTail(q.Get("tail"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	since, err := parseMultiLogSince(q.Get("since"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	follow, err := parseMultiLogFollow(q.Get("follow"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	streams, err := parseMultiLogStreams(q.Get("streams"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	ws, err := a.websocketUpgrader().Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer ws.Close()
	ws.SetReadLimit(multiLogMaxControl)

	// Streams outlive the request, so they hang off Background. The per-request
	// context would not carry a ?ns= value anyway, since ns is per target.
	ctx, cancel := context.WithCancel(context.Background())
	run := &multiLogRun{
		agent:    a,
		ws:       ws,
		ctx:      ctx,
		cancel:   cancel,
		hub:      newMultiLogHub(),
		follow:   follow,
		tail:     tail,
		since:    since,
		streams:  streams,
		sessions: map[string]*multiLogSession{},
		exited:   make(chan *multiLogSession),
		ctrl:     make(chan multiLogControl),
		finish:   make(chan struct{}),
		writerOK: make(chan struct{}),
	}

	finished := run.serve(targets)
	if finished {
		// Every stream ended in a non-follow request: flush what is queued, then close.
		close(run.finish)
		<-run.writerOK
	}
	cancel()
	_ = ws.Close()
	run.wg.Wait()
}

// serve runs the control loop until the client leaves, a control frame is
// invalid, the writer fails, or (follow=0 only) every stream has ended. It
// returns true in the last case.
func (r *multiLogRun) serve(initial []multiLogTarget) bool {
	r.wg.Add(2)
	go r.readLoop()
	go r.writeLoop()

	for _, t := range initial {
		r.start(t)
	}
	if !r.follow && len(r.sessions) == 0 {
		return true
	}
	for {
		select {
		case <-r.ctx.Done():
			return false
		case c := <-r.ctrl:
			if c.err != nil {
				return false
			}
			r.apply(c.op)
		case s := <-r.exited:
			if r.sessions[s.target.ID] == s {
				delete(r.sessions, s.target.ID)
			}
			if !r.follow && len(r.sessions) == 0 {
				return true
			}
		}
	}
}

func (r *multiLogRun) apply(op multiLogOp) {
	switch op.Op {
	case "add":
		for _, t := range op.Targets {
			mt, err := validateMultiLogTarget(t.ID, t.NS)
			if err != nil {
				r.hub.pushSource(multiLogWireSource{Type: "source", C: t.ID, State: "error", Reason: err.Error()})
				continue
			}
			r.start(mt)
		}
	case "remove":
		for _, id := range op.IDs {
			s := r.sessions[id]
			if s == nil {
				continue
			}
			delete(r.sessions, id)
			s.removed.Store(true)
			s.cancel()
		}
	}
}

// start registers a session and launches its reader. Control goroutine only.
func (r *multiLogRun) start(t multiLogTarget) {
	if _, ok := r.sessions[t.ID]; ok {
		r.hub.pushSource(multiLogWireSource{Type: "source", C: t.ID, State: "error", Reason: "container is already in this stream"})
		return
	}
	if len(r.sessions) >= multiLogMaxTargets {
		r.hub.pushSource(multiLogWireSource{Type: "source", C: t.ID, State: "error", Reason: fmt.Sprintf("too many targets: max %d per stream", multiLogMaxTargets)})
		return
	}
	sctx, cancel := context.WithCancel(r.ctx)
	s := &multiLogSession{target: t, cancel: cancel}
	r.sessions[t.ID] = s
	r.wg.Add(1)
	go r.runSession(sctx, s)
}

// runSession reads one container's log stream into the hub. It exits when the
// stream ends, errors, or its context is cancelled. Cancelling closes the
// stream, which unblocks Next.
func (r *multiLogRun) runSession(ctx context.Context, s *multiLogSession) {
	defer r.wg.Done()
	defer s.cancel()
	defer r.notifyExit(s)

	id := s.target.ID
	streamCtx := conmanruntime.WithNamespace(ctx, s.target.NS)
	stream, err := r.agent.runtime.ContainerLogs(streamCtx, id, conmanruntime.LogsOptions{
		Follow:     r.follow,
		Tail:       r.tail,
		Since:      r.since,
		Timestamps: true,
	})
	if err != nil {
		r.hub.pushSource(multiLogWireSource{Type: "source", C: id, State: "error", Reason: r.agent.multiLogErrorReason(ctx, err)})
		return
	}
	defer stream.Close()
	stop := context.AfterFunc(ctx, func() { _ = stream.Close() })
	defer stop()

	r.hub.pushSource(multiLogWireSource{Type: "source", C: id, State: "open"})

	var limiter multiLogLimiter
	for {
		line, err := stream.Next()
		if err != nil {
			switch {
			case ctx.Err() != nil:
				reason := ""
				if s.removed.Load() {
					reason = "removed"
				}
				r.hub.pushSource(multiLogWireSource{Type: "source", C: id, State: "closed", Reason: reason})
			case errors.Is(err, io.EOF):
				r.hub.pushSource(multiLogWireSource{Type: "source", C: id, State: "closed"})
			default:
				r.hub.pushSource(multiLogWireSource{Type: "source", C: id, State: "error", Reason: err.Error()})
			}
			return
		}
		if !r.streams[line.Stream] {
			continue
		}
		if !limiter.allow(multiLogNow()) {
			r.hub.addDropped(id, 1)
			continue
		}
		ts := line.TS
		if ts.IsZero() {
			ts = multiLogNow()
		}
		r.hub.pushLine(multiLogWireLine{C: id, T: ts.Format(time.RFC3339Nano), S: line.Stream, M: line.Msg})
	}
}

// notifyExit tells the control loop a session has ended. It gives up when the
// connection is shutting down, so an exiting session never blocks.
func (r *multiLogRun) notifyExit(s *multiLogSession) {
	select {
	case r.exited <- s:
	case <-r.ctx.Done():
	}
}

// readLoop parses control frames. It is the only ws reader.
func (r *multiLogRun) readLoop() {
	defer r.wg.Done()
	send := func(c multiLogControl) bool {
		select {
		case r.ctrl <- c:
			return true
		case <-r.ctx.Done():
			return false
		}
	}
	for {
		_, msg, err := r.ws.ReadMessage()
		if err != nil {
			send(multiLogControl{err: err})
			return
		}
		var op multiLogOp
		if err := json.Unmarshal(msg, &op); err != nil || (op.Op != "add" && op.Op != "remove") {
			_ = r.ws.WriteControl(websocket.CloseMessage,
				websocket.FormatCloseMessage(websocket.CloseUnsupportedData, "invalid control frame"),
				time.Now().Add(time.Second))
			send(multiLogControl{err: errors.New("invalid control frame")})
			return
		}
		if !send(multiLogControl{op: op}) {
			return
		}
	}
}

// writeLoop is the only ws writer. It flushes every 100 ms, or as soon as a
// full batch is queued, and once more when finish is closed.
func (r *multiLogRun) writeLoop() {
	defer r.wg.Done()
	defer close(r.writerOK)
	ticker := time.NewTicker(multiLogFlushEvery)
	defer ticker.Stop()
	for {
		select {
		case <-r.ctx.Done():
			return
		case <-r.finish:
			_ = r.flush()
			return
		case <-ticker.C:
		case <-r.hub.notify:
		}
		if err := r.flush(); err != nil {
			r.cancel()
			return
		}
	}
}

// flush writes the drop counters, then everything queued when it started.
// Items that arrive during the flush wait for the next one, so a fast producer
// cannot hold the writer in this loop.
func (r *multiLogRun) flush() error {
	for c, n := range r.hub.takeDropped() {
		if err := r.writeJSON(multiLogWireDropped{Type: "dropped", C: c, N: n}); err != nil {
			return err
		}
	}
	remaining := r.hub.pending()
	for remaining > 0 {
		if r.ctx.Err() != nil {
			return r.ctx.Err()
		}
		batch := r.hub.take(min(remaining, multiLogBatchLines))
		if len(batch) == 0 {
			break
		}
		remaining -= len(batch)

		var lines []multiLogWireLine
		for _, it := range batch {
			if it.line != nil {
				lines = append(lines, *it.line)
				continue
			}
			if err := r.writeLines(lines); err != nil {
				return err
			}
			lines = nil
			if err := r.writeJSON(it.source); err != nil {
				return err
			}
		}
		if err := r.writeLines(lines); err != nil {
			return err
		}
	}
	return nil
}

func (r *multiLogRun) writeLines(lines []multiLogWireLine) error {
	if len(lines) == 0 {
		return nil
	}
	return r.writeJSON(multiLogWireLines{Type: "lines", Lines: lines})
}

func (r *multiLogRun) writeJSON(v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_ = r.ws.SetWriteDeadline(time.Now().Add(multiLogWriteWait))
	return r.ws.WriteMessage(websocket.TextMessage, data)
}

// multiLogErrorReason explains why a target's stream could not start. An
// unsupported runtime gets the 501 wording with the capability's reason.
func (a *Agent) multiLogErrorReason(ctx context.Context, err error) string {
	if errors.Is(err, conmanruntime.ErrNotSupported) {
		body := a.notSupportedBody(ctx, protocol.CapContainerLogs, err)
		reason := "501 " + body.Error
		if body.Reason != "" {
			reason += ": " + body.Reason
		}
		return reason
	}
	return err.Error()
}

// validateMultiLogTarget checks one id and namespace. The id uses the same
// positional check as the other container commands.
func validateMultiLogTarget(id, ns string) (multiLogTarget, error) {
	if len(id) > multiLogMaxIDLength {
		return multiLogTarget{}, fmt.Errorf("invalid container id: longer than %d characters", multiLogMaxIDLength)
	}
	if err := conmanruntime.ValidateCLIPositional("container id", id); err != nil {
		return multiLogTarget{}, err
	}
	if ns != "" {
		if len(ns) > 64 {
			return multiLogTarget{}, errors.New("invalid namespace: longer than 64 characters")
		}
		if err := conmanruntime.ValidateCLIPositional("namespace", ns); err != nil {
			return multiLogTarget{}, err
		}
	}
	return multiLogTarget{ID: id, NS: ns}, nil
}

// parseMultiLogTargets parses "id[@ns],id[@ns],...". Empty input is valid: the
// client can start with no containers and send add frames.
func parseMultiLogTargets(raw string) ([]multiLogTarget, error) {
	if raw == "" {
		return nil, nil
	}
	parts := strings.Split(raw, ",")
	if len(parts) > multiLogMaxTargets {
		return nil, fmt.Errorf("too many targets: %d, max %d", len(parts), multiLogMaxTargets)
	}
	seen := make(map[string]bool, len(parts))
	out := make([]multiLogTarget, 0, len(parts))
	for _, p := range parts {
		id, ns, _ := strings.Cut(p, "@")
		t, err := validateMultiLogTarget(id, ns)
		if err != nil {
			return nil, err
		}
		if seen[t.ID] {
			return nil, fmt.Errorf("duplicate target %q", t.ID)
		}
		seen[t.ID] = true
		out = append(out, t)
	}
	return out, nil
}

func parseMultiLogTail(raw string) (string, error) {
	if raw == "" {
		return strconv.Itoa(multiLogDefaultTail), nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 || n > multiLogMaxTail {
		return "", fmt.Errorf("tail must be an integer from 0 to %d", multiLogMaxTail)
	}
	return strconv.Itoa(n), nil
}

// parseMultiLogSince accepts RFC3339 or unix seconds and returns RFC3339Nano.
func parseMultiLogSince(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	if n, err := strconv.ParseInt(raw, 10, 64); err == nil {
		return time.Unix(n, 0).UTC().Format(time.RFC3339Nano), nil
	}
	t, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return "", errors.New("since must be RFC3339 or unix seconds")
	}
	return t.Format(time.RFC3339Nano), nil
}

func parseMultiLogFollow(raw string) (bool, error) {
	switch raw {
	case "", "1":
		return true, nil
	case "0":
		return false, nil
	}
	return false, errors.New("follow must be 0 or 1")
}

func parseMultiLogStreams(raw string) (map[string]bool, error) {
	out := map[string]bool{}
	if raw == "" {
		return map[string]bool{"stdout": true, "stderr": true}, nil
	}
	for _, s := range strings.Split(raw, ",") {
		switch s {
		case "stdout", "stderr":
			out[s] = true
		default:
			return nil, fmt.Errorf("streams must be stdout or stderr, got %q", s)
		}
	}
	return out, nil
}
