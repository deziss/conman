package logfanout

import (
	"context"
	"encoding/json"
	"sort"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

const (
	agentPath          = "/api/logs/multi"
	agentBackoffStart  = time.Second
	agentBackoffMax    = 30 * time.Second
	agentPingEvery     = 30 * time.Second
	agentOutBuffer     = 64
	agentFrameMaxBytes = 4 << 20
)

// connKey identifies one WebSocket to an agent. An agent gets a new chunk
// (idx) once a stream already carries MaxTargetsPerConn containers.
type connKey struct {
	host string
	idx  int
}

// agentConn is one agent WebSocket. targets is the membership the hub wants on
// it; out carries add/remove ops to the live connection. When out is full the
// connection is closed and reopened with a fresh target list, so the hub never
// blocks on a slow agent.
type agentConn struct {
	key    connKey
	info   AgentInfo
	cancel context.CancelFunc

	mu      sync.Mutex
	targets map[string]Member
	out     chan []byte
	kick    func()
}

func newAgentConn(key connKey, info AgentInfo, cancel context.CancelFunc, first Member) *agentConn {
	return &agentConn{
		key:     key,
		info:    info,
		cancel:  cancel,
		targets: map[string]Member{first.ID: first},
	}
}

func (c *agentConn) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.targets)
}

func (c *agentConn) add(m Member) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.targets[m.ID]; ok {
		return
	}
	c.targets[m.ID] = m
	if c.out != nil {
		c.push(addOp([]Member{m}))
	}
}

// remove returns how many targets remain.
func (c *agentConn) remove(id string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.targets[id]; ok {
		delete(c.targets, id)
		if c.out != nil {
			c.push(removeOp([]string{id}))
		}
	}
	return len(c.targets)
}

// push must hold c.mu.
func (c *agentConn) push(op []byte) {
	select {
	case c.out <- op:
	default:
		if c.kick != nil {
			c.kick()
		}
	}
}

// snapshot returns the targets sorted by id.
func (c *agentConn) snapshot() []Member {
	c.mu.Lock()
	defer c.mu.Unlock()
	return sortedTargets(c.targets)
}

