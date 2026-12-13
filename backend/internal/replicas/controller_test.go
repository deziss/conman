package replicas

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"conman-backend/internal/lease"
	"conman-backend/internal/models"
	"conman-backend/internal/workloads"
	"conman-backend/pkg/protocol"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// fakeRuntime is an AgentClient that keeps containers in memory, and a fleet
// view of them, so Tick sees its own effects on the next pass.
type fakeRuntime struct {
	mu         sync.Mutex
	name       string
	containers map[string]protocol.Container // by id
	nextID     int
	calls      []string
	failCreate bool
	failStart  bool

	// Image and refresh behaviour. None of it is reachable from a fleet that
	// does not advertise image.pull, which the original tests use.
	images     map[string]bool // images present on the host
	pullErr    error
	pullHook   func(ctx context.Context, image string) error // runs before the pull is recorded
	pulls      []string
	hasChecks  int
	hasErr     error
	refreshes  int
	refreshErr error
	onRefresh  func()
}

func newFakeRuntime(name string) *fakeRuntime {
	return &fakeRuntime{name: name, containers: map[string]protocol.Container{}, images: map[string]bool{}}
}

func (f *fakeRuntime) HasImage(_ context.Context, _, image string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hasChecks++
	return f.images[image], f.hasErr
}

func (f *fakeRuntime) Pull(ctx context.Context, _, image string) error {
	if f.pullHook != nil {
		if err := f.pullHook(ctx, image); err != nil {
			return err
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pulls = append(f.pulls, image)
	if f.pullErr != nil {
		return f.pullErr
	}
	f.images[image] = true
	return nil
}

func (f *fakeRuntime) Refresh(context.Context, string) error {
	f.mu.Lock()
	hook, err := f.onRefresh, f.refreshErr
	f.refreshes++
	f.mu.Unlock()
	if hook != nil {
		hook()
	}
	return err
}

func (f *fakeRuntime) CreateContainer(_ context.Context, agentID string, spec ContainerSpec) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "create:"+agentID)
	if f.failCreate {
		return "", errors.New("image not found")
	}
	f.nextID++
	id := fmt.Sprintf("%s-c%d", f.name, f.nextID)
	f.containers[id] = protocol.Container{ID: id, Name: spec.Name, State: "created", Labels: spec.Config.Labels}
	return id, nil
}

func (f *fakeRuntime) StartContainer(_ context.Context, agentID, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "start:"+agentID)
	if f.failStart {
		return errors.New("boom")
	}
	c, ok := f.containers[id]
	if !ok {
		return errors.New("no such container")
	}
	c.State = "running"
	f.containers[id] = c
	return nil
}

func (f *fakeRuntime) RemoveContainer(_ context.Context, agentID, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "remove:"+agentID)
	delete(f.containers, id)
	return nil
}

func (f *fakeRuntime) list() []protocol.Container {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]protocol.Container, 0, len(f.containers))
	for _, c := range f.containers {
		out = append(out, c)
	}
	return out
}

func (f *fakeRuntime) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

// fleetOf builds the fleet from one or more fake runtimes, one host each.
func fleetOf(now time.Time, hosts map[string]*fakeRuntime) workloads.FleetSource {
	return workloads.FuncFleet(func(context.Context) (workloads.Fleet, error) {
		f := workloads.Fleet{AsOf: now}
		for id, rt := range hosts {
			f.Hosts = append(f.Hosts, workloads.Host{
				ID: id, Name: id, RuntimeType: "docker", LastReport: now,
				HostInfo:   &protocol.HostInfo{Capabilities: map[string]protocol.Capability{protocol.CapContainerCreate: {Supported: true, Via: "native"}}},
				Containers: rt.list(),
			})
		}
		return f, nil
	})
}

type recordSink struct {
	mu     sync.Mutex
	events []models.RuntimeEvent
}

func (r *recordSink) Enqueue(ev models.RuntimeEvent) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, ev)
	return true
}

func (r *recordSink) actions() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, e := range r.events {
		out = append(out, e.Action)
	}
	return out
}

func replicaDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&models.ControllerLease{}, &models.ReplicaGroup{}); err != nil {
		t.Fatal(err)
	}
	return db
}

func seedGroup(t *testing.T, db *gorm.DB, desired int, hosts ...string) models.ReplicaGroup {
	t.Helper()
	g := models.ReplicaGroup{
		Name: "web", Namespace: "shop", Desired: desired, Generation: 1,
		Template:  models.ReplicaTemplate{Image: "nginx", Labels: map[string]string{}, RestartPolicy: "unless-stopped"},
		Placement: models.ReplicaPlacement{HostIDs: hosts, Strategy: "spread"},
		Update:    models.ReplicaUpdate{MaxUnavailable: 1},
	}
	if err := db.Create(&g).Error; err != nil {
		t.Fatal(err)
	}
	return g
}

type testClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *testClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *testClock) set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = t
}

