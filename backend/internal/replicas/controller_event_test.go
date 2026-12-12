package replicas

import (
	"context"
	"errors"
	"runtime"
	"sync"
	"testing"
	"time"

	"conman-backend/internal/lease"
	"conman-backend/internal/models"
	"conman-backend/internal/workloads"
	"conman-backend/pkg/protocol"

	"gorm.io/gorm"
)

// lagHost is one host whose fleet snapshot is separate from what its runtime is
// really running, as in production: the controller plans from the last report,
// and a report is only taken (publish) when the test says so, or when the agent
// is refreshed. That makes a stale snapshot something a test can build.
//
//   - Refresh publishes the runtime's current state with LastReport at the
//     current fake time, like POST /api/refresh does.
//   - lag makes the published report reach the fleet only after that many reads,
//     the asynchronous snapshot write on PostgreSQL. A huge lag never lands.
//   - Every container change advances the fake clock one second, so a report
//     taken before a change is older than it, as it is in reality.
type lagHost struct {
	*fakeRuntime
	clock *testClock

	mu      sync.Mutex
	snap    []protocol.Container
	last    time.Time
	pending bool
	lag     int
}

const hostID = "h1"

func newLagHost(clock *testClock) *lagHost {
	h := &lagHost{fakeRuntime: newFakeRuntime(hostID), clock: clock}
	h.fakeRuntime.onRefresh = h.onRefresh
	h.publish()
	return h
}

// publish is a report arriving: the fleet shows the runtime as it is now.
func (h *lagHost) publish() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.publishLocked()
}

func (h *lagHost) publishLocked() {
	h.snap = h.fakeRuntime.list()
	h.last = h.clock.now()
	h.pending = false
}

// onRefresh is the agent being asked for a report. With lag, the report is
// taken now but only becomes visible after h.lag fleet reads.
func (h *lagHost) onRefresh() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.lag > 0 {
		h.pending = true
		return
	}
	h.publishLocked()
}

func (h *lagHost) Fleet(context.Context) (workloads.Fleet, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.pending {
		if h.lag > 0 {
			h.lag--
		}
		if h.lag == 0 {
			h.publishLocked()
		}
	}
	caps := map[string]protocol.Capability{
		protocol.CapContainerCreate: {Supported: true, Via: "native"},
		protocol.CapImagePull:       {Supported: true, Via: "native"},
	}
	return workloads.Fleet{AsOf: h.last, Hosts: []workloads.Host{{
		ID: hostID, Name: hostID, RuntimeType: "docker", LastReport: h.last,
		HostInfo: &protocol.HostInfo{Capabilities: caps}, Containers: append([]protocol.Container(nil), h.snap...),
	}}}, nil
}

func (h *lagHost) tickClock() { h.clock.set(h.clock.now().Add(time.Second)) }

func (h *lagHost) CreateContainer(ctx context.Context, agentID string, spec ContainerSpec) (string, error) {
	id, err := h.fakeRuntime.CreateContainer(ctx, agentID, spec)
	h.tickClock()
	return id, err
}

func (h *lagHost) StartContainer(ctx context.Context, agentID, id string) error {
	err := h.fakeRuntime.StartContainer(ctx, agentID, id)
	h.tickClock()
	return err
}

func (h *lagHost) RemoveContainer(ctx context.Context, agentID, id string) error {
	err := h.fakeRuntime.RemoveContainer(ctx, agentID, id)
	h.tickClock()
	return err
}

// crash makes every container of the host exit, without a report.
func (h *lagHost) crash() {
	for _, ct := range h.fakeRuntime.list() {
		ct.State = "exited"
		h.fakeRuntime.seed(ct)
	}
}

func (h *lagHost) states() []string {
	var out []string
	for _, ct := range h.fakeRuntime.list() {
		out = append(out, ct.State)
	}
	return out
}

// eventController is a controller over one lagHost with one group of one
// replica, already converged and reported. Waits are short so a held host
// fails fast.
type eventEnv struct {
	c     *Controller
	host  *lagHost
	clock *testClock
	sink  *recordSink
	db    *gorm.DB
}

func eventController(t *testing.T) eventEnv {
	t.Helper()
	db := replicaDB(t)
	clock := &testClock{t: t0}
	host := newLagHost(clock)
	host.fakeRuntime.images["nginx"] = true
	sink := &recordSink{}
	c := newTestController(db, clock, host, host, sink, "ctl-a")
	c.FreshWait = 40 * time.Millisecond
	c.FreshPoll = time.Millisecond
	seedGroup(t, db, 1, hostID)
	if err := c.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := host.states(); len(got) != 1 || got[0] != "running" {
		t.Fatalf("setup: %v", got)
	}
	host.publish() // the next report shows the new replica
	return eventEnv{c: c, host: host, clock: clock, sink: sink, db: db}
}

