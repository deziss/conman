package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"conman-backend/internal/config"
	"conman-backend/internal/lease"
	"conman-backend/internal/models"
	"conman-backend/internal/replicas"
	"conman-backend/internal/workloads"
	"conman-backend/pkg/protocol"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/client"
	"github.com/glebarez/sqlite"
	"github.com/go-chi/chi/v5"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// TestReplicaControllerE2E runs the replica controller against a real conman
// agent process, which drives the runner's real Docker daemon. Nothing here is
// faked except the fleet's host list, which comes from the agent itself.
//
// The wiring is the production one: NewReplicaAgentClient (the HTTP AgentClient
// that goes through the same SSRF-checked proxy path as the browser),
// replicas.Controller with its lease, and the replica group HTTP handlers for
// scale, restart, pause, resume and delete.
//
// Licence gating is not exercised here: Controller.Entitled is set to true and
// the replica_groups feature check is route-level, covered by the handler unit
// tests in replica_groups_test.go.
//
// The test skips unless RUN_REPLICA_E2E=1. CI job replica-e2e builds the agent,
// starts it in scrape mode on the runner's non-loopback address, and sets
// AGENT_URL and AGENT_TOKEN. Every container it creates is named conman-it-*
// in the conman-it namespace and is removed in t.Cleanup.
const (
	e2eNamespace = "conman-it"
	e2eGroup     = "web"
	e2eHostID    = "replica-e2e-agent"
	e2eImage     = "busybox:1.36"
	e2eNamePfx   = e2eNamespace + "-"
)