func newTestController(db *gorm.DB, clock *testClock, agents AgentClient, fleet workloads.FleetSource, sink EventSink, holder string) *Controller {
	l := lease.New(db)
	l.Now = clock.now
	c := NewController(ListGroups(db), fleet, agents, sink, l, holder)
	c.Now = clock.now
	return c
}

func TestControllerConvergesScalesAndRollsRestart(t *testing.T) {
	db := replicaDB(t)
	clock := &testClock{t: t0}
	rt := newFakeRuntime("h1")
	sink := &recordSink{}
	c := newTestController(db, clock, rt, fleetOf(t0, map[string]*fakeRuntime{"h1": rt}), sink, "ctl-a")
	g := seedGroup(t, db, 2, "h1")

	// First pass: two replicas created and started.
	if err := c.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := len(rt.list()); n != 2 {
		t.Fatalf("after first tick: %d containers, want 2", n)
	}
	for _, ct := range rt.list() {
		if ct.State != "running" || ct.Labels[LabelGroup] != "web" || ct.Labels[LabelNamespace] != "shop" || ct.Labels[LabelGeneration] != "1" {
			t.Fatalf("replica %+v missing state or labels", ct)
		}
	}
	if got := strings.Join(sink.actions(), ","); got != "replica_create,replica_start,replica_create,replica_start" {
		t.Fatalf("events = %s", got)
	}
	for _, e := range sink.events {
		if e.Source != "replica_controller" || e.ScopeKey != "conman/shop" || e.Workload != "web" {
			t.Fatalf("event %+v has wrong source/scope/workload", e)
		}
	}

	// Second pass with nothing to do makes no calls.
	before := rt.callCount()
	clock.set(t0.Add(15 * time.Second))
	if err := c.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if rt.callCount() != before {
		t.Fatalf("converged group made %d extra calls", rt.callCount()-before)
	}

	// Scale down to one: the highest index goes.
	db.Model(&g).Update("desired", 1)
	clock.set(t0.Add(30 * time.Second))
	if err := c.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := len(rt.list()); n != 1 {
		t.Fatalf("after scale down: %d containers, want 1", n)
	}

	// Rolling restart: generation 2 replaces the remaining replica in place.
	db.Model(&g).Update("generation", 2)
	clock.set(t0.Add(45 * time.Second))
	if err := c.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	reps := rt.list()
	if len(reps) != 1 || reps[0].Labels[LabelGeneration] != "2" || reps[0].State != "running" {
		t.Fatalf("after rolling restart: %+v, want one running generation-2 replica", reps)
	}
	st := c.Status()
	if !st.Leading || st.LastReconcileAt == nil {
		t.Fatalf("status = %+v, want leading with a reconcile time", st)
	}
}

func TestControllerReplacesWhenRemovedHostLeavesPlacement(t *testing.T) {
	db := replicaDB(t)
	clock := &testClock{t: t0}
	h1, h2 := newFakeRuntime("h1"), newFakeRuntime("h2")
	fleet := fleetOf(t0, map[string]*fakeRuntime{"h1": h1, "h2": h2})
	sink := &recordSink{}
	c := newTestController(db, clock, nil, fleet, sink, "ctl-a")
	g := seedGroup(t, db, 1, "h1", "h2")
	c.Agents = agentRouter{"h1": h1, "h2": h2}
	// The replica starts on h2, which is then taken out of placement.
	h2.containers["h2-old"] = protocol.Container{ID: "h2-old", Name: "shop-web-0", State: "running",
		Labels: map[string]string{LabelGroup: "web", LabelNamespace: "shop", LabelReplica: "0", LabelGeneration: "1"}}
	g.Placement = models.ReplicaPlacement{HostIDs: []string{"h1"}, Strategy: "spread"}
	if err := db.Save(&g).Error; err != nil {
		t.Fatal(err)
	}

	if err := c.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(h1.list()) != 1 || len(h2.list()) != 1 {
		t.Fatalf("after first tick: h1=%d h2=%d, want replacement on h1 and old replica kept", len(h1.list()), len(h2.list()))
	}
	clock.set(t0.Add(15 * time.Second))
	if err := c.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(h2.list()) != 0 || len(h1.list()) != 1 {
		t.Fatalf("after second tick: h1=%d h2=%d, want old replica removed", len(h1.list()), len(h2.list()))
	}
}

// agentRouter sends each action to the runtime of the agent it names.
type agentRouter map[string]*fakeRuntime