func sortedTargets(m map[string]Member) []Member {
	out := make([]Member, 0, len(m))
	for _, t := range m {
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func addOp(members []Member) []byte {
	type target struct {
		ID string `json:"id"`
		NS string `json:"ns,omitempty"`
	}
	ts := make([]target, 0, len(members))
	for _, m := range members {
		ts = append(ts, target{ID: m.ID, NS: m.Namespace})
	}
	b, _ := json.Marshal(map[string]any{"op": "add", "targets": ts})
	return b
}

func removeOp(ids []string) []byte {
	b, _ := json.Marshal(map[string]any{"op": "remove", "ids": ids})
	return b
}

// agentFrame is the subset of the agent contract the hub reads.
type agentFrame struct {
	Type   string      `json:"type"`
	Lines  []agentLine `json:"lines"`
	C      string      `json:"c"`
	N      int         `json:"n"`
	State  string      `json:"state"`
	Reason string      `json:"reason"`
}

type agentLine struct {
	C string `json:"c"`
	T string `json:"t"`
	S string `json:"s"`
	M string `json:"m"`
}

// runAgent keeps one agent WebSocket alive until ctx ends, reconnecting with
// backoff and reporting each state change as a status event.
func (h *hub) runAgent(ctx context.Context, ac *agentConn) {
	backoff := agentBackoffStart
	for {
		if ctx.Err() != nil {
			return
		}
		targets := ac.snapshot()
		if len(targets) == 0 {
			return
		}
		conn, err := h.m.cfg.Dial(ctx, ac.info.ScrapeURL, agentPath, agentQuery(targets, h.spec))
		if err != nil {
			h.post(event{kind: evStatus, host: ac.info.ID, state: "unreachable", message: "could not open the log stream to the agent"})
			if !sleepCtx(ctx, backoff) {
				return
			}
			backoff = nextBackoff(backoff)
			continue
		}
		backoff = agentBackoffStart

		connCtx, connCancel := context.WithCancel(ctx)
		out := make(chan []byte, agentOutBuffer)
		// Membership may have moved while dialing; attach queues the diff as ops.
		ac.attach(targets, out, func() { _ = conn.Close() })
		h.post(event{kind: evStatus, host: ac.info.ID, state: "connected"})

		errCh := make(chan error, 2)
		go h.readAgent(connCtx, ac.info.ID, conn, errCh)
		go writeAgent(connCtx, conn, out, errCh)

		var endErr error
		select {
		case endErr = <-errCh:
		case <-ctx.Done():
		}
		connCancel()
		_ = conn.Close()
		ac.detach()

		if ctx.Err() != nil {
			return
		}
		reason := "log stream to the agent closed"
		if endErr != nil {
			reason = "log stream to the agent failed"
		}
		h.post(event{kind: evStatus, host: ac.info.ID, state: "error", message: reason})
		if !sleepCtx(ctx, backoff) {
			return
		}
		backoff = nextBackoff(backoff)
	}
}

// attach makes out the live channel. The membership the URL was built from
// may have moved while dialing, so the difference is queued first.
func (c *agentConn) attach(dialed []Member, out chan []byte, kick func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	was := make(map[string]bool, len(dialed))
	for _, m := range dialed {
		was[m.ID] = true
	}
	var adds []Member
	for id, m := range c.targets {
		if !was[id] {
			adds = append(adds, m)
		}
	}
	var removes []string
	for _, m := range dialed {
		if _, ok := c.targets[m.ID]; !ok {
			removes = append(removes, m.ID)
		}
	}
	c.out = out
	c.kick = kick
	if len(adds) > 0 {
		sort.Slice(adds, func(i, j int) bool { return adds[i].ID < adds[j].ID })
		c.push(addOp(adds))
	}
	if len(removes) > 0 {
		c.push(removeOp(removes))
	}
}

func (c *agentConn) detach() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.out = nil
	c.kick = nil
}

func (h *hub) readAgent(ctx context.Context, host string, conn *websocket.Conn, errCh chan<- error) {
	started := h.m.cfg.Now()
	conn.SetReadLimit(agentFrameMaxBytes)
	for {
		_, msg, err := conn.ReadMessage()
		if err != nil {
			errCh <- err
			return
		}
		var f agentFrame
		if json.Unmarshal(msg, &f) != nil {
			continue
		}
		switch f.Type {
		case "lines":
			recv := h.m.cfg.Now()
			lines := make([]Line, 0, len(f.Lines))
			for _, al := range f.Lines {
				ts, err := time.Parse(time.RFC3339Nano, al.T)
				if err != nil {
					ts = recv
				}
				lines = append(lines, Line{C: al.C, T: ts.UTC().Format(time.RFC3339Nano), S: al.S, M: al.M, ts: ts})
			}
			if len(lines) == 0 {
				continue
			}
			h.post2(ctx, event{kind: evLines, host: host, lines: lines, backfill: recv.Sub(started) < h.m.cfg.BackfillWindow})
		case "dropped":
			h.post2(ctx, event{kind: evDropped, host: host, container: f.C, n: f.N})
		case "source":
			h.post2(ctx, event{kind: evSource, host: host, container: f.C, state: f.State, reason: f.Reason})
		}
	}
}

// post2 is post bound to a connection context.
func (h *hub) post2(ctx context.Context, ev event) {
	select {
	case h.in <- ev:
	case <-ctx.Done():
	}
}

func writeAgent(ctx context.Context, conn *websocket.Conn, out <-chan []byte, errCh chan<- error) {
	ping := time.NewTicker(agentPingEvery)
	defer ping.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case b := <-out:
			if err := conn.WriteMessage(websocket.TextMessage, b); err != nil {
				errCh <- err
				return
			}
		case <-ping.C:
			if err := conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(10*time.Second)); err != nil {
				errCh <- err
				return
			}
		}
	}
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func nextBackoff(d time.Duration) time.Duration {
	d *= 2
	if d > agentBackoffMax {
		return agentBackoffMax
	}
	return d
}
