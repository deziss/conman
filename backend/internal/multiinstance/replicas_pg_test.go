package multiinstance

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"conman-backend/internal/lease"
	"conman-backend/internal/models"
	"conman-backend/internal/replicas"
	"conman-backend/internal/workloads"
	"conman-backend/pkg/protocol"

	"gorm.io/gorm"
)

// fakeHost is one agent's container table, shared by every controller instance
// through the fleet and the AgentClient wrappers below.
type fakeHost struct {
	mu         sync.Mutex
	containers map[string]protocol.Container
	nextID     int
	calls      []string // "holder:verb"
}

func newFakeHost() *fakeHost {
	return &fakeHost{containers: map[string]protocol.Container{}}
}

func (h *fakeHost) record(holder, verb string) {
	h.calls = append(h.calls, holder+":"+verb)
}

func (h *fakeHost) callsBy(holder string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	prefix := holder + ":"
	for _, c := range h.calls {
		if len(c) >= len(prefix) && c[:len(prefix)] == prefix {
			n++
		}
	}
	return n
}

func (h *fakeHost) list() []protocol.Container {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]protocol.Container, 0, len(h.containers))
	for _, c := range h.containers {
		out = append(out, c)
	}
	return out
}

func (h *fakeHost) kill(id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.containers, id)
}

// hostClient is the AgentClient one controller instance sees. Each call is
// attributed to the instance's holder id, so the test can tell who acted.
type hostClient struct {
	host   *fakeHost
	holder string
}

func (c hostClient) CreateContainer(_ context.Context, _ string, spec replicas.ContainerSpec) (string, error) {
	c.host.mu.Lock()
	defer c.host.mu.Unlock()
	c.host.record(c.holder, "create")
	c.host.nextID++
	id := fmt.Sprintf("ctr-%d", c.host.nextID)
	c.host.containers[id] = protocol.Container{ID: id, Name: spec.Name, State: "created", Labels: spec.Config.Labels}
	return id, nil
}

func (c hostClient) StartContainer(_ context.Context, _ string, id string) error {
	c.host.mu.Lock()
	defer c.host.mu.Unlock()
	c.host.record(c.holder, "start")
	ct, ok := c.host.containers[id]
	if !ok {
		return errors.New("no such container")
	}
	ct.State = "running"
	c.host.containers[id] = ct
	return nil
}

func (c hostClient) HasImage(context.Context, string, string) (bool, error) { return true, nil }
func (c hostClient) Pull(context.Context, string, string) error             { return nil }
func (c hostClient) Refresh(context.Context, string) error                  { return nil }

func (c hostClient) RemoveContainer(_ context.Context, _ string, id string) error {
	c.host.mu.Lock()
	defer c.host.mu.Unlock()
	c.host.record(c.holder, "remove")
	delete(c.host.containers, id)
	return nil
}

// stealingClient runs the real start, then hands the lease to another instance
// before returning, as a slow agent call that outlives the TTL would allow.
type stealingClient struct {
	hostClient
	once  sync.Once
	steal func()
}

func (c *stealingClient) StartContainer(ctx context.Context, agentID, id string) error {
	err := c.hostClient.StartContainer(ctx, agentID, id)
	c.once.Do(c.steal)
	return err
}

// clockOffset lets a test make one instance's clock run ahead, so the lease
// it sees as expired is expired for it without sleeping for the 30s TTL.
type clockOffset struct{ ns atomic.Int64 }

func (o *clockOffset) now() time.Time {
	return time.Now().Add(time.Duration(o.ns.Load()))
}

func (o *clockOffset) set(d time.Duration) { o.ns.Store(int64(d)) }

// instance is one backend process: its own DB pool, lease handle and controller.
type instance struct {
	holder string
	db     *gorm.DB
	lease  *lease.Lease
	clock  *clockOffset
	ctl    *replicas.Controller
	client hostClient
}

func newInstance(t *testing.T, schema, holder string, host *fakeHost, fleet workloads.FleetSource) *instance {
	t.Helper()
	db := openPGInstance(t, schema)
	clk := &clockOffset{}
	l := lease.New(db)
	l.Now = clk.now
	client := hostClient{host: host, holder: holder}
	ctl := replicas.NewController(replicas.ListGroups(db), fleet, client, nil, l, holder)
	ctl.Now = clk.now
	return &instance{holder: holder, db: db, lease: l, clock: clk, ctl: ctl, client: client}
}

