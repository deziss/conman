// Package logfanout serves the consolidated live log view (log_aggregation).
//
// A Hub follows every container matched by one normalized filter (scope key,
// workload, pod, container, hosts, grep, streams). It opens one agent WebSocket
// per agent (see agentconn.go) or follows local Docker logs (local.go), merges
// the lines by timestamp (merge.go), keeps a bounded replay buffer (ring.go),
// and fans frames out to subscribers without ever blocking on one of them.
//
// Hubs are shared: two browsers asking for the same filter read the same hub.
// A hub outlives its last subscriber for IdleTTL, then closes its agent
// connections. Hubs are per backend instance (ADR 0001).
package logfanout

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

// Errors returned to callers. ErrInvalidSpec wraps every filter problem so the
// API can answer 400 with the message.
var (
	ErrInvalidSpec   = errors.New("invalid log filter")
	ErrTooManyHubs   = errors.New("too many consolidated log views are active on this instance")
	ErrScopeNotFound = errors.New("scope not found")
	ErrManagerClosed = errors.New("log aggregation is shutting down")
)

const (
	DefaultTail       = 100
	MaxTail           = 5000
	MaxGrepLength     = 512
	MaxTargetsPerConn = 200 // agent contract: at most 200 targets per stream
	colourCount       = 12
	skewThreshold     = 2 * time.Second
	skewReportEvery   = 10 * time.Second
	maxCredibleSkew   = time.Hour // larger samples are backfill, not clock skew
	maxIdentifierLen  = 256
	maxHostsPerSpec   = 200
	eventChanSize     = 256
)

// Spec is one consolidated-log request after normalization. Hosts and Streams
// are sorted; the compiled grep is kept in matcher and is not part of the key.
type Spec struct {
	Key       string
	Workload  string
	Pod       string
	Container string
	Hosts     []string
	Tail      int
	Since     time.Time
	Grep      string
	Streams   []string

	matcher *regexp.Regexp
}

// NormalizeSpec validates a request and returns its canonical form.
func NormalizeSpec(s Spec) (Spec, error) {
	if s.Key == "" {
		return Spec{}, fmt.Errorf("%w: key is required", ErrInvalidSpec)
	}
	for name, v := range map[string]string{"key": s.Key, "workload": s.Workload, "pod": s.Pod, "container": s.Container} {
		if len(v) > maxIdentifierLen {
			return Spec{}, fmt.Errorf("%w: %s is too long", ErrInvalidSpec, name)
		}
	}
	if s.Tail == 0 {
		s.Tail = DefaultTail
	}
	if s.Tail < 1 || s.Tail > MaxTail {
		return Spec{}, fmt.Errorf("%w: tail must be between 1 and %d", ErrInvalidSpec, MaxTail)
	}

	hosts := make(map[string]struct{}, len(s.Hosts))
	for _, h := range s.Hosts {
		h = strings.TrimSpace(h)
		if h == "" {
			continue
		}
		if len(h) > maxIdentifierLen {
			return Spec{}, fmt.Errorf("%w: host id is too long", ErrInvalidSpec)
		}
		hosts[h] = struct{}{}
	}
	if len(hosts) > maxHostsPerSpec {
		return Spec{}, fmt.Errorf("%w: at most %d hosts", ErrInvalidSpec, maxHostsPerSpec)
	}
	s.Hosts = sortedKeys(hosts)

	streams := make(map[string]struct{}, 2)
	if len(s.Streams) == 0 {
		streams["stdout"], streams["stderr"] = struct{}{}, struct{}{}
	}
	for _, st := range s.Streams {
		switch st {
		case "stdout", "stderr":
			streams[st] = struct{}{}
		default:
			return Spec{}, fmt.Errorf("%w: streams must be stdout and/or stderr", ErrInvalidSpec)
		}
	}
	s.Streams = sortedKeys(streams)

	if len(s.Grep) > MaxGrepLength {
		return Spec{}, fmt.Errorf("%w: grep is longer than %d characters", ErrInvalidSpec, MaxGrepLength)
	}
	s.matcher = nil
	if s.Grep != "" {
		re, err := regexp.Compile(s.Grep)
		if err != nil {
			return Spec{}, fmt.Errorf("%w: grep is not a valid regular expression", ErrInvalidSpec)
		}
		s.matcher = re
	}
	return s, nil
}