var shopWeb = passScope{groups: map[groupKey]bool{{Namespace: "shop", Name: "web"}: true}, hosts: []string{hostID}}

// The core case. The replica died, but the last report still shows it running,
// so a pass that trusted the snapshot would do nothing and the crash would wait
// for the tick. The event pass asks the host for a fresh report first.
func TestEventPassSeesCrashThatTheStoredSnapshotHides(t *testing.T) {
	env := eventController(t)
	c, host, clock := env.c, env.host, env.clock
	clock.set(t0.Add(time.Minute)) // past the crash backoff
	host.crash()
	ctx := context.Background()

	// The snapshot is stale: a plain pass on it does nothing.
	before := host.callCount()
	if err := c.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if host.callCount() != before {
		t.Fatalf("setup: a tick acted on the stale snapshot: %v", host.calls[before:])
	}

	if err := c.reconcile(ctx, &shopWeb); err != nil {
		t.Fatal(err)
	}
	if host.refreshes != 1 {
		t.Fatalf("refreshes = %d, want the event pass to refresh the host once", host.refreshes)
	}
	if got := host.states(); len(got) != 1 || got[0] != "running" {
		t.Fatalf("replica is %v after the event pass, want restarted", got)
	}
}

// Respecting the crash backoff is unchanged: an event for a replica that
// crashed a second after the controller started it restarts nothing until the
// backoff has elapsed, and the tick then picks it up.
func TestEventPassRespectsCrashBackoff(t *testing.T) {
	env := eventController(t)
	c, host, clock := env.c, env.host, env.clock
	ctx := context.Background()
	// The replica was started by the controller at about t0+2s.
	host.crash()
	clock.set(t0.Add(3 * time.Second))
	before := host.callCount()
	if err := c.reconcile(ctx, &shopWeb); err != nil {
		t.Fatal(err)
	}
	if host.callCount() != before {
		t.Fatalf("event pass restarted a replica inside its %s backoff: %v", BackoffBase, host.calls[before:])
	}
	if host.refreshes != 1 {
		t.Fatalf("refreshes = %d, want the pass to have looked at fresh state", host.refreshes)
	}

	// Once the backoff is over, the next pass (event or tick) restarts it.
	clock.set(t0.Add(BackoffBase + 10*time.Second))
	if err := c.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if got := host.states(); got[0] != "running" {
		t.Fatalf("replica is %v after the backoff, want running", got)
	}
}

// A destroyed replica is created again once, from fresh state. A second event
// pass whose report has not reached the fleet yet must not create another.
func TestEventPassDoesNotDuplicateCreateFromStaleSnapshot(t *testing.T) {
	env := eventController(t)
	c, host, clock := env.c, env.host, env.clock
	ctx := context.Background()
	clock.set(t0.Add(time.Minute))
	for _, ct := range host.fakeRuntime.list() {
		_ = host.fakeRuntime.RemoveContainer(ctx, hostID, ct.ID) // docker rm -f
	}
	creates := func() int {
		n := 0
		for _, call := range host.calls {
			if call == "create:"+hostID {
				n++
			}
		}
		return n
	}
	base := creates()

	if err := c.reconcile(ctx, &shopWeb); err != nil {
		t.Fatal(err)
	}
	if creates()-base != 1 || len(host.fakeRuntime.list()) != 1 {
		t.Fatalf("creates = %d, containers = %d, want one create from the fresh view", creates()-base, len(host.fakeRuntime.list()))
	}

	// The replacement's own die/destroy events arrive and trigger another pass,
	// but the host's newest report still predates the create. Its snapshot
	// shows no replica; planning from it would create a second one.
	host.mu.Lock()
	host.snap = nil
	host.last = clock.now().Add(-2 * time.Second)
	host.lag = 1 << 30 // the refreshed report never lands
	host.mu.Unlock()
	if err := c.reconcile(ctx, &shopWeb); err != nil {
		t.Fatal(err)
	}
	if creates()-base != 1 {
		t.Fatalf("duplicate create: %d creates for one missing replica", creates()-base)
	}

	// A tick that fires inside the settle window, on the same stale snapshot,
	// is held back too.
	if err := c.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if creates()-base != 1 {
		t.Fatalf("duplicate create from a tick on a stale snapshot: %d creates", creates()-base)
	}

	// Once a report from after the create exists, the view is trusted again and
	// nothing more is needed.
	host.mu.Lock()
	host.lag = 0
	host.pending = false
	host.mu.Unlock()
	host.publish()
	if err := c.reconcile(ctx, &shopWeb); err != nil {
		t.Fatal(err)
	}
	if creates()-base != 1 || len(host.fakeRuntime.list()) != 1 {
		t.Fatalf("creates = %d containers = %d after the report landed, want 1 and 1", creates()-base, len(host.fakeRuntime.list()))
	}
}

