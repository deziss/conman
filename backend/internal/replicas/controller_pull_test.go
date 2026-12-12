package replicas

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"conman-backend/internal/lease"
	"conman-backend/internal/models"
	"conman-backend/internal/workloads"
	"conman-backend/pkg/protocol"
)

// pullFleetOf is fleetOf for hosts that advertise image.pull, except those in
// noPull. Reports stay at now, as in fleetOf.
func pullFleetOf(now time.Time, hosts map[string]*fakeRuntime, noPull ...string) workloads.FleetSource {
	skip := map[string]bool{}
	for _, id := range noPull {
		skip[id] = true
	}
	return workloads.FuncFleet(func(context.Context) (workloads.Fleet, error) {
		f := workloads.Fleet{AsOf: now}
		for id, rt := range hosts {
			caps := map[string]protocol.Capability{protocol.CapContainerCreate: {Supported: true, Via: "native"}}
			if !skip[id] {
				caps[protocol.CapImagePull] = protocol.Capability{Supported: true, Via: "native"}
			}
			f.Hosts = append(f.Hosts, workloads.Host{
				ID: id, Name: id, RuntimeType: "docker", LastReport: now,
				HostInfo: &protocol.HostInfo{Capabilities: caps}, Containers: rt.list(),
			})
		}
		return f, nil
	})
}

func eventActions(sink *recordSink) string {
	return strings.Join(sink.actions(), ",")
}

func (f *fakeRuntime) pulled() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.pulls...)
}

// A missing image is pulled before the first create, once for every replica of
// the batch that needs it, and the pull is recorded as a controller event.
func TestPullsMissingImageOncePerHostImageBeforeCreate(t *testing.T) {
	db := replicaDB(t)
	clock := &testClock{t: t0}
	rt := newFakeRuntime("h1")
	rt.pullHook = func(context.Context, string) error {
		if n := len(rt.list()); n != 0 {
			t.Errorf("image pulled after %d containers were already created", n)
		}
		return nil
	}
	sink := &recordSink{}
	c := newTestController(db, clock, rt, pullFleetOf(t0, map[string]*fakeRuntime{"h1": rt}), sink, "ctl-a")
	seedGroup(t, db, 3, "h1")

	if err := c.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := rt.pulled(); len(got) != 1 || got[0] != "nginx" {
		t.Fatalf("pulls = %v, want exactly one pull of nginx for three replicas", got)
	}
	if rt.hasChecks != 1 {
		t.Fatalf("image presence checked %d times, want once", rt.hasChecks)
	}
	if n := len(rt.list()); n != 3 {
		t.Fatalf("%d replicas created, want 3", n)
	}
	want := "replica_pull,replica_create,replica_start,replica_create,replica_start,replica_create,replica_start"
	if got := eventActions(sink); got != want {
		t.Fatalf("events = %s\nwant     %s", got, want)
	}
	first := sink.events[0]
	if first.Source != EventSource || first.ScopeKey != "conman/shop" || first.Workload != "web" ||
		first.AgentID != "h1" || !strings.Contains(first.Reason, "nginx") {
		t.Fatalf("pull event = %+v", first)
	}
}

// Two groups that run the same image on the same host share one pull in a pass.
func TestPullIsSharedAcrossGroupsInOnePass(t *testing.T) {
	db := replicaDB(t)
	clock := &testClock{t: t0}
	rt := newFakeRuntime("h1")
	c := newTestController(db, clock, rt, pullFleetOf(t0, map[string]*fakeRuntime{"h1": rt}), &recordSink{}, "ctl-a")
	seedGroup(t, db, 1, "h1")
	api := models.ReplicaGroup{
		Name: "api", Namespace: "shop", Desired: 1, Generation: 1,
		Template:  models.ReplicaTemplate{Image: "nginx", Labels: map[string]string{}, RestartPolicy: "unless-stopped"},
		Placement: models.ReplicaPlacement{HostIDs: []string{"h1"}, Strategy: "spread"},
		Update:    models.ReplicaUpdate{MaxUnavailable: 1},
	}
	if err := db.Create(&api).Error; err != nil {
		t.Fatal(err)
	}
	if err := c.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := len(rt.list()); n != 2 {
		t.Fatalf("%d replicas created, want 2", n)
	}
	if got := rt.pulled(); len(got) != 1 {
		t.Fatalf("pulls = %v, want one for two groups sharing an image", got)
	}
}