// hubKey is the sharing key: everything that changes which lines a hub
// produces. Tail and since are per subscriber and are applied on replay.
func (s Spec) hubKey() string {
	return strings.Join([]string{
		s.Key, s.Workload, s.Pod, s.Container,
		strings.Join(s.Hosts, ","), s.Grep, strings.Join(s.Streams, ","),
	}, "\x1f")
}

func (s Spec) streamAllowed(stream string) bool {
	for _, st := range s.Streams {
		if st == stream {
			return true
		}
	}
	return false
}

func sortedKeys(m map[string]struct{}) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Member is one container the filter matched.
type Member struct {
	ID        string
	Name      string
	Pod       string
	Workload  string
	Namespace string // containerd namespace; empty for Docker and Podman
	HostID    string
	HostName  string
}

// AgentInfo is what the hub needs to reach one agent.
type AgentInfo struct {
	ID        string
	Name      string
	Mode      string // "local" runs the backend's own Docker client
	ScrapeURL string // empty for push-only agents, which cannot be dialed
}

// Resolution is the membership at one instant.
type Resolution struct {
	Members []Member
	Agents  map[string]AgentInfo // by host id
}

// Resolver returns the containers a spec matches. The API implements it over
// the workloads read model.
type Resolver interface {
	Resolve(ctx context.Context, spec Spec) (Resolution, error)
}

// AgentDialer opens a WebSocket to an agent's path with the agent token
// attached. It must honour ctx: hubs outlive the request that created them.
type AgentDialer func(ctx context.Context, scrapeURL, path string, query url.Values) (*websocket.Conn, error)

// LocalLogOptions are the Docker log options for the local adapter.
type LocalLogOptions struct {
	Tail   string
	Since  string
	Follow bool
}

// LocalOpener returns a Docker-style multiplexed log stream with timestamps.
type LocalOpener func(ctx context.Context, containerID string, opts LocalLogOptions) (io.ReadCloser, error)

// Config tunes a Manager. Zero values take the documented defaults.
type Config struct {
	BufferLines      int           // LOG_FANOUT_BUFFER_LINES, default 5000
	IdleTTL          time.Duration // LOG_FANOUT_IDLE_TTL, default 5m
	MaxHubs          int           // LOG_FANOUT_MAX_HUBS, default 50
	Resolver         Resolver
	Dial             AgentDialer
	Local            LocalOpener // nil: local-mode hosts report unreachable
	Now              func() time.Time
	RefreshEvery     time.Duration // membership refresh, default 5s
	FlushEvery       time.Duration // merger flush, default 100ms
	BackfillWindow   time.Duration // first batches within this window are history, default 3s
	SubscriberBuffer int           // frames queued per subscriber, default 256
	Logf             func(format string, args ...any)
}

// Frame is one pre-encoded browser frame, shared by every subscriber.
type Frame struct {
	Type string
	Data []byte
}

// Line is one log line on the server. T is the timestamp as the agent sent it
// and ts is its parsed form.
type Line struct {
	C    string
	T    string
	S    string
	M    string
	Late bool

	host string
	ts   time.Time
}

// Manager owns the hubs of one backend instance.
type Manager struct {
	cfg    Config
	ctx    context.Context
	cancel context.CancelFunc

	mu     sync.Mutex
	hubs   map[string]*hub
	closed bool
}

// NewManager validates cfg and returns an idle manager.
func NewManager(cfg Config) (*Manager, error) {
	if cfg.Resolver == nil {
		return nil, errors.New("logfanout: Resolver is required")
	}
	if cfg.Dial == nil {
		return nil, errors.New("logfanout: Dial is required")
	}
	if cfg.BufferLines <= 0 {
		cfg.BufferLines = 5000
	}
	if cfg.IdleTTL <= 0 {
		cfg.IdleTTL = 5 * time.Minute
	}
	if cfg.MaxHubs <= 0 {
		cfg.MaxHubs = 50
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.RefreshEvery <= 0 {
		cfg.RefreshEvery = 5 * time.Second
	}
	if cfg.FlushEvery <= 0 {
		cfg.FlushEvery = 100 * time.Millisecond
	}
	if cfg.BackfillWindow <= 0 {
		cfg.BackfillWindow = 3 * time.Second
	}
	if cfg.SubscriberBuffer <= 0 {
		cfg.SubscriberBuffer = 256
	}
	if cfg.Logf == nil {
		cfg.Logf = log.Printf
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Manager{cfg: cfg, ctx: ctx, cancel: cancel, hubs: make(map[string]*hub)}, nil
}

// HubCount reports how many hubs are alive, including idle ones.
func (m *Manager) HubCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.hubs)
}