func seedPGGroup(t *testing.T, db *gorm.DB, desired int) {
	t.Helper()
	g := models.ReplicaGroup{
		Name: "web", Namespace: "shop", Desired: desired, Generation: 1,
		Template:  models.ReplicaTemplate{Image: "nginx", Labels: map[string]string{}, RestartPolicy: "unless-stopped"},
		Placement: models.ReplicaPlacement{HostIDs: []string{"h1"}, Strategy: "spread"},
		Update:    models.ReplicaUpdate{MaxUnavailable: 1},
	}
	if err := db.Create(&g).Error; err != nil {
		t.Fatal(err)
	}
}

func fleetFromHost(host *fakeHost) workloads.FleetSource {
	return workloads.FuncFleet(func(context.Context) (workloads.Fleet, error) {
		return workloads.Fleet{
			AsOf: time.Now(),
			Hosts: []workloads.Host{{
				ID: "h1", Name: "h1", RuntimeType: "docker", LastReport: time.Now(),
				HostInfo:   &protocol.HostInfo{Capabilities: map[string]protocol.Capability{protocol.CapContainerCreate: {Supported: true, Via: "native"}}},
				Containers: host.list(),
			}},
		}, nil
	})
}

func runningCount(host *fakeHost) int {
	n := 0
	for _, c := range host.list() {
		if c.State == "running" {
			n++
		}
	}
	return n
}

// TestPGReplicaControllerLeadershipAcrossInstances: two controllers on separate
// pools tick concurrently. Only the lease holder acts. When the leader stops
// without releasing (crash), the standby takes over after expiry and repairs
// the group. The old leader, resumed, makes no calls.
func TestPGReplicaControllerLeadershipAcrossInstances(t *testing.T) {
	schema := newPGSchema(t)
	host := newFakeHost()
	fleet := fleetFromHost(host)
	a := newInstance(t, schema, "ctl-a", host, fleet)
	b := newInstance(t, schema, "ctl-b", host, fleet)
	seedPGGroup(t, a.db, 3)

	// Phase 1: both tick concurrently for a while.
	stopA := make(chan struct{})
	stopB := make(chan struct{})
	var wg sync.WaitGroup
	for _, inst := range []*instance{a, b} {
		stop := stopA
		if inst == b {
			stop = stopB
		}
		wg.Add(1)
		go func(inst *instance, stop <-chan struct{}) {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				if err := inst.ctl.Tick(context.Background()); err != nil {
					t.Errorf("%s tick: %v", inst.holder, err)
				}
				time.Sleep(20 * time.Millisecond)
			}
		}(inst, stop)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && runningCount(host) < 3 {
		time.Sleep(20 * time.Millisecond)
	}
	// Let the group settle with the leader idle before we look at call counts.
	time.Sleep(200 * time.Millisecond)

	leader, standby := a, b
	if b.ctl.Status().Leading {
		leader, standby = b, a
	}
	if a.ctl.Status().Leading == b.ctl.Status().Leading {
		t.Fatalf("leading flags a=%v b=%v, want exactly one leader", a.ctl.Status().Leading, b.ctl.Status().Leading)
	}
	if n := host.callsBy(standby.holder); n != 0 {
		t.Fatalf("standby %s made %d agent calls while %s led", standby.holder, n, leader.holder)
	}
	if n := host.callsBy(leader.holder); n == 0 {
		t.Fatalf("leader %s made no agent calls; group never converged", leader.holder)
	}
	if got := runningCount(host); got != 3 {
		t.Fatalf("running replicas = %d, want 3", got)
	}
	_, oldToken, _, err := a.lease.Holder(replicas.LeaseName)
	if err != nil {
		t.Fatal(err)
	}

	// Phase 2: the leader crashes (no Release). Its ticks stop.
	close(stopA)
	close(stopB)
	wg.Wait()
	// The leader is no longer ticking. Its lease row still has the expiry it
	// last wrote. The standby's clock runs past that expiry, so for the standby
	// the lease is expired without waiting out the 30s TTL.
	host.kill(firstRunningID(t, host))
	standby.clock.set(replicas.LeaseTTL + 5*time.Second)

	if err := standby.ctl.Tick(context.Background()); err != nil {
		t.Fatalf("standby takeover tick: %v", err)
	}
	if !standby.ctl.Status().Leading {
		t.Fatal("standby did not take over the expired lease")
	}
	holder, newToken, live, err := standby.lease.Holder(replicas.LeaseName)
	if err != nil {
		t.Fatal(err)
	}
	if holder != standby.holder || newToken != oldToken+1 || !live {
		t.Fatalf("after takeover holder=%q token=%d live=%v, want %q token=%d live", holder, newToken, live, standby.holder, oldToken+1)
	}
	if err := standby.ctl.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := runningCount(host); got != 3 {
		t.Fatalf("after standby repair running = %d, want 3", got)
	}
	if n := host.callsBy(standby.holder); n == 0 {
		t.Fatal("standby made no calls to repair the group")
	}

	// Phase 3: the old leader resumes with its stale token. It must make no calls.
	before := host.callsBy(leader.holder)
	host.kill(firstRunningID(t, host)) // give the old leader something to "fix"
	if err := leader.ctl.Tick(context.Background()); err != nil {
		t.Fatalf("resumed leader tick: %v", err)
	}
	if leader.ctl.Status().Leading {
		t.Fatal("resumed old leader still reports leading")
	}
	if after := host.callsBy(leader.holder); after != before {
		t.Fatalf("resumed old leader made %d agent calls after takeover", after-before)
	}
	if err := leader.lease.Renew(replicas.LeaseName, leader.holder, oldToken, replicas.LeaseTTL); !errors.Is(err, lease.ErrNotHeld) {
		t.Fatalf("old token renew err = %v, want ErrNotHeld", err)
	}
}