func TestPullsExactlyTheTemplateImage(t *testing.T) {
	digest := "registry.example.com:5000/team/app@sha256:" + strings.Repeat("ab", 32)
	for _, image := range []string{
		"nginx",
		"nginx:1.27-alpine",
		"registry.example.com:5000/team/app:v1.2.3",
		digest,
		"registry.example.com/team/app:v1@sha256:" + strings.Repeat("cd", 32),
	} {
		t.Run(image, func(t *testing.T) {
			db := replicaDB(t)
			clock := &testClock{t: t0}
			rt := newFakeRuntime("h1")
			c := newTestController(db, clock, rt, pullFleetOf(t0, map[string]*fakeRuntime{"h1": rt}), &recordSink{}, "ctl-a")
			g := seedGroup(t, db, 1, "h1")
			g.Template = models.ReplicaTemplate{Image: image, Labels: map[string]string{}, RestartPolicy: "no"}
			if err := db.Save(&g).Error; err != nil {
				t.Fatal(err)
			}
			if err := c.Tick(context.Background()); err != nil {
				t.Fatal(err)
			}
			if got := rt.pulled(); len(got) != 1 || got[0] != image {
				t.Fatalf("pulls = %v, want exactly %q", got, image)
			}
			if len(rt.list()) != 1 || rt.list()[0].State != "running" {
				t.Fatalf("replica not created and started after the pull: %+v", rt.list())
			}
		})
	}
}

// An image the host already has is never pulled: no registry round trip, no
// pull event, and a mutable tag is not moved under running replicas.
func TestNoPullWhenHostAlreadyHasImage(t *testing.T) {
	db := replicaDB(t)
	clock := &testClock{t: t0}
	rt := newFakeRuntime("h1")
	rt.images["nginx"] = true
	sink := &recordSink{}
	c := newTestController(db, clock, rt, pullFleetOf(t0, map[string]*fakeRuntime{"h1": rt}), sink, "ctl-a")
	seedGroup(t, db, 1, "h1")
	if err := c.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(rt.pulled()) != 0 {
		t.Fatalf("pulled %v although the host has the image", rt.pulled())
	}
	if got := eventActions(sink); got != "replica_create,replica_start" {
		t.Fatalf("events = %s", got)
	}
}

// If the presence check itself fails (an old agent, a runtime error) the image
// is pulled rather than assumed present.
func TestPullsWhenImagePresenceIsUnknown(t *testing.T) {
	db := replicaDB(t)
	clock := &testClock{t: t0}
	rt := newFakeRuntime("h1")
	rt.hasErr = errors.New("agent returned 501")
	c := newTestController(db, clock, rt, pullFleetOf(t0, map[string]*fakeRuntime{"h1": rt}), &recordSink{}, "ctl-a")
	seedGroup(t, db, 1, "h1")
	if err := c.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(rt.pulled()) != 1 {
		t.Fatalf("pulls = %v, want one", rt.pulled())
	}
}

// A host without image.pull is not asked to pull; the create is attempted with
// whatever image the host has.
func TestNoPullWithoutImagePullCapability(t *testing.T) {
	db := replicaDB(t)
	clock := &testClock{t: t0}
	rt := newFakeRuntime("h1")
	sink := &recordSink{}
	c := newTestController(db, clock, rt, pullFleetOf(t0, map[string]*fakeRuntime{"h1": rt}, "h1"), sink, "ctl-a")
	seedGroup(t, db, 1, "h1")
	if err := c.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(rt.pulled()) != 0 || rt.hasChecks != 0 {
		t.Fatalf("pulls=%v checks=%d on a host without image.pull", rt.pulled(), rt.hasChecks)
	}
	if got := eventActions(sink); got != "replica_create,replica_start" {
		t.Fatalf("events = %s, want the create attempted", got)
	}
}