// Close stops every hub. Subscriptions end.
func (m *Manager) Close() {
	m.mu.Lock()
	m.closed = true
	hubs := make([]*hub, 0, len(m.hubs))
	for _, h := range m.hubs {
		hubs = append(hubs, h)
	}
	m.hubs = make(map[string]*hub)
	m.mu.Unlock()
	m.cancel()
	for _, h := range hubs {
		h.stop()
	}
}

// Subscribe joins (or starts) the hub for spec. The returned subscription
// receives buffered lines first, then live frames. Close it when done.
func (m *Manager) Subscribe(ctx context.Context, spec Spec) (*Subscription, error) {
	spec, err := NormalizeSpec(spec)
	if err != nil {
		return nil, err
	}
	key := spec.hubKey()

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil, ErrManagerClosed
	}
	h := m.hubs[key]
	if h == nil {
		if len(m.hubs) >= m.cfg.MaxHubs {
			m.mu.Unlock()
			return nil, ErrTooManyHubs
		}
		h = m.newHub(key, spec)
		m.hubs[key] = h
	}
	h.refs++
	h.gen++
	if h.idle != nil {
		h.idle.Stop()
		h.idle = nil
	}
	m.mu.Unlock()

	sub := &Subscription{
		C:     nil,
		ch:    make(chan Frame, m.cfg.SubscriberBuffer),
		hub:   h,
		m:     m,
		tail:  spec.Tail,
		since: spec.Since,
	}
	sub.C = sub.ch
	select {
	case h.attach <- sub:
		return sub, nil
	case <-h.done:
		m.release(h)
		return nil, ErrManagerClosed
	case <-ctx.Done():
		m.release(h)
		return nil, ctx.Err()
	}
}

// release drops one subscriber reference and arms the idle timer when none
// are left.
func (m *Manager) release(h *hub) {
	m.mu.Lock()
	defer m.mu.Unlock()
	h.refs--
	if h.refs > 0 {
		return
	}
	gen := h.gen
	h.idle = time.AfterFunc(m.cfg.IdleTTL, func() { m.reap(h, gen) })
}

func (m *Manager) reap(h *hub, gen uint64) {
	m.mu.Lock()
	if h.refs > 0 || h.gen != gen || m.hubs[h.key] != h {
		m.mu.Unlock()
		return
	}
	delete(m.hubs, h.key)
	h.idle = nil
	m.mu.Unlock()
	h.stop()
}

// Subscription is one browser's view of a hub.
type Subscription struct {
	C <-chan Frame

	ch      chan Frame
	hub     *hub
	m       *Manager
	tail    int
	since   time.Time
	dropped atomic.Bool
	once    sync.Once
}

// Dropped reports whether the hub disconnected this subscriber for falling
// behind. Read it after C is closed.
func (s *Subscription) Dropped() bool { return s.dropped.Load() }

// Close leaves the hub. Safe to call more than once.
func (s *Subscription) Close() {
	s.once.Do(func() {
		select {
		case s.hub.detach <- s:
		case <-s.hub.done:
		}
		s.m.release(s.hub)
	})
}

type hub struct {
	m      *Manager
	key    string
	spec   Spec
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}

	in     chan event
	attach chan *Subscription
	detach chan *Subscription

	// Guarded by Manager.mu.
	refs int
	gen  uint64
	idle *time.Timer

	// Owned by run().
	subs         map[*Subscription]struct{}
	ring         *ring
	merger       *merger
	members      map[string]*member
	colours      map[string]int
	nextColour   int
	conns        map[connKey]*agentConn
	localCancel  map[string]context.CancelFunc
	agentInfo    map[string]AgentInfo
	hostState    map[string]hostStatus
	offsets      map[string]time.Duration
	skewReported map[string]time.Time
	dupNoted     map[string]bool
	resolving    bool
}

type member struct {
	Member
	key      string
	conn     connKey
	cols     int
	attached bool // on an agent connection; false for local or duplicate-id members
}

type hostStatus struct {
	State   string
	Message string
}

func memberKey(host, id string) string { return host + "\x00" + id }

