package replicas

import (
	"context"
	"testing"
	"time"

	"conman-backend/internal/lease"
	"conman-backend/internal/models"
	"conman-backend/internal/workloads"
	"conman-backend/pkg/protocol"
)

func (f *fakeRuntime) has(id string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, ok := f.containers[id]
	return ok
}

func (f *fakeRuntime) seed(c protocol.Container) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.containers[c.ID] = c
}

// The controller removes only containers that carry both labels of a stored
// group. A container with no labels, a group that is not stored, the same group
// name in another namespace, or only one of the two labels is never touched.
func TestControllerOnlyRemovesContainersOfStoredGroups(t *testing.T) {
	db := replicaDB(t)
	clock := &testClock{t: t0}
	rt := newFakeRuntime("h1")
	sink := &recordSink{}
	c := newTestController(db, clock, rt, fleetOf(t0, map[string]*fakeRuntime{"h1": rt}), sink, "ctl-a")
	seedGroup(t, db, 1, "h1") // shop/web, desired 1

	lbl := func(ns, group, idx string) map[string]string {
		l := map[string]string{LabelGeneration: "1"}
		if ns != "" {
			l[LabelNamespace] = ns
		}
		if group != "" {
			l[LabelGroup] = group
		}
		if idx != "" {
			l[LabelReplica] = idx
		}
		return l
	}
	rt.seed(protocol.Container{ID: "plain", Name: "plain", State: "running"})
	rt.seed(protocol.Container{ID: "ghost", Name: "ghost", State: "running", Labels: lbl("shop", "ghost", "5")})
	rt.seed(protocol.Container{ID: "other-ns", Name: "other-ns", State: "running", Labels: lbl("other", "web", "7")})
	rt.seed(protocol.Container{ID: "no-ns-label", Name: "no-ns-label", State: "running", Labels: lbl("", "web", "8")})
	rt.seed(protocol.Container{ID: "no-group-label", Name: "no-group-label", State: "running", Labels: lbl("shop", "", "8")})
	// Positive control: index 9 of shop/web is above desired and is removed.
	rt.seed(protocol.Container{ID: "owned-high", Name: "owned-high", State: "running", Labels: lbl("shop", "web", "9")})

	for i := 0; i < 4; i++ {
		clock.set(t0.Add(time.Duration(i) * time.Minute))
		if err := c.Tick(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"plain", "ghost", "other-ns", "no-ns-label", "no-group-label"} {
		if !rt.has(id) {
			t.Errorf("container %q is not owned by a stored group but was removed", id)
		}
	}
	if rt.has("owned-high") {
		t.Error("control failed: a surplus replica of the stored group was not removed")
	}
}

// A group that is deleted (the keep path) has no row, so the controller never
// lists it again: its containers are left exactly as they are, even after one
// crashes and the backoff has long elapsed.
func TestControllerIgnoresDeletedGroupContainers(t *testing.T) {
	db := replicaDB(t)
	clock := &testClock{t: t0}
	rt := newFakeRuntime("h1")
	sink := &recordSink{}
	c := newTestController(db, clock, rt, fleetOf(t0, map[string]*fakeRuntime{"h1": rt}), sink, "ctl-a")
	g := seedGroup(t, db, 2, "h1")

	if err := c.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := len(rt.list()); n < 2 {
		t.Fatalf("setup: %d containers after the first tick, want the group's replicas", n)
	}
	// Delete the group, as DELETE ?containers=keep does after pausing it.
	if err := db.Delete(&models.ReplicaGroup{}, g.ID).Error; err != nil {
		t.Fatal(err)
	}
	// One replica crashes.
	var crashed string
	for _, ct := range rt.list() {
		if ct.Labels[LabelGroup] == "web" {
			crashed = ct.ID
			ct.State = "exited"
			rt.seed(ct)
			break
		}
	}
	if crashed == "" {
		t.Fatal("setup: no replica found")
	}
	before := rt.callCount()
	events := len(sink.actions())
	for i := 1; i <= 6; i++ {
		clock.set(t0.Add(time.Duration(i) * 10 * time.Minute))
		if err := c.Tick(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if rt.callCount() != before {
		t.Fatalf("controller made %d calls for a deleted group", rt.callCount()-before)
	}
	if len(sink.actions()) != events {
		t.Fatalf("controller wrote events for a deleted group: %v", sink.actions()[events:])
	}
	for _, ct := range rt.list() {
		if ct.ID == crashed && ct.State != "exited" {
			t.Fatal("the crashed replica of a deleted group was restarted")
		}
	}
}

// Fencing: the lease is taken by someone else after this controller acquired it
// but before it acted. The renewal before the batch fails with ErrNotHeld and
// nothing is sent to any agent.
func TestControllerStopsWhenLeaseIsTakenMidTick(t *testing.T) {
	db := replicaDB(t)
	clock := &testClock{t: t0}
	rt := newFakeRuntime("h1")
	sink := &recordSink{}
	inner := fleetOf(t0, map[string]*fakeRuntime{"h1": rt})
	stolen := false
	fleet := workloads.FuncFleet(func(ctx context.Context) (workloads.Fleet, error) {
		if !stolen {
			stolen = true
			// The holder stalls past its TTL and another instance takes over.
			clock.set(t0.Add(LeaseTTL + time.Second))
			l := lease.New(db)
			l.Now = clock.now
			if _, ok, err := l.Acquire(LeaseName, "ctl-b", LeaseTTL); err != nil || !ok {
				t.Errorf("takeover failed: ok=%v err=%v", ok, err)
			}
		}
		return inner.Fleet(ctx)
	})
	c := newTestController(db, clock, rt, fleet, sink, "ctl-a")
	seedGroup(t, db, 2, "h1")

	if err := c.Tick(context.Background()); err != nil {
		t.Fatalf("Tick returned %v, want nil when the lease is lost", err)
	}
	if rt.callCount() != 0 {
		t.Fatalf("controller made %d agent calls after losing the lease", rt.callCount())
	}
	if len(sink.actions()) != 0 {
		t.Fatalf("controller wrote events after losing the lease: %v", sink.actions())
	}
	if c.Status().Leading {
		t.Fatal("controller still reports leading after losing the lease")
	}
}

// The backoff set by a replica's own first start must hold for its first
// crash. A replica created in a pass is not in the snapshot that pass read, so
// it must not lose its restart history at the end of that pass.
func TestControllerCrashBackoffHoldsForFreshReplica(t *testing.T) {
	db := replicaDB(t)
	clock := &testClock{t: t0}
	rt := newFakeRuntime("h1")
	sink := &recordSink{}
	c := newTestController(db, clock, rt, fleetOf(t0, map[string]*fakeRuntime{"h1": rt}), sink, "ctl-a")
	seedGroup(t, db, 1, "h1")

	if err := c.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	created := rt.list()
	if len(created) != 1 {
		t.Fatalf("setup: %d containers after the first tick, want 1", len(created))
	}
	// The replica crashes one second after it started. Its next start is due
	// BackoffBase (10s) after that start.
	ct := created[0]
	ct.State = "exited"
	rt.seed(ct)
	clock.set(t0.Add(time.Second))
	before := rt.callCount()
	if err := c.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if rt.callCount() != before {
		t.Fatalf("crashed replica restarted %s after its start; the crash backoff is %s", time.Second, BackoffBase)
	}
	clock.set(t0.Add(BackoffBase + time.Second))
	if err := c.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := rt.list()[0].State; got != "running" {
		t.Fatalf("replica is %s after the backoff elapsed, want running", got)
	}
}