// The original fixture advertises only container.create, so nothing about the
// pull path may touch it.
func TestNoPullWhenCapabilityIsNotReportedAtAll(t *testing.T) {
	db := replicaDB(t)
	clock := &testClock{t: t0}
	rt := newFakeRuntime("h1")
	c := newTestController(db, clock, rt, fleetOf(t0, map[string]*fakeRuntime{"h1": rt}), &recordSink{}, "ctl-a")
	seedGroup(t, db, 1, "h1")
	if err := c.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(rt.pulled()) != 0 || rt.hasChecks != 0 || len(rt.list()) != 1 {
		t.Fatalf("pulls=%v checks=%d containers=%d", rt.pulled(), rt.hasChecks, len(rt.list()))
	}
}

// A failed pull skips the create, records replica_failed, and backs off:
// 10s, then 20s. Nothing is pulled or logged while the backoff holds, so a
// registry that is down is not hit on every pass.
func TestPullFailureBacksOffInsteadOfHotLooping(t *testing.T) {
	db := replicaDB(t)
	clock := &testClock{t: t0}
	rt := newFakeRuntime("h1")
	rt.pullErr = errors.New("pull access denied")
	sink := &recordSink{}
	c := newTestController(db, clock, rt, pullFleetOf(t0, map[string]*fakeRuntime{"h1": rt}), sink, "ctl-a")
	seedGroup(t, db, 2, "h1")
	ctx := context.Background()

	if err := c.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if got := eventActions(sink); got != "replica_pull,replica_failed" {
		t.Fatalf("events = %s, want one pull attempt and one failure for two replicas", got)
	}
	fail := sink.events[1]
	if !strings.Contains(fail.Reason, "image pull failed") || !strings.Contains(fail.Reason, "pull access denied") ||
		!strings.Contains(fail.Reason, "10s") {
		t.Fatalf("failure reason = %q", fail.Reason)
	}
	if len(rt.list()) != 0 || rt.callCount() != 0 {
		t.Fatalf("a create was attempted after a failed pull: %v", rt.calls)
	}

	// Inside the backoff: no pull, no presence check, no event.
	for _, d := range []time.Duration{time.Second, 5 * time.Second, 9 * time.Second} {
		clock.set(t0.Add(d))
		if err := c.Tick(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if len(rt.pulled()) != 1 || len(sink.events) != 2 || rt.hasChecks != 1 {
		t.Fatalf("hot loop: pulls=%d events=%d checks=%d inside the backoff", len(rt.pulled()), len(sink.events), rt.hasChecks)
	}

	// Backoff over: one more attempt, which fails and doubles the wait.
	clock.set(t0.Add(11 * time.Second))
	if err := c.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if len(rt.pulled()) != 2 {
		t.Fatalf("pulls = %d after the backoff, want a second attempt", len(rt.pulled()))
	}
	if r := sink.events[len(sink.events)-1].Reason; !strings.Contains(r, "20s") {
		t.Fatalf("second failure reason = %q, want the doubled 20s backoff", r)
	}
	clock.set(t0.Add(11*time.Second + 19*time.Second))
	if err := c.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if len(rt.pulled()) != 2 {
		t.Fatal("pulled again before the doubled backoff elapsed")
	}

	// The registry recovers: the next attempt after the backoff pulls and creates.
	rt.pullErr = nil
	clock.set(t0.Add(11*time.Second + 21*time.Second))
	if err := c.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if n := len(rt.list()); n != 2 {
		t.Fatalf("%d replicas after the pull recovered, want 2", n)
	}
	if st := c.pullState(pullKey{AgentID: "h1", Image: "nginx"}); st.Count != 0 {
		t.Fatalf("pull backoff not cleared after a success: %+v", st)
	}
}

// The planner skips a host whose pull is backing off, so a missing replica goes
// to another host of the placement and the group is not stuck on the bad one.
func TestPullFailureOnOneHostPlacesReplicaOnAnother(t *testing.T) {
	db := replicaDB(t)
	clock := &testClock{t: t0}
	h1, h2 := newFakeRuntime("h1"), newFakeRuntime("h2")
	h1.pullErr = errors.New("no route to registry")
	sink := &recordSink{}
	fleet := pullFleetOf(t0, map[string]*fakeRuntime{"h1": h1, "h2": h2})
	c := newTestController(db, clock, agentRouter{"h1": h1, "h2": h2}, fleet, sink, "ctl-a")
	seedGroup(t, db, 1, "h1", "h2")
	ctx := context.Background()

	if err := c.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if len(h1.list())+len(h2.list()) != 0 {
		t.Fatal("replica created in the pass whose pull failed")
	}
	clock.set(t0.Add(time.Second))
	if err := c.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if len(h1.list()) != 0 || len(h2.list()) != 1 {
		t.Fatalf("h1=%d h2=%d, want the replica on h2 while h1 backs off", len(h1.list()), len(h2.list()))
	}
	if len(h1.pulled()) != 1 {
		t.Fatalf("h1 was asked to pull %d times, want 1", len(h1.pulled()))
	}
}

// A rolling replacement pulls before it removes. If the pull fails, the running
// replica of the old generation is left alone instead of being taken down for a
// replacement that cannot start.
func TestRollingReplacementKeepsOldReplicaWhenPullFails(t *testing.T) {
	db := replicaDB(t)
	clock := &testClock{t: t0}
	rt := newFakeRuntime("h1")
	sink := &recordSink{}
	c := newTestController(db, clock, rt, pullFleetOf(t0, map[string]*fakeRuntime{"h1": rt}), sink, "ctl-a")
	g := seedGroup(t, db, 1, "h1")
	rt.images["nginx"] = true
	ctx := context.Background()
	if err := c.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	old := rt.list()
	if len(old) != 1 || old[0].State != "running" {
		t.Fatalf("setup: %+v", old)
	}

	// Generation 2 runs a different image that cannot be pulled.
	rt.pullErr = errors.New("manifest unknown")
	g.Generation = 2
	g.Template = models.ReplicaTemplate{Image: "nginx:2", Labels: map[string]string{}, RestartPolicy: "unless-stopped"}
	if err := db.Save(&g).Error; err != nil {
		t.Fatal(err)
	}
	clock.set(t0.Add(time.Minute))
	if err := c.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if now := rt.list(); len(now) != 1 || now[0].ID != old[0].ID || now[0].State != "running" {
		t.Fatalf("old replica was removed although the pull failed: %+v", now)
	}
	for _, a := range sink.actions() {
		if a == EventRemove {
			t.Fatal("a remove was recorded for a replacement that could not be pulled")
		}
	}

	// The image becomes pullable: the replacement goes ahead, pulled before the remove.
	rt.pullErr = nil
	clock.set(t0.Add(2 * time.Minute))
	if err := c.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	now := rt.list()
	if len(now) != 1 || now[0].ID == old[0].ID || now[0].Labels[LabelGeneration] != "2" {
		t.Fatalf("replacement did not happen after the pull succeeded: %+v", now)
	}
}

// A pull that outlasts the lease TTL keeps the lease alive, so the controller
// still holds it when the pull returns and carries on with the create.
func TestLongPullKeepsTheLeaseAlive(t *testing.T) {
	db := replicaDB(t)
	clock := &testClock{t: t0}
	rt := newFakeRuntime("h1")
	c := newTestController(db, clock, rt, pullFleetOf(t0, map[string]*fakeRuntime{"h1": rt}), &recordSink{}, "ctl-a")
	c.KeepAlive = 2 * time.Millisecond
	seedGroup(t, db, 1, "h1")

	expiry := func() time.Time {
		var row models.ControllerLease
		if err := db.First(&row, "name = ?", LeaseName).Error; err != nil {
			t.Fatal(err)
		}
		return row.ExpiresAt
	}
	// Time passes in the fake clock while the pull is in flight. After each
	// step the hook waits for the keepalive to push the expiry past it.
	rt.pullHook = func(ctx context.Context, _ string) error {
		for _, at := range []time.Duration{25 * time.Second, 50 * time.Second, 75 * time.Second} {
			clock.set(t0.Add(at))
			deadline := time.Now().Add(5 * time.Second)
			for !expiry().After(clock.now().Add(LeaseTTL - 5*time.Second)) {
				if time.Now().After(deadline) {
					t.Errorf("lease not renewed during the pull at +%s", at)
					return nil
				}
				time.Sleep(time.Millisecond)
			}
		}
		return nil
	}
	if err := c.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := len(rt.list()); n != 1 {
		t.Fatalf("%d replicas after a long pull, want 1", n)
	}
	l := lease.New(db)
	l.Now = clock.now
	holder, token, live, err := l.Holder(LeaseName)
	if err != nil || holder != "ctl-a" || token != 1 || !live {
		t.Fatalf("lease after the pull: holder=%q token=%d live=%v err=%v, want ctl-a token 1 live", holder, token, live, err)
	}
}

// If the lease is taken over during a pull, the pull is cancelled and nothing
// else is done: no create, no failure event, no pull backoff recorded.
func TestLeaseLostDuringPullStopsThePass(t *testing.T) {
	db := replicaDB(t)
	clock := &testClock{t: t0}
	rt := newFakeRuntime("h1")
	sink := &recordSink{}
	c := newTestController(db, clock, rt, pullFleetOf(t0, map[string]*fakeRuntime{"h1": rt}), sink, "ctl-a")
	c.KeepAlive = 2 * time.Millisecond
	seedGroup(t, db, 2, "h1")

	rt.pullHook = func(ctx context.Context, _ string) error {
		clock.set(t0.Add(LeaseTTL + time.Second))
		l := lease.New(db)
		l.Now = clock.now
		if _, ok, err := l.Acquire(LeaseName, "ctl-b", LeaseTTL); err != nil || !ok {
			t.Errorf("takeover failed: ok=%v err=%v", ok, err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(5 * time.Second):
			t.Error("pull was not cancelled after the lease was lost")
			return nil
		}
	}
	if err := c.Tick(context.Background()); err != nil {
		t.Fatalf("Tick = %v, want nil when the lease is lost", err)
	}
	if rt.callCount() != 0 || len(rt.list()) != 0 {
		t.Fatalf("controller acted after losing the lease: %v", rt.calls)
	}
	if got := eventActions(sink); got != "replica_pull" {
		t.Fatalf("events = %s, want only the pull start", got)
	}
	if c.Status().Leading {
		t.Fatal("controller still reports leading")
	}
	if st := c.pullState(pullKey{AgentID: "h1", Image: "nginx"}); st.Count != 0 {
		t.Fatalf("a lost lease was recorded as a pull failure: %+v", st)
	}
}

func TestPlanSkipsHostsWhosePullIsBlocked(t *testing.T) {
	hosts := hostsOf("h1", "h2")
	blocked := hosts["h1"]
	blocked.PullBlocked = true
	hosts["h1"] = blocked
	acts := Plan(Input{
		Group: GroupState{Name: "web", Namespace: "shop", Desired: 1, Generation: 1, HostIDs: []string{"h1", "h2"}, Strategy: "spread", MaxUnavailable: 1},
		Hosts: hosts, Now: t0,
	})
	if len(acts) != 1 || acts[0].Kind != ActionCreate || acts[0].AgentID != "h2" {
		t.Fatalf("actions = %+v, want one create on h2", acts)
	}
	blocked2 := hosts["h2"]
	blocked2.PullBlocked = true
	hosts["h2"] = blocked2
	if acts := Plan(Input{
		Group: GroupState{Name: "web", Namespace: "shop", Desired: 1, Generation: 1, HostIDs: []string{"h1", "h2"}, Strategy: "spread", MaxUnavailable: 1},
		Hosts: hosts, Now: t0,
	}); len(acts) != 0 {
		t.Fatalf("actions = %+v with every host blocked, want none", acts)
	}
}

func TestHostsFromFleetReadsPullCapability(t *testing.T) {
	mk := func(caps map[string]protocol.Capability) Host {
		fleet := workloads.Fleet{Hosts: []workloads.Host{{ID: "h", LastReport: t0, HostInfo: &protocol.HostInfo{Capabilities: caps}}}}
		return HostsFromFleet(fleet, t0)["h"]
	}
	if !mk(map[string]protocol.Capability{protocol.CapImagePull: {Supported: true}}).CanPull {
		t.Fatal("supported image.pull not read")
	}
	if mk(map[string]protocol.Capability{protocol.CapImagePull: {Supported: false, Reason: "x"}}).CanPull {
		t.Fatal("unsupported image.pull read as supported")
	}
	if mk(map[string]protocol.Capability{}).CanPull {
		t.Fatal("absent image.pull read as supported")
	}
}