func (m *Manager) newHub(key string, spec Spec) *hub {
	ctx, cancel := context.WithCancel(m.ctx)
	h := &hub{
		m: m, key: key, spec: spec, ctx: ctx, cancel: cancel,
		done:         make(chan struct{}),
		in:           make(chan event, eventChanSize),
		attach:       make(chan *Subscription),
		detach:       make(chan *Subscription),
		subs:         make(map[*Subscription]struct{}),
		ring:         newRing(m.cfg.BufferLines),
		merger:       newMerger(MergeWindow),
		members:      make(map[string]*member),
		colours:      make(map[string]int),
		conns:        make(map[connKey]*agentConn),
		localCancel:  make(map[string]context.CancelFunc),
		agentInfo:    make(map[string]AgentInfo),
		hostState:    make(map[string]hostStatus),
		offsets:      make(map[string]time.Duration),
		skewReported: make(map[string]time.Time),
		dupNoted:     make(map[string]bool),
	}
	go h.run()
	return h
}

func (h *hub) stop() { h.cancel() }

func (h *hub) run() {
	defer close(h.done)
	defer h.shutdown()

	flush := time.NewTicker(h.m.cfg.FlushEvery)
	defer flush.Stop()
	refresh := time.NewTicker(h.m.cfg.RefreshEvery)
	defer refresh.Stop()

	h.triggerRefresh()
	for {
		select {
		case <-h.ctx.Done():
			return
		case sub := <-h.attach:
			h.onAttach(sub)
		case sub := <-h.detach:
			if _, ok := h.subs[sub]; ok {
				delete(h.subs, sub)
				close(sub.ch)
			}
		case ev := <-h.in:
			h.onEvent(ev)
		case <-flush.C:
			h.flushLines()
		case <-refresh.C:
			h.triggerRefresh()
		}
	}
}

// shutdown runs when the hub is stopped: every subscriber's channel closes so
// its WebSocket ends.
func (h *hub) shutdown() {
	for _, c := range h.conns {
		c.cancel()
	}
	for _, cancel := range h.localCancel {
		cancel()
	}
	for sub := range h.subs {
		delete(h.subs, sub)
		close(sub.ch)
	}
}

func (h *hub) onAttach(sub *Subscription) {
	h.subs[sub] = struct{}{}
	h.send(sub, h.sourcesFrame())
	if lines := replayLines(h.ring.snapshot(), sub.tail, sub.since); len(lines) > 0 {
		h.send(sub, encodeLines(lines))
	}
	for host, st := range h.hostState {
		h.send(sub, statusFrame(host, st.State, st.Message))
	}
}

// send delivers to one subscriber without blocking; a full queue drops it.
func (h *hub) send(sub *Subscription, f Frame) {
	select {
	case sub.ch <- f:
	default:
		h.drop(sub)
	}
}

func (h *hub) broadcast(f Frame) {
	for sub := range h.subs {
		h.send(sub, f)
	}
}

func (h *hub) drop(sub *Subscription) {
	if _, ok := h.subs[sub]; !ok {
		return
	}
	sub.dropped.Store(true)
	delete(h.subs, sub)
	close(sub.ch)
}

func (h *hub) triggerRefresh() {
	if h.resolving {
		return
	}
	h.resolving = true
	go func() {
		res, err := h.m.cfg.Resolver.Resolve(h.ctx, h.spec)
		h.post(event{kind: evResolved, res: res, err: err})
	}()
}

// post hands an event to the loop, giving up only when the hub stops.
func (h *hub) post(ev event) {
	select {
	case h.in <- ev:
	case <-h.ctx.Done():
	}
}

type eventKind int

const (
	evLines eventKind = iota
	evDropped
	evSource
	evStatus
	evResolved
)

type event struct {
	kind eventKind
	host string

	// evLines: lines from one agent batch or one local follower. backfill marks
	// the first batch of an agent connection, which is not used for skew.
	lines    []Line
	backfill bool
	local    bool

	// evDropped / evSource
	container string
	n         int
	state     string
	reason    string

	// evStatus
	message string

	// evResolved
	res Resolution
	err error
}