func (a agentRouter) CreateContainer(ctx context.Context, agentID string, spec ContainerSpec) (string, error) {
	return a[agentID].CreateContainer(ctx, agentID, spec)
}
func (a agentRouter) StartContainer(ctx context.Context, agentID, id string) error {
	return a[agentID].StartContainer(ctx, agentID, id)
}
func (a agentRouter) RemoveContainer(ctx context.Context, agentID, id string) error {
	return a[agentID].RemoveContainer(ctx, agentID, id)
}
func (a agentRouter) HasImage(ctx context.Context, agentID, image string) (bool, error) {
	return a[agentID].HasImage(ctx, agentID, image)
}
func (a agentRouter) Pull(ctx context.Context, agentID, image string) error {
	return a[agentID].Pull(ctx, agentID, image)
}
func (a agentRouter) Refresh(ctx context.Context, agentID string) error {
	return a[agentID].Refresh(ctx, agentID)
}

func TestControllerRecordsFailedCreateAndKeepsGoing(t *testing.T) {
	db := replicaDB(t)
	clock := &testClock{t: t0}
	rt := newFakeRuntime("h1")
	rt.failCreate = true
	sink := &recordSink{}
	c := newTestController(db, clock, rt, fleetOf(t0, map[string]*fakeRuntime{"h1": rt}), sink, "ctl-a")
	seedGroup(t, db, 2, "h1")

	if err := c.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	got := sink.actions()
	if len(got) != 2 || got[0] != "replica_failed" || got[1] != "replica_failed" {
		t.Fatalf("events = %v, want two replica_failed and the pass continuing", got)
	}
}

func TestControllerPauseStopsActions(t *testing.T) {
	db := replicaDB(t)
	clock := &testClock{t: t0}
	rt := newFakeRuntime("h1")
	c := newTestController(db, clock, rt, fleetOf(t0, map[string]*fakeRuntime{"h1": rt}), &recordSink{}, "ctl-a")
	g := seedGroup(t, db, 2, "h1")
	db.Model(&g).Update("paused", true)
	if err := c.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if rt.callCount() != 0 {
		t.Fatalf("paused group made %d calls", rt.callCount())
	}
}

func TestControllerDoesNothingWhenNotEntitled(t *testing.T) {
	db := replicaDB(t)
	clock := &testClock{t: t0}
	rt := newFakeRuntime("h1")
	c := newTestController(db, clock, rt, fleetOf(t0, map[string]*fakeRuntime{"h1": rt}), &recordSink{}, "ctl-a")
	c.Entitled = func() bool { return false }
	seedGroup(t, db, 2, "h1")
	if err := c.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if rt.callCount() != 0 {
		t.Fatalf("unentitled controller made %d calls", rt.callCount())
	}
	var n int64
	db.Model(&models.ControllerLease{}).Count(&n)
	if n != 0 {
		t.Fatal("unentitled controller took the lease")
	}
}

// Two controllers share one database. Only the lease holder acts. When the
// holder stops renewing and its lease expires, the other takes over.
func TestTwoControllersOnlyOneActs(t *testing.T) {
	db := replicaDB(t)
	clock := &testClock{t: t0}
	rtA, rtB := newFakeRuntime("h1"), newFakeRuntime("h1")
	fleet := fleetOf(t0, map[string]*fakeRuntime{"h1": rtA})
	sinkA, sinkB := &recordSink{}, &recordSink{}
	a := newTestController(db, clock, rtA, fleet, sinkA, "ctl-a")
	b := newTestController(db, clock, rtB, fleet, sinkB, "ctl-b")
	seedGroup(t, db, 2, "h1")

	ctx := context.Background()
	if err := a.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if err := b.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if rtB.callCount() != 0 || b.Status().Leading {
		t.Fatalf("second controller acted (%d calls) while the first held the lease", rtB.callCount())
	}
	if rtA.callCount() == 0 || !a.Status().Leading {
		t.Fatal("first controller did not act")
	}

	// The holder goes silent past the TTL. The other instance takes over and
	// sees the fleet as it is now.
	clock.set(t0.Add(LeaseTTL + time.Second))
	// Scale up while the first holder is gone, so the new holder has work to do.
	db.Model(&models.ReplicaGroup{}).Where("name = ?", "web").Update("desired", 3)
	if err := b.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if !b.Status().Leading {
		t.Fatal("standby did not take over an expired lease")
	}
	if rtB.callCount() == 0 {
		t.Fatal("new holder did not act")
	}
	// A former holder that wakes up does not act: its lease is gone.
	before := rtA.callCount()
	if err := a.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if rtA.callCount() != before || a.Status().Leading {
		t.Fatal("former holder acted after losing the lease")
	}
}

func TestControllerReleasesLeaseOnShutdown(t *testing.T) {
	db := replicaDB(t)
	clock := &testClock{t: t0}
	rt := newFakeRuntime("h1")
	c := newTestController(db, clock, rt, fleetOf(t0, map[string]*fakeRuntime{"h1": rt}), &recordSink{}, "ctl-a")
	if err := c.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	c.release()
	l := lease.New(db)
	l.Now = clock.now
	holder, _, live, err := l.Holder(LeaseName)
	if err != nil || holder != "ctl-a" || live {
		t.Fatalf("after release: holder=%q live=%v err=%v, want ctl-a expired", holder, live, err)
	}
}