// If the host cannot be refreshed, the pass cannot see it and must not guess:
// nothing is started, created or removed.
func TestEventPassHoldsHostWhoseRefreshFailed(t *testing.T) {
	env := eventController(t)
	c, host, clock := env.c, env.host, env.clock
	clock.set(t0.Add(time.Minute))
	host.crash()
	host.fakeRuntime.refreshErr = errors.New("agent unreachable")
	before := host.callCount()
	if err := c.reconcile(context.Background(), &shopWeb); err != nil {
		t.Fatal(err)
	}
	if host.callCount() != before {
		t.Fatalf("pass acted on a host it could not refresh: %v", host.calls[before:])
	}
	// The tick, which does not claim fresh state, still repairs it.
	if err := c.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// On PostgreSQL the refreshed report is written to the snapshot table by a
// worker, so it can take a few reads to show. The pass waits for it and then
// acts once, on the fresh state.
func TestEventPassWaitsForRefreshedReportToLand(t *testing.T) {
	env := eventController(t)
	c, host, clock := env.c, env.host, env.clock
	c.FreshWait = 2 * time.Second
	clock.set(t0.Add(time.Minute))
	host.crash()
	host.mu.Lock()
	host.lag = 3
	host.mu.Unlock()
	before := host.callCount()
	if err := c.reconcile(context.Background(), &shopWeb); err != nil {
		t.Fatal(err)
	}
	if got := host.states(); got[0] != "running" {
		t.Fatalf("replica is %v, want restarted once the report landed", got)
	}
	starts := 0
	for _, call := range host.calls[before:] {
		if call == "start:"+hostID {
			starts++
		}
	}
	if starts != 1 {
		t.Fatalf("starts = %d, want exactly 1", starts)
	}
}

// A report that never lands leaves the host unverified: held, no action.
func TestEventPassHoldsHostWhoseReportNeverLands(t *testing.T) {
	env := eventController(t)
	c, host, clock := env.c, env.host, env.clock
	clock.set(t0.Add(time.Minute))
	host.crash()
	host.mu.Lock()
	host.lag = 1 << 30
	host.mu.Unlock()
	before := host.callCount()
	if err := c.reconcile(context.Background(), &shopWeb); err != nil {
		t.Fatal(err)
	}
	if host.callCount() != before {
		t.Fatalf("pass acted without a report newer than the refresh: %v", host.calls[before:])
	}
}

// Only the groups the events named are reconciled.
func TestEventPassOnlyTouchesNamedGroups(t *testing.T) {
	env := eventController(t)
	c, host, clock := env.c, env.host, env.clock
	api := models.ReplicaGroup{
		Name: "api", Namespace: "shop", Desired: 1, Generation: 1,
		Template:  models.ReplicaTemplate{Image: "nginx", Labels: map[string]string{}, RestartPolicy: "unless-stopped"},
		Placement: models.ReplicaPlacement{HostIDs: []string{hostID}, Strategy: "spread"},
		Update:    models.ReplicaUpdate{MaxUnavailable: 1},
	}
	if err := env.db.Create(&api).Error; err != nil {
		t.Fatal(err)
	}
	clock.set(t0.Add(time.Minute))
	// api has never been created; only web is named.
	if err := c.reconcile(context.Background(), &shopWeb); err != nil {
		t.Fatal(err)
	}
	if n := len(host.fakeRuntime.list()); n != 1 {
		t.Fatalf("%d containers, want 1: the event pass reconciled a group it was not asked about", n)
	}
	if err := c.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := len(host.fakeRuntime.list()); n != 2 {
		t.Fatalf("%d containers after a tick, want the tick to create api's replica", n)
	}
}

// A standby has no lease, so an event pass on it does nothing and does not even
// ask a host for a report.
func TestEventPassDoesNothingOnStandby(t *testing.T) {
	db := replicaDB(t)
	clock := &testClock{t: t0}
	hostA, hostB := newLagHost(clock), newLagHost(clock)
	a := newTestController(db, clock, hostA, hostA, &recordSink{}, "ctl-a")
	b := newTestController(db, clock, hostB, hostB, &recordSink{}, "ctl-b")
	seedGroup(t, db, 1, hostID)
	ctx := context.Background()
	if err := a.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if err := b.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	b.eventPass(ctx, shopWeb)
	if hostB.refreshes != 0 || hostB.callCount() != 0 {
		t.Fatalf("standby refreshed %d times and made %d calls", hostB.refreshes, hostB.callCount())
	}
}

// Fencing: the lease is taken by another instance while the host is being
// refreshed. The pass has planned nothing yet, and the renewal before it acts
// fails, so no agent is sent anything.
func TestEventPassStopsWhenLeaseIsTakenDuringRefresh(t *testing.T) {
	env := eventController(t)
	c, host, clock := env.c, env.host, env.clock
	db := env.db
	clock.set(t0.Add(time.Minute))
	host.crash()
	stolen := false
	prev := host.fakeRuntime.onRefresh
	host.fakeRuntime.onRefresh = func() {
		prev()
		if stolen {
			return
		}
		stolen = true
		clock.set(clock.now().Add(LeaseTTL + time.Second))
		l := lease.New(db)
		l.Now = clock.now
		if _, ok, err := l.Acquire(LeaseName, "ctl-b", LeaseTTL); err != nil || !ok {
			t.Errorf("takeover failed: ok=%v err=%v", ok, err)
		}
	}
	before := host.callCount()
	if err := c.reconcile(context.Background(), &shopWeb); !errors.Is(err, errLeaseLost) {
		t.Fatalf("reconcile = %v, want errLeaseLost", err)
	}
	if host.callCount() != before {
		t.Fatalf("controller acted after losing the lease: %v", host.calls[before:])
	}
	if c.Status().Leading {
		t.Fatal("controller still reports leading")
	}
}

// The event pass honours the licence check like the tick does.
func TestEventPassDoesNothingWhenNotEntitled(t *testing.T) {
	env := eventController(t)
	c, host, clock := env.c, env.host, env.clock
	clock.set(t0.Add(time.Minute))
	host.crash()
	c.Entitled = func() bool { return false }
	before := host.callCount()
	if err := c.reconcile(context.Background(), &shopWeb); err != nil {
		t.Fatal(err)
	}
	if host.callCount() != before || host.refreshes != 0 {
		t.Fatalf("unentitled controller acted or refreshed (%d refreshes)", host.refreshes)
	}
}

func TestReplicaEventFilter(t *testing.T) {
	ev := func(mod func(*models.RuntimeEvent)) models.RuntimeEvent {
		e := models.RuntimeEvent{AgentID: "h1", ScopeKey: "conman/shop", Workload: "web", Action: "die", Source: "runtime"}
		mod(&e)
		return e
	}
	cases := []struct {
		name string
		ev   models.RuntimeEvent
		want bool
	}{
		{"die", ev(func(*models.RuntimeEvent) {}), true},
		{"destroy", ev(func(e *models.RuntimeEvent) { e.Action = "destroy" }), true},
		{"oom", ev(func(e *models.RuntimeEvent) { e.Action = "oom" }), true},
		{"kill", ev(func(e *models.RuntimeEvent) { e.Action = "kill" }), true},
		{"stop", ev(func(e *models.RuntimeEvent) { e.Action = "stop" }), true},
		{"start is not a reason", ev(func(e *models.RuntimeEvent) { e.Action = "start" }), false},
		{"create is not a reason", ev(func(e *models.RuntimeEvent) { e.Action = "create" }), false},
		{"restart delta from a report", ev(func(e *models.RuntimeEvent) { e.Action = "restart"; e.Source = "report" }), false},
		{"controller's own event", ev(func(e *models.RuntimeEvent) { e.Source = EventSource }), false},
		{"compose scope", ev(func(e *models.RuntimeEvent) { e.ScopeKey = "compose/h1/shop" }), false},
		{"k8s scope", ev(func(e *models.RuntimeEvent) { e.ScopeKey = "k8s/c/ns" }), false},
		{"standalone scope", ev(func(e *models.RuntimeEvent) { e.ScopeKey = "standalone/h1" }), false},
		{"no namespace", ev(func(e *models.RuntimeEvent) { e.ScopeKey = "conman/" }), false},
		{"no workload", ev(func(e *models.RuntimeEvent) { e.Workload = "" }), false},
		{"no host", ev(func(e *models.RuntimeEvent) { e.AgentID = "" }), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isReplicaEvent(tc.ev); got != tc.want {
				t.Fatalf("isReplicaEvent = %v, want %v", got, tc.want)
			}
		})
	}
	g, host, ok := replicaEvent(ev(func(*models.RuntimeEvent) {}))
	if !ok || g != (groupKey{Namespace: "shop", Name: "web"}) || host != "h1" {
		t.Fatalf("replicaEvent = %+v %q %v", g, host, ok)
	}
}