func (h *hub) onEvent(ev event) {
	switch ev.kind {
	case evLines:
		h.onLines(ev)
	case evDropped:
		h.broadcast(jsonFrame("dropped", map[string]any{"c": ev.container, "n": ev.n}))
	case evSource:
		// "open" is routine. "closed" with reason "removed" answers our own
		// remove op. "error" carries the agent's per-container reason, for
		// example "501 ..." when the runtime has no log source.
		if ev.state == "open" || (ev.state == "closed" && ev.reason == "removed") {
			return
		}
		h.broadcast(statusFrame(ev.host, ev.state, fmt.Sprintf("container %s: %s", ev.container, ev.reason)))
	case evStatus:
		h.setStatus(ev.host, ev.state, ev.message)
	case evResolved:
		h.resolving = false
		if ev.err != nil {
			h.m.cfg.Logf("logfanout: membership refresh failed for scope %q: %v", h.spec.Key, ev.err)
			return
		}
		h.applyMembership(ev.res)
	}
}

func (h *hub) onLines(ev event) {
	now := h.m.cfg.Now()
	if !ev.local && !ev.backfill && len(ev.lines) > 0 {
		newest := ev.lines[0].ts
		for _, l := range ev.lines[1:] {
			if l.ts.After(newest) {
				newest = l.ts
			}
		}
		sample := now.Sub(newest)
		if sample > -maxCredibleSkew && sample < maxCredibleSkew {
			h.offsets[ev.host] = sample
		}
		if (sample > skewThreshold || sample < -skewThreshold) && now.Sub(h.skewReported[ev.host]) >= skewReportEvery {
			h.skewReported[ev.host] = now
			h.broadcast(jsonFrame("skew", map[string]any{"agent": ev.host, "ms": sample.Milliseconds()}))
		}
	}
	offset := h.offsets[ev.host]
	if ev.local {
		offset = 0
	}
	for _, l := range ev.lines {
		if _, ok := h.members[memberKey(ev.host, l.C)]; !ok {
			continue
		}
		if !h.spec.streamAllowed(l.S) {
			continue
		}
		if h.spec.matcher != nil && !h.spec.matcher.MatchString(l.M) {
			continue
		}
		l.host = ev.host
		h.merger.Add(l, l.ts.Add(offset))
	}
}

func (h *hub) flushLines() {
	lines := h.merger.Flush(h.m.cfg.Now())
	if len(lines) == 0 {
		return
	}
	for _, l := range lines {
		h.ring.push(l)
	}
	h.broadcast(encodeLines(lines))
}

func (h *hub) setStatus(host, state, message string) {
	cur, seen := h.hostState[host]
	if seen && cur.State == state && cur.Message == message {
		return
	}
	h.hostState[host] = hostStatus{State: state, Message: message}
	h.broadcast(statusFrame(host, state, message))
}

// applyMembership reconciles the hub with a fresh resolution: removed members
// are unfollowed, new members get a source (an agent connection or a local
// follower), and the sources frame is resent when the set changed.
func (h *hub) applyMembership(res Resolution) {
	for host, info := range res.Agents {
		h.agentInfo[host] = info
	}
	want := make(map[string]Member, len(res.Members))
	for _, m := range res.Members {
		if m.ID == "" || strings.ContainsAny(m.ID, ",@") || strings.ContainsAny(m.Namespace, ",@") {
			continue
		}
		k := memberKey(m.HostID, m.ID)
		if _, dup := want[k]; dup {
			// The agent keys streams by container id alone, so the same id in
			// a second namespace on one host cannot be followed. Say so once.
			if !h.dupNoted[k] {
				h.dupNoted[k] = true
				h.broadcast(statusFrame(m.HostID, "error", fmt.Sprintf("container %s: same id is already followed on this host (another namespace); not streamed", m.ID)))
			}
			continue
		}
		want[k] = m
	}

	changed := false
	for k, cur := range h.members {
		if _, ok := want[k]; ok {
			continue
		}
		h.removeMember(k, cur)
		changed = true
	}
	for _, k := range sortedMemberKeys(want) {
		if _, ok := h.members[k]; ok {
			continue
		}
		h.addMember(k, want[k])
		changed = true
	}
	if changed {
		h.broadcast(h.sourcesFrame())
	}
}

func sortedMemberKeys(m map[string]Member) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func (h *hub) addMember(k string, m Member) {
	if _, ok := h.colours[k]; !ok {
		h.colours[k] = h.nextColour % colourCount
		h.nextColour++
	}
	mm := &member{Member: m, key: k, cols: h.colours[k]}
	h.members[k] = mm

	info, known := h.agentInfo[m.HostID]
	if !known {
		info = AgentInfo{ID: m.HostID, Name: m.HostName}
	}
	switch {
	case info.Mode == "local":
		if h.m.cfg.Local == nil {
			h.setStatus(m.HostID, "unreachable", "local Docker logs are not available on this instance")
			return
		}
		ctx, cancel := context.WithCancel(h.ctx)
		h.localCancel[k] = cancel
		h.setStatus(m.HostID, "connected", "")
		go h.followLocal(ctx, m)
	case info.ScrapeURL == "":
		h.setStatus(m.HostID, "unreachable", "agent has no scrape URL (push-only); live logs need a scrape or hybrid agent")
	default:
		h.addAgentMember(mm, info)
	}
}