// TestPGReplicaControllerStaleLeaderFencedMidPass: the lease is taken by another
// instance while the leader is between two actions. The leader must stop at
// the next fence and not create the rest of the replicas.
func TestPGReplicaControllerStaleLeaderFencedMidPass(t *testing.T) {
	schema := newPGSchema(t)
	host := newFakeHost()
	fleet := fleetFromHost(host)
	leaderDB := openPGInstance(t, schema)
	seedPGGroup(t, leaderDB, 3)

	standbyDB := openPGInstance(t, schema)
	standbyClock := &clockOffset{}
	standbyLease := lease.New(standbyDB)
	standbyLease.Now = standbyClock.now

	clk := &clockOffset{}
	l := lease.New(leaderDB)
	l.Now = clk.now
	client := &stealingClient{hostClient: hostClient{host: host, holder: "ctl-a"}}
	ctl := replicas.NewController(replicas.ListGroups(leaderDB), fleet, client, nil, l, "ctl-a")
	ctl.Now = clk.now
	client.steal = func() {
		// Another instance takes the lease while the leader's start is in flight.
		standbyClock.set(replicas.LeaseTTL + 5*time.Second)
		if _, ok, err := standbyLease.Acquire(replicas.LeaseName, "ctl-b", replicas.LeaseTTL); err != nil || !ok {
			t.Errorf("standby takeover: ok=%v err=%v", ok, err)
		}
	}

	if err := ctl.Tick(context.Background()); err != nil {
		t.Fatalf("Tick returned %v, want nil on lease loss", err)
	}
	if n := host.callsBy("ctl-a"); n != 2 {
		t.Fatalf("leader calls = %d (%v), want 2 (create+start of the first replica)", n, host.calls)
	}
	if got := len(host.list()); got != 1 {
		t.Fatalf("containers after fenced pass = %d, want 1", got)
	}
	if ctl.Status().Leading {
		t.Fatal("fenced leader still reports leading")
	}
}

func firstRunningID(t *testing.T, host *fakeHost) string {
	t.Helper()
	for _, c := range host.list() {
		if c.State == "running" {
			return c.ID
		}
	}
	t.Fatal("no running container to act on")
	return ""
}