func TestReplicaControllerE2E(t *testing.T) {
	if os.Getenv("RUN_REPLICA_E2E") != "1" {
		t.Skip("set RUN_REPLICA_E2E=1 with AGENT_URL and AGENT_TOKEN to drive a real agent and Docker daemon")
	}
	agentURL := strings.TrimRight(os.Getenv("AGENT_URL"), "/")
	token := os.Getenv("AGENT_TOKEN")
	if agentURL == "" || token == "" {
		t.Fatal("AGENT_URL and AGENT_TOKEN are required when RUN_REPLICA_E2E=1")
	}
	parsed, err := url.Parse(agentURL)
	if err != nil || parsed.Hostname() == "" {
		t.Fatalf("AGENT_URL %q is not a URL with a host", agentURL)
	}

	// The backend's SSRF guard refuses loopback, so the agent must listen on a
	// private address. Plain HTTP is allowed only to private hosts and only with
	// the insecure opt-in, which the CI job sets on both sides.
	oldCfg := config.AppConfig
	config.AppConfig = &config.Config{
		AgentToken:             token,
		AgentScrapeAllowlist:   parsed.Hostname(),
		AgentAllowInsecureHTTP: true,
	}
	t.Cleanup(func() { config.AppConfig = oldCfg })

	cli := e2eDocker(t)
	e2eRemoveAll(t, cli)
	t.Cleanup(func() { e2eRemoveAll(t, cli) })

	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&models.ReplicaGroup{}, &models.ControllerLease{}); err != nil {
		t.Fatal(err)
	}

	agents := NewAgentHandler(db, nil, nil, nil)
	t.Cleanup(func() { _ = agents.Close(context.Background()) })
	agents.mu.Lock()
	agents.agents[e2eHostID] = &AgentState{ID: e2eHostID, Name: "replica-e2e", Status: "online", Mode: "scrape", ScrapeURL: agentURL}
	agents.mu.Unlock()

	fleet := e2eAgentFleet(agentURL, token)
	sink := &e2eSink{}
	ctrl := replicas.NewController(replicas.ListGroups(db), fleet, NewReplicaAgentClient(agents), sink, lease.New(db), replicas.NewHolderID())
	ctrl.Entitled = func() bool { return true }

	pass := func(w http.Handler) http.Handler { return w }
	h := NewReplicaGroupHandler(db, agents, fleet, ctrl)
	router := chi.NewRouter()
	h.RegisterRoutes(router,
		func(_, _ string) func(http.Handler) http.Handler { return pass },
		func(string) func(http.Handler) http.Handler { return pass })

	group := models.ReplicaGroup{
		Name: e2eGroup, Namespace: e2eNamespace, Desired: 2, Generation: 1,
		Template: models.ReplicaTemplate{
			Image:         e2eImage,
			Cmd:           []string{"sleep", "3600"},
			Labels:        map[string]string{"app": "replica-e2e"},
			RestartPolicy: "no", // a killed replica stays down until the controller starts it
		},
		Placement: models.ReplicaPlacement{HostIDs: []string{e2eHostID}, Strategy: "spread"},
		Update:    models.ReplicaUpdate{MaxUnavailable: 1},
	}
	if err := db.Create(&group).Error; err != nil {
		t.Fatal(err)
	}
	gid := fmt.Sprint(group.ID)
	c := &e2eCtx{t: t, cli: cli, ctrl: ctrl, sink: sink, router: router, gid: gid, db: db}

	// step runs one subtest and stops the whole test at the first failure, so a
	// broken early step does not produce a cascade of misleading later ones.
	step := func(name string, fn func(t *testing.T)) {
		t.Helper()
		if !t.Run(name, fn) {
			t.FailNow()
		}
	}

	step("1_converge_to_desired", func(t *testing.T) {
		c.until(t, "2 running replicas conman-it-web-0 and -1", 120*time.Second, func() bool {
			return c.runningNames() == "conman-it-web-0,conman-it-web-1"
		})
		for _, r := range c.replicas(t) {
			if r.State != "running" || r.Labels["io.conman.namespace"] != e2eNamespace ||
				r.Labels["io.conman.replicagroup"] != e2eGroup || r.Labels["io.conman.generation"] != "1" {
				t.Fatalf("replica %s: state=%s labels=%v", r.Name, r.State, r.Labels)
			}
		}
		t.Logf("PASS step 1: 2 replicas running with io.conman.* labels (generation 1)")
	})

	step("2_restores_killed_replica", func(t *testing.T) {
		victim := c.byName(t, "conman-it-web-1")
		if err := cli.ContainerKill(context.Background(), victim.ID, "SIGKILL"); err != nil {
			t.Fatalf("kill %s: %v", victim.Name, err)
		}
		// Docker reports the stop asynchronously. Wait for it, or the check below
		// could pass on the still-running container before the kill lands.
		c.waitState(t, victim.ID, "exited", 30*time.Second)
		// The first controller restart waits out the 10s crash backoff.
		c.until(t, "killed replica back to running", 120*time.Second, func() bool {
			return c.runningNames() == "conman-it-web-0,conman-it-web-1"
		})
		if got := c.byName(t, "conman-it-web-1"); got.ID != victim.ID {
			t.Fatalf("controller created a new container %s instead of starting %s", got.ID, victim.ID)
		}
		t.Logf("PASS step 2: killed conman-it-web-1 was started again in place by the controller after its crash backoff")
	})

	step("3_scale_up_then_down", func(t *testing.T) {
		c.call(t, http.MethodPost, "/replica-groups/"+gid+"/scale", `{"replicas":3}`)
		c.until(t, "3 running replicas", 120*time.Second, func() bool {
			return c.runningNames() == "conman-it-web-0,conman-it-web-1,conman-it-web-2"
		})
		t.Logf("PASS step 3a: scaled 2 -> 3, 3 running")

		c.call(t, http.MethodPost, "/replica-groups/"+gid+"/scale", `{"replicas":1}`)
		c.until(t, "only conman-it-web-0 left", 120*time.Second, func() bool {
			return c.allNames() == "conman-it-web-0" && c.runningNames() == "conman-it-web-0"
		})
		t.Logf("PASS step 3b: scaled 3 -> 1, highest indices removed, conman-it-web-0 kept")
	})

	step("4_rolling_restart", func(t *testing.T) {
		before := c.byName(t, "conman-it-web-0").ID
		c.call(t, http.MethodPost, "/replica-groups/"+gid+"/restart", "")
		c.until(t, "one running replica at generation 2", 120*time.Second, func() bool {
			reps := c.replicas(t)
			// max_unavailable is 1: never more than one replica of the group out of service.
			notRunning := 0
			for _, r := range reps {
				if r.State != "running" {
					notRunning++
				}
			}
			if notRunning > 1 {
				t.Fatalf("max_unavailable 1 violated: %d replicas not running", notRunning)
			}
			return len(reps) == 1 && reps[0].State == "running" &&
				reps[0].Labels["io.conman.generation"] == "2" && reps[0].ID != before
		})
		t.Logf("PASS step 4: rolling restart replaced conman-it-web-0 with a generation 2 container; max_unavailable held")
	})

	step("5_pause_holds_then_resume_restores", func(t *testing.T) {
		c.call(t, http.MethodPost, "/replica-groups/"+gid+"/pause", "")
		victim := c.byName(t, "conman-it-web-0")
		if err := cli.ContainerKill(context.Background(), victim.ID, "SIGKILL"); err != nil {
			t.Fatalf("kill while paused: %v", err)
		}
		c.waitState(t, victim.ID, "exited", 30*time.Second)
		events := sink.count()
		for i := 0; i < 2; i++ {
			c.tick(t)
			c.noFailures(t)
		}
		if got := sink.count(); got != events {
			t.Fatalf("paused group produced %d controller events", got-events)
		}
		if after := c.byName(t, "conman-it-web-0"); after.State != "exited" || after.ID != victim.ID || len(c.replicas(t)) != 1 {
			t.Fatalf("paused group changed the killed replica: %+v", after)
		}
		t.Logf("PASS step 5a: paused group made no controller action over 2 ticks with a dead replica")

		c.call(t, http.MethodPost, "/replica-groups/"+gid+"/resume", "")
		c.until(t, "replica running again after resume", 120*time.Second, func() bool {
			return c.runningNames() == "conman-it-web-0"
		})
		t.Logf("PASS step 5b: resume restored the replica")
	})

	step("6_delete_removes_containers", func(t *testing.T) {
		code, body := c.call(t, http.MethodDelete, "/replica-groups/"+gid+"?containers=remove", "")
		if code != http.StatusOK {
			t.Fatalf("delete returned %d: %s", code, body)
		}
		c.noFailures(t)
		if n := len(c.replicas(t)); n != 0 {
			t.Fatalf("after delete with containers=remove, %d conman-it containers remain: %s", n, c.describe())
		}
		// The group row is gone, so further ticks must not recreate anything.
		c.tick(t)
		if n := len(c.replicas(t)); n != 0 {
			t.Fatalf("controller recreated %d replicas after the group was deleted", n)
		}
		t.Logf("PASS step 6: delete with containers=remove left no conman-it containers and the controller did not recreate any")
	})
}

