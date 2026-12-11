package replicas

import (
	"context"
	"testing"
	"time"

	"conman-backend/internal/lease"
	"conman-backend/internal/models"
	"conman-backend/internal/workloads"
)

// stealingAgents takes the lease away from the controller right after the
// first container is started, as a slow agent call outliving the TTL would.
type stealingAgents struct {
	*fakeRuntime
	steal  func()
	stolen bool
}

func (s *stealingAgents) StartContainer(ctx context.Context, agentID, id string) error {
	err := s.fakeRuntime.StartContainer(ctx, agentID, id)
	if !s.stolen {
		s.stolen = true
		s.steal()
	}
	return err
}

func TestControllerRefencesBeforeEveryAction(t *testing.T) {
	db := replicaDB(t)
	clock := &testClock{t: t0}
	rt := newFakeRuntime("h1")
	sink := &recordSink{}
	fleet := fleetOf(t0, map[string]*fakeRuntime{"h1": rt})
	agents := &stealingAgents{fakeRuntime: rt, steal: func() {
		clock.set(t0.Add(LeaseTTL + time.Second))
		l := lease.New(db)
		l.Now = clock.now
		if _, ok, err := l.Acquire(LeaseName, "ctl-b", LeaseTTL); err != nil || !ok {
			t.Errorf("takeover failed: ok=%v err=%v", ok, err)
		}
	}}
	c := newTestController(db, clock, agents, fleet, sink, "ctl-a")
	seedGroup(t, db, 3, "h1")

	if err := c.Tick(context.Background()); err != nil {
		t.Fatalf("Tick returned %v, want nil when the lease is lost", err)
	}
	// One create plus its start, then the lease is gone: no second create.
	if got := rt.callCount(); got != 2 {
		t.Fatalf("agent calls = %d (%v), want 2 (create+start of the first replica only)", got, rt.calls)
	}
	if c.Status().Leading {
		t.Fatal("controller still reports leading after losing the lease")
	}
}

func TestControllerSkipsGroupDeletedDuringPass(t *testing.T) {
	db := replicaDB(t)
	clock := &testClock{t: t0}
	rt := newFakeRuntime("h1")
	sink := &recordSink{}
	inner := fleetOf(t0, map[string]*fakeRuntime{"h1": rt})
	g := seedGroup(t, db, 2, "h1")
	fleet := workloads.FuncFleet(func(ctx context.Context) (workloads.Fleet, error) {
		// The group list has already been read; the group is deleted now.
		if err := db.Delete(&models.ReplicaGroup{}, g.ID).Error; err != nil {
			t.Fatal(err)
		}
		return inner.Fleet(ctx)
	})
	c := newTestController(db, clock, rt, fleet, sink, "ctl-a")

	if err := c.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if rt.callCount() != 0 {
		t.Fatalf("controller acted on a group deleted during the pass: %v", rt.calls)
	}
}

func TestControllerSkipsGroupPausedDuringPass(t *testing.T) {
	db := replicaDB(t)
	clock := &testClock{t: t0}
	rt := newFakeRuntime("h1")
	sink := &recordSink{}
	inner := fleetOf(t0, map[string]*fakeRuntime{"h1": rt})
	g := seedGroup(t, db, 2, "h1")
	fleet := workloads.FuncFleet(func(ctx context.Context) (workloads.Fleet, error) {
		if err := db.Model(&models.ReplicaGroup{}).Where("id = ?", g.ID).Update("paused", true).Error; err != nil {
			t.Fatal(err)
		}
		return inner.Fleet(ctx)
	})
	c := newTestController(db, clock, rt, fleet, sink, "ctl-a")

	if err := c.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if rt.callCount() != 0 {
		t.Fatalf("controller acted on a group paused during the pass: %v", rt.calls)
	}
}
