package logfanout

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// fakeAgent implements the agent side of /api/logs/multi as documented in
// docs/plans/2026-12-11-phase4-logs-contract.md: targets in the query, add and
// remove control ops, lines/dropped/source frames out. Malformed control frames
// close the socket with 1003, as the real agent does.
type fakeAgent struct {
	t   *testing.T
	srv *httptest.Server

	mu       sync.Mutex
	conns    map[*fakeConn]struct{}
	queries  []url.Values
	opsSeen  []string // "add:<id>" / "remove:<id>", in order, across connections
	upgrader websocket.Upgrader
}

type fakeConn struct {
	ws      *websocket.Conn
	wmu     sync.Mutex
	targets map[string]bool
}

func newFakeAgent(t *testing.T) *fakeAgent {
	f := &fakeAgent{t: t, conns: make(map[*fakeConn]struct{})}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeAgent) URL() string { return f.srv.URL }

func (f *fakeAgent) serve(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/api/logs/multi" {
		http.NotFound(w, r)
		return
	}
	q := r.URL.Query()
	f.mu.Lock()
	f.queries = append(f.queries, q)
	f.mu.Unlock()
	ws, err := f.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	c := &fakeConn{ws: ws, targets: make(map[string]bool)}
	for _, t := range strings.Split(q.Get("targets"), ",") {
		if t == "" {
			continue
		}
		id := strings.SplitN(t, "@", 2)[0]
		c.targets[id] = true
	}
	f.mu.Lock()
	f.conns[c] = struct{}{}
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		delete(f.conns, c)
		f.mu.Unlock()
		ws.Close()
	}()
	for {
		_, msg, err := ws.ReadMessage()
		if err != nil {
			return
		}
		var op struct {
			Op      string `json:"op"`
			Targets []struct {
				ID string `json:"id"`
			} `json:"targets"`
			IDs []string `json:"ids"`
		}
		if json.Unmarshal(msg, &op) != nil {
			ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(1003, "bad frame"), deadlineSoon())
			return
		}
		f.mu.Lock()
		switch op.Op {
		case "add":
			for _, tg := range op.Targets {
				c.targets[tg.ID] = true
				f.opsSeen = append(f.opsSeen, "add:"+tg.ID)
			}
		case "remove":
			for _, id := range op.IDs {
				delete(c.targets, id)
				f.opsSeen = append(f.opsSeen, "remove:"+id)
			}
		default:
			f.mu.Unlock()
			ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(1003, "unknown op"), deadlineSoon())
			return
		}
		f.mu.Unlock()
	}
}

// Lines sends one lines frame for container id on every connection following it.
// Each line is {"c","t","s","m"} in the agent's wire shape.
func (f *fakeAgent) Lines(id string, lines ...map[string]string) {
	f.writeFrame(id, map[string]any{"type": "lines", "lines": lines})
}

// Source sends a source frame for container id.
func (f *fakeAgent) Source(id, state, reason string) {
	f.writeFrame(id, map[string]any{"type": "source", "c": id, "state": state, "reason": reason})
}

// Dropped sends a dropped frame for container id.
func (f *fakeAgent) Dropped(id string, n int) {
	f.writeFrame(id, map[string]any{"type": "dropped", "c": id, "n": n})
}

func (f *fakeAgent) writeFrame(id string, frame any) {
	b, _ := json.Marshal(frame)
	f.mu.Lock()
	var targets []*fakeConn
	for c := range f.conns {
		if c.targets[id] {
			targets = append(targets, c)
		}
	}
	f.mu.Unlock()
	for _, c := range targets {
		c.wmu.Lock()
		c.ws.WriteMessage(websocket.TextMessage, b)
		c.wmu.Unlock()
	}
}

// Ops returns the control ops seen so far, sorted for stable comparison.
func (f *fakeAgent) Ops() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := append([]string(nil), f.opsSeen...)
	sort.Strings(out)
	return out
}

// Queries returns the query of every connection opened so far.
func (f *fakeAgent) Queries() []url.Values {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]url.Values(nil), f.queries...)
}

func (f *fakeAgent) Connections() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.conns)
}

func deadlineSoon() time.Time { return time.Now().Add(time.Second) }