// fakeStream is an EventStream with the stream's filter semantics: events that
// the filter rejects are never delivered.
type fakeStream struct {
	mu         sync.Mutex
	ch         chan models.RuntimeEvent
	filter     func(models.RuntimeEvent) bool
	closed     int
	subscribed chan struct{}
}

func newFakeStream() *fakeStream {
	return &fakeStream{ch: make(chan models.RuntimeEvent, 256), subscribed: make(chan struct{})}
}

func (f *fakeStream) Subscribe(filter func(models.RuntimeEvent) bool) (<-chan models.RuntimeEvent, func()) {
	f.mu.Lock()
	f.filter = filter
	f.mu.Unlock()
	close(f.subscribed)
	return f.ch, func() {
		f.mu.Lock()
		f.closed++
		f.mu.Unlock()
	}
}

func (f *fakeStream) emit(ev models.RuntimeEvent) {
	f.mu.Lock()
	filter := f.filter
	f.mu.Unlock()
	if filter == nil || filter(ev) {
		f.ch <- ev
	}
}

func (f *fakeStream) closeCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.closed
}

func dieEvent() models.RuntimeEvent {
	return models.RuntimeEvent{AgentID: hostID, ScopeKey: "conman/shop", Workload: "web", Action: "die", Source: "runtime"}
}