// e2eCtx carries the shared state of the scenario steps.
type e2eCtx struct {
	t      *testing.T
	cli    *client.Client
	ctrl   *replicas.Controller
	sink   *e2eSink
	router http.Handler
	db     *gorm.DB
	gid    string
}

// e2eReplica is one container of the test namespace, as Docker reports it.
type e2eReplica struct {
	ID     string
	Name   string
	State  string
	Labels map[string]string
}

// tick runs one controller pass. Tick errors are lease, group or fleet
// failures, which stop the test.
func (c *e2eCtx) tick(t *testing.T) {
	t.Helper()
	if err := c.ctrl.Tick(context.Background()); err != nil {
		t.Fatalf("controller tick: %v\n%s", err, c.describe())
	}
}

// until ticks the controller until cond holds. It fails at the first action
// the controller reports as failed, and at the timeout, with the container
// state and recent events attached.
func (c *e2eCtx) until(t *testing.T, what string, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		c.tick(t)
		c.noFailures(t)
		if cond() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out after %s waiting for %s\n%s", timeout, what, c.describe())
		}
		time.Sleep(250 * time.Millisecond)
	}
}

func (c *e2eCtx) noFailures(t *testing.T) {
	t.Helper()
	for _, ev := range c.sink.snapshot() {
		if ev.Action == replicas.EventFailed {
			t.Fatalf("controller action failed on %s: %s\n%s", ev.ContainerName, ev.Reason, c.describe())
		}
	}
}

func (c *e2eCtx) call(t *testing.T, method, path, body string) (int, string) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	rec := httptest.NewRecorder()
	c.router.ServeHTTP(rec, req)
	if rec.Code >= 300 {
		t.Fatalf("%s %s: %d %s", method, path, rec.Code, rec.Body.String())
	}
	return rec.Code, rec.Body.String()
}