func (h *hub) removeMember(k string, mm *member) {
	delete(h.members, k)
	if cancel, ok := h.localCancel[k]; ok {
		cancel()
		delete(h.localCancel, k)
	}
	if !mm.attached {
		return
	}
	if ac, ok := h.conns[mm.conn]; ok {
		if ac.remove(mm.ID) == 0 {
			ac.cancel()
			delete(h.conns, mm.conn)
		}
	}
}

// addAgentMember places a member on an agent connection with room, opening a
// new connection (chunk) when every existing one is full.
func (h *hub) addAgentMember(mm *member, info AgentInfo) {
	for ck, ac := range h.conns {
		if ck.host != mm.HostID || ac.count() >= MaxTargetsPerConn {
			continue
		}
		mm.conn = ck
		mm.attached = true
		ac.add(mm.Member)
		return
	}
	idx := 0
	for ck := range h.conns {
		if ck.host == mm.HostID && ck.idx >= idx {
			idx = ck.idx + 1
		}
	}
	ck := connKey{host: mm.HostID, idx: idx}
	ctx, cancel := context.WithCancel(h.ctx)
	ac := newAgentConn(ck, info, cancel, mm.Member)
	h.conns[ck] = ac
	mm.conn = ck
	mm.attached = true
	go h.runAgent(ctx, ac)
}

func (h *hub) sourcesFrame() Frame {
	type source struct {
		ID       string `json:"id"`
		Name     string `json:"name"`
		Pod      string `json:"pod"`
		Workload string `json:"workload"`
		HostID   string `json:"host_id"`
		HostName string `json:"host_name"`
		Color    int    `json:"color"`
	}
	list := make([]source, 0, len(h.members))
	for _, mm := range h.members {
		list = append(list, source{
			ID: mm.ID, Name: mm.Name, Pod: mm.Pod, Workload: mm.Workload,
			HostID: mm.HostID, HostName: mm.HostName, Color: mm.cols,
		})
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].HostID != list[j].HostID {
			return list[i].HostID < list[j].HostID
		}
		if list[i].Name != list[j].Name {
			return list[i].Name < list[j].Name
		}
		return list[i].ID < list[j].ID
	})
	return jsonFrame("sources", map[string]any{"containers": list})
}

func statusFrame(host, state, message string) Frame {
	return jsonFrame("status", map[string]any{"agent": host, "state": state, "message": message})
}

func jsonFrame(typ string, body map[string]any) Frame {
	body["type"] = typ
	b, err := json.Marshal(body)
	if err != nil {
		b = []byte(`{"type":"error","message":"internal encoding error"}`)
		typ = "error"
	}
	return Frame{Type: typ, Data: b}
}

type wireLine struct {
	C    string `json:"c"`
	T    string `json:"t"`
	S    string `json:"s"`
	M    string `json:"m"`
	Late bool   `json:"late,omitempty"`
}

func encodeLines(lines []Line) Frame {
	wire := make([]wireLine, len(lines))
	for i, l := range lines {
		wire[i] = wireLine{C: l.C, T: l.T, S: l.S, M: l.M, Late: l.Late}
	}
	return jsonFrame("lines", map[string]any{"lines": wire})
}

// agentQuery builds the agent's /api/logs/multi query for a set of targets.
func agentQuery(targets []Member, spec Spec) url.Values {
	parts := make([]string, 0, len(targets))
	for _, t := range targets {
		if t.Namespace != "" {
			parts = append(parts, t.ID+"@"+t.Namespace)
		} else {
			parts = append(parts, t.ID)
		}
	}
	q := url.Values{}
	q.Set("targets", strings.Join(parts, ","))
	q.Set("tail", strconv.Itoa(spec.Tail))
	if !spec.Since.IsZero() {
		q.Set("since", spec.Since.UTC().Format(time.RFC3339Nano))
	}
	q.Set("follow", "1")
	q.Set("streams", strings.Join(spec.Streams, ","))
	return q
}