type runningController struct {
	cancel context.CancelFunc
	done   chan struct{}
}

func startRun(c *Controller) *runningController {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		c.Run(ctx)
	}()
	return &runningController{cancel: cancel, done: done}
}

func (r *runningController) stop(t *testing.T) {
	t.Helper()
	r.cancel()
	select {
	case <-r.done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after its context was cancelled")
	}
}

func waitFor(t *testing.T, what string, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// End to end through Run: with the tick pushed out to an hour, a die event alone
// brings a crashed replica back.
func TestRunRestartsCrashedReplicaOnEventNotTick(t *testing.T) {
	env := eventController(t)
	c, host, clock := env.c, env.host, env.clock
	stream := newFakeStream()
	c.Stream = stream
	c.Interval = time.Hour
	c.Debounce = 20 * time.Millisecond
	run := startRun(c)
	defer run.stop(t)
	<-stream.subscribed

	// Let the initial tick finish, then crash the replica.
	waitFor(t, "initial tick", 2*time.Second, func() bool { return c.Status().LastReconcileAt != nil })
	clock.set(t0.Add(time.Minute))
	host.crash()
	stream.emit(dieEvent())

	waitFor(t, "the event-driven restart", 2*time.Second, func() bool {
		s := host.states()
		return len(s) == 1 && s[0] == "running"
	})
}

// A burst of events is one pass, not one per event; a later burst is another.
func TestRunCoalescesBurstsIntoOnePass(t *testing.T) {
	env := eventController(t)
	c, host, clock := env.c, env.host, env.clock
	stream := newFakeStream()
	c.Stream = stream
	c.Interval = time.Hour
	c.Debounce = 60 * time.Millisecond
	run := startRun(c)
	defer run.stop(t)
	<-stream.subscribed
	waitFor(t, "initial tick", 2*time.Second, func() bool { return c.Status().LastReconcileAt != nil })

	clock.set(t0.Add(time.Minute))
	for i := 0; i < 25; i++ {
		stream.emit(dieEvent())
	}
	waitFor(t, "the first pass", 2*time.Second, func() bool {
		host.fakeRuntime.mu.Lock()
		defer host.fakeRuntime.mu.Unlock()
		return host.refreshes >= 1
	})
	time.Sleep(250 * time.Millisecond)
	host.fakeRuntime.mu.Lock()
	n := host.refreshes
	host.fakeRuntime.mu.Unlock()
	if n != 1 {
		t.Fatalf("25 events in one window caused %d passes, want 1", n)
	}

	for i := 0; i < 5; i++ {
		stream.emit(dieEvent())
	}
	waitFor(t, "the second pass", 2*time.Second, func() bool {
		host.fakeRuntime.mu.Lock()
		defer host.fakeRuntime.mu.Unlock()
		return host.refreshes >= 2
	})
}

// Events that are not about a replica of a group never wake the controller.
func TestRunIgnoresUnrelatedEvents(t *testing.T) {
	env := eventController(t)
	c, host := env.c, env.host
	stream := newFakeStream()
	c.Stream = stream
	c.Interval = time.Hour
	c.Debounce = 10 * time.Millisecond
	run := startRun(c)
	defer run.stop(t)
	<-stream.subscribed
	waitFor(t, "initial tick", 2*time.Second, func() bool { return c.Status().LastReconcileAt != nil })

	for _, mod := range []func(*models.RuntimeEvent){
		func(e *models.RuntimeEvent) { e.Action = "start" },
		func(e *models.RuntimeEvent) { e.Source = EventSource },
		func(e *models.RuntimeEvent) { e.ScopeKey = "compose/h1/shop" },
	} {
		ev := dieEvent()
		mod(&ev)
		stream.emit(ev)
	}
	time.Sleep(100 * time.Millisecond)
	if host.refreshes != 0 {
		t.Fatalf("unrelated events caused %d refreshes", host.refreshes)
	}
}

// The tick is still the fallback: with a stream that never delivers, and even
// one that has closed, a crashed replica is restarted on the tick.
func TestRunStillTicksWhenStreamIsSilentOrClosed(t *testing.T) {
	for name, closeStream := range map[string]bool{"silent": false, "closed": true} {
		t.Run(name, func(t *testing.T) {
			env := eventController(t)
			c, host, clock := env.c, env.host, env.clock
			stream := newFakeStream()
			if closeStream {
				close(stream.ch)
			}
			c.Stream = stream
			c.Interval = 15 * time.Millisecond
			run := startRun(c)
			defer run.stop(t)
			<-stream.subscribed
			clock.set(t0.Add(time.Minute))
			host.crash()
			host.publish() // the tick plans from a report, which shows the crash
			waitFor(t, "the tick to restart the replica", 2*time.Second, func() bool {
				s := host.states()
				return len(s) == 1 && s[0] == "running"
			})
		})
	}
}

// Shutdown: Run returns, closes its subscription once, releases the lease, and
// leaves no goroutine behind.
func TestRunShutdownLeavesNoGoroutinesAndReleasesLease(t *testing.T) {
	env := eventController(t)
	c, clock := env.c, env.clock
	db := env.db
	stream := newFakeStream()
	c.Stream = stream
	c.Interval = 10 * time.Millisecond
	c.Debounce = 5 * time.Millisecond

	runtime.GC()
	base := runtime.NumGoroutine()
	run := startRun(c)
	<-stream.subscribed
	for i := 0; i < 20; i++ {
		stream.emit(dieEvent())
	}
	time.Sleep(60 * time.Millisecond)
	run.stop(t)

	if n := stream.closeCount(); n != 1 {
		t.Fatalf("subscription closed %d times, want once", n)
	}
	waitFor(t, "goroutines to exit", 2*time.Second, func() bool { return runtime.NumGoroutine() <= base })

	l := lease.New(db)
	l.Now = clock.now
	if _, _, live, err := l.Holder(LeaseName); err != nil || live {
		t.Fatalf("lease live=%v err=%v after shutdown, want released", live, err)
	}
}

// Shutdown in the middle of a pass that is waiting on a slow agent call does not
// hang: cancelling ctx ends the pull, and Run returns.
func TestRunShutdownDuringPull(t *testing.T) {
	db := replicaDB(t)
	clock := &testClock{t: t0}
	rt := newFakeRuntime("h1")
	started := make(chan struct{})
	rt.pullHook = func(ctx context.Context, _ string) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	}
	sink := &recordSink{}
	c := newTestController(db, clock, rt, pullFleetOf(t0, map[string]*fakeRuntime{"h1": rt}), sink, "ctl-a")
	stream := newFakeStream()
	c.Stream = stream
	seedGroup(t, db, 1, "h1")
	run := startRun(c)
	<-started
	run.stop(t)
	for _, a := range sink.actions() {
		if a == EventFailed {
			t.Fatal("a pull cancelled by shutdown was recorded as a failure")
		}
	}
}