// replicas lists every container in the test namespace, in any state, by label
// or by name prefix, so a leftover without labels still shows up.
func (c *e2eCtx) replicas(t *testing.T) []e2eReplica {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	list, err := c.cli.ContainerList(ctx, container.ListOptions{All: true})
	if err != nil {
		t.Fatalf("docker list: %v", err)
	}
	var out []e2eReplica
	for _, ct := range list {
		name := ""
		if len(ct.Names) > 0 {
			name = strings.TrimPrefix(ct.Names[0], "/")
		}
		if ct.Labels["io.conman.namespace"] != e2eNamespace && !strings.HasPrefix(name, e2eNamePfx) {
			continue
		}
		out = append(out, e2eReplica{ID: ct.ID, Name: name, State: ct.State, Labels: ct.Labels})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// waitState polls Docker, without ticking the controller, until the container
// with id reaches state. Docker reports stops asynchronously, so a check made
// right after a kill can see the old state.
func (c *e2eCtx) waitState(t *testing.T, id, state string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		for _, r := range c.replicas(t) {
			if r.ID == id && r.State == state {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("container %.12s did not reach state %s within %s\n%s", id, state, timeout, c.describe())
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// runningNames returns the sorted running container names, comma separated.
func (c *e2eCtx) runningNames() string {
	c.t.Helper()
	var names []string
	for _, r := range c.replicas(c.t) {
		if r.State == "running" {
			names = append(names, r.Name)
		}
	}
	return strings.Join(names, ",")
}

// allNames returns every container name in the namespace, in any state.
func (c *e2eCtx) allNames() string {
	c.t.Helper()
	var names []string
	for _, r := range c.replicas(c.t) {
		names = append(names, r.Name)
	}
	return strings.Join(names, ",")
}

func (c *e2eCtx) byName(t *testing.T, name string) e2eReplica {
	t.Helper()
	for _, r := range c.replicas(t) {
		if r.Name == name {
			return r
		}
	}
	t.Fatalf("no container named %s\n%s", name, c.describe())
	return e2eReplica{}
}

// describe is the failure context: containers, then the last controller events.
func (c *e2eCtx) describe() string {
	var b strings.Builder
	b.WriteString("containers:\n")
	for _, r := range c.replicas(c.t) {
		fmt.Fprintf(&b, "  %s state=%s gen=%s idx=%s id=%.12s\n", r.Name, r.State, r.Labels["io.conman.generation"], r.Labels["io.conman.replica"], r.ID)
	}
	evs := c.sink.snapshot()
	if len(evs) > 20 {
		evs = evs[len(evs)-20:]
	}
	b.WriteString("last controller events:\n")
	for _, ev := range evs {
		fmt.Fprintf(&b, "  %s %s %s\n", ev.Action, ev.ContainerName, ev.Reason)
	}
	return b.String()
}

// e2eAgentFleet is the fleet the controller plans from: one host, read from the
// agent's own POST /api/refresh, the same report the backend stores after a
// mutation. It is read over HTTP directly rather than through DBFleet, so the
// test does not depend on the snapshot writer.
func e2eAgentFleet(agentURL, token string) workloads.FleetSource {
	return workloads.FuncFleet(func(ctx context.Context) (workloads.Fleet, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, agentURL+"/api/refresh", http.NoBody)
		if err != nil {
			return workloads.Fleet{}, err
		}
		req.Header.Set("X-Agent-Token", token)
		resp, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
		if err != nil {
			return workloads.Fleet{}, fmt.Errorf("refresh agent: %w", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
			return workloads.Fleet{}, fmt.Errorf("agent refresh returned %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
		}
		var rep protocol.AgentReport
		if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&rep); err != nil {
			return workloads.Fleet{}, fmt.Errorf("decode agent refresh: %w", err)
		}
		if rep.HostInfo == nil {
			return workloads.Fleet{}, fmt.Errorf("agent report has no host_info, so container.create cannot be judged")
		}
		now := time.Now()
		return workloads.Fleet{AsOf: now, Hosts: []workloads.Host{{
			ID: e2eHostID, Name: rep.AgentName, RuntimeType: "docker", LastReport: now,
			HostInfo: rep.HostInfo, Containers: rep.Containers,
		}}}, nil
	})
}

// e2eSink records controller events. It satisfies replicas.EventSink.
type e2eSink struct {
	mu     sync.Mutex
	events []models.RuntimeEvent
}

func (s *e2eSink) Enqueue(ev models.RuntimeEvent) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, ev)
	return true
}

func (s *e2eSink) snapshot() []models.RuntimeEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]models.RuntimeEvent(nil), s.events...)
}

func (s *e2eSink) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.events)
}

// e2eDocker returns a Docker client for the runner's daemon. The test talks to
// Docker directly to kill containers and to verify state, independent of the
// agent under test.
func e2eDocker(t *testing.T) *client.Client {
	t.Helper()
	cli, err := client.NewClientWithOpts(client.FromEnv, client.WithAPIVersionNegotiation())
	if err != nil {
		t.Fatalf("docker client: %v", err)
	}
	t.Cleanup(func() { _ = cli.Close() })
	return cli
}

// e2eRemoveAll force-removes every container in the test namespace. It runs
// before and after the test, so a failed run does not leave replicas behind.
func e2eRemoveAll(t *testing.T, cli *client.Client) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	list, err := cli.ContainerList(ctx, container.ListOptions{All: true})
	if err != nil {
		t.Errorf("cleanup: docker list: %v", err)
		return
	}
	for _, ct := range list {
		name := ""
		if len(ct.Names) > 0 {
			name = strings.TrimPrefix(ct.Names[0], "/")
		}
		if ct.Labels["io.conman.namespace"] != e2eNamespace && !strings.HasPrefix(name, e2eNamePfx) {
			continue
		}
		if err := cli.ContainerRemove(ctx, ct.ID, container.RemoveOptions{Force: true}); err != nil {
			t.Errorf("cleanup: remove %s: %v", name, err)
		}
	}
}
