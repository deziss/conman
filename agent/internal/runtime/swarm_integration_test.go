package runtime

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"conman-agent/pkg/protocol"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/api/types/swarm"
	"github.com/docker/docker/client"
)

// Integration tests for the Swarm provider against a real single-node Swarm
// manager. They run only when RUN_SWARM_INTEGRATION_TESTS=1, which the CI
// `swarm-integration` job sets after `docker swarm init` on the runner. Never
// run them on a developer's own daemon: they create and remove services.
//
// Everything created here is named with swarmITPrefix and labelled with the
// swarmITStack stack namespace, so a stray run can be found and removed with
// `docker service ls --filter label=com.docker.stack.namespace=conman-it`.

const (
	swarmITPrefix = "conman-it-"
	swarmITStack  = "conman-it"
	swarmITImage  = "busybox:1.36"
	swarmITMarker = "conman-it swarm"
	swarmITWait   = 90 * time.Second
)

// swarmITLogScript prints a marker line once a second, so logs have content
// while the service runs. $(hostname) is the task's container ID.
const swarmITLogScript = `while true; do echo conman-it swarm $(hostname); sleep 1; done`

func swarmITSocket() string {
	if s := os.Getenv("SWARM_TEST_SOCKET"); s != "" {
		return s
	}
	return "unix:///var/run/docker.sock"
}

// swarmITClient is a raw Docker SDK client used to create and mutate the
// fixtures. The provider under test is built separately, the way the agent
// builds it.
func swarmITClient(t *testing.T) *client.Client {
	t.Helper()
	cli, err := client.NewClientWithOpts(client.WithHost(swarmITSocket()), client.WithAPIVersionNegotiation())
	if err != nil {
		t.Fatalf("docker SDK client: %v", err)
	}
	t.Cleanup(func() { _ = cli.Close() })
	return cli
}

// swarmITCtx bounds one daemon call. Convergence is polled separately.
func swarmITCtx(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	t.Cleanup(cancel)
	return ctx
}

// swarmITWaitFor polls cond until it reports true or swarmITWait elapses. The
// detail string from the last poll is included in the failure message.
func swarmITWaitFor(t *testing.T, what string, cond func() (bool, string)) {
	t.Helper()
	deadline := time.Now().Add(swarmITWait)
	var detail string
	for {
		var ok bool
		ok, detail = cond()
		if ok {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out after %s waiting for %s: %s", swarmITWait, what, detail)
		}
		time.Sleep(1 * time.Second)
	}
}

// swarmITRemoveStrays deletes services left behind by an earlier run that was
// killed before its cleanup ran.
func swarmITRemoveStrays(t *testing.T, cli *client.Client) {
	t.Helper()
	ctx := swarmITCtx(t)
	services, err := cli.ServiceList(ctx, types.ServiceListOptions{
		Filters: swarmITStackFilter(),
	})
	if err != nil {
		t.Fatalf("list stray services: %v", err)
	}
	for _, s := range services {
		_ = cli.ServiceRemove(ctx, s.ID)
	}
}

func swarmITStackFilter() filters.Args {
	return filters.NewArgs(filters.Arg("label", "com.docker.stack.namespace="+swarmITStack))
}

// swarmITCreate creates one fixture service and removes it in t.Cleanup.
func swarmITCreate(t *testing.T, cli *client.Client, name string, spec swarm.ServiceMode, env []string) string {
	t.Helper()
	ctx := swarmITCtx(t)
	s := swarm.ServiceSpec{
		Annotations: swarm.Annotations{
			Name:   swarmITPrefix + name,
			Labels: map[string]string{"com.docker.stack.namespace": swarmITStack},
		},
		TaskTemplate: swarm.TaskSpec{
			ContainerSpec: &swarm.ContainerSpec{
				Image:   swarmITImage,
				Command: []string{"sh", "-c", swarmITLogScript},
				Env:     env,
			},
		},
		Mode: spec,
	}
	resp, err := cli.ServiceCreate(ctx, s, types.ServiceCreateOptions{})
	if err != nil {
		t.Fatalf("create service %s: %v", name, err)
	}
	id := resp.ID
	t.Cleanup(func() {
		cctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		if err := cli.ServiceRemove(cctx, id); err != nil {
			t.Logf("cleanup: remove service %s: %v", id, err)
		}
	})
	return id
}

func swarmITReplicated(n uint64) swarm.ServiceMode {
	return swarm.ServiceMode{Replicated: &swarm.ReplicatedService{Replicas: &n}}
}

// swarmITFindService returns the provider's view of one service by ID.
func swarmITFindService(t *testing.T, p *DockerProvider, id string) (protocol.SwarmService, bool) {
	t.Helper()
	services, err := p.SwarmServices(swarmITCtx(t))
	if err != nil {
		t.Fatalf("SwarmServices: %v", err)
	}
	for _, s := range services {
		if s.ID == id {
			return s, true
		}
	}
	return protocol.SwarmService{}, false
}

// swarmITRunningTasks returns the tasks that are running and still wanted.
func swarmITRunningTasks(t *testing.T, p *DockerProvider, id string) []protocol.SwarmTask {
	t.Helper()
	tasks, err := p.SwarmServiceTasks(swarmITCtx(t), id)
	if err != nil {
		t.Fatalf("SwarmServiceTasks: %v", err)
	}
	var out []protocol.SwarmTask
	for _, task := range tasks {
		if task.State == string(swarm.TaskStateRunning) && task.DesiredState == string(swarm.TaskStateRunning) {
			out = append(out, task)
		}
	}
	return out
}

// swarmITWaitRunning waits until the service reports running == want and
// desired == want, and returns the running tasks.
func swarmITWaitRunning(t *testing.T, p *DockerProvider, id string, want int) []protocol.SwarmTask {
	t.Helper()
	var tasks []protocol.SwarmTask
	swarmITWaitFor(t, fmt.Sprintf("service %s to run %d tasks", id, want), func() (bool, string) {
		s, ok := swarmITFindService(t, p, id)
		if !ok {
			return false, "service not listed"
		}
		tasks = swarmITRunningTasks(t, p, id)
		withContainer := 0
		for _, task := range tasks {
			if task.ContainerID != "" {
				withContainer++
			}
		}
		detail := fmt.Sprintf("desired=%d running=%d running-tasks=%d with-container=%d",
			s.Desired, s.Running, len(tasks), withContainer)
		return s.Desired == want && s.Running == want && len(tasks) == want && withContainer == want, detail
	})
	return tasks
}

func TestSwarmServicesIntegration(t *testing.T) {
	if os.Getenv("RUN_SWARM_INTEGRATION_TESTS") != "1" {
		t.Skip("Skipping integration test: set RUN_SWARM_INTEGRATION_TESTS=1 to run")
	}

	cli := swarmITClient(t)
	swarmITRemoveStrays(t, cli)

	p, err := NewDockerProvider(swarmITSocket())
	if err != nil {
		t.Fatalf("NewDockerProvider: %v", err)
	}
	t.Cleanup(func() { _ = p.Close() })

	// Fixtures. The replicated service is the one most subtests exercise.
	repl := swarmITCreate(t, cli, "repl", swarmITReplicated(2), []string{"CONMAN_IT_REV=1"})
	global := swarmITCreate(t, cli, "global", swarm.ServiceMode{Global: &swarm.GlobalService{}}, nil)

	t.Run("Capabilities", func(t *testing.T) {
		ctx := swarmITCtx(t)
		capability := p.Capabilities(ctx)[protocol.CapSwarmServices]
		if !capability.Supported {
			t.Fatalf("swarm.services unsupported on this manager: %q", capability.Reason)
		}
		t.Logf("swarm.services supported via %q", capability.Via)

		info, err := p.Info(ctx)
		if err != nil {
			t.Fatalf("Info: %v", err)
		}
		if info.Swarm == nil {
			t.Fatal("Info.Swarm is nil on a swarm manager")
		}
		if info.Swarm.ClusterID == "" {
			t.Fatal("Info.Swarm.ClusterID is empty")
		}
		if !info.Swarm.IsManager {
			t.Fatal("Info.Swarm.IsManager is false on a single-node manager")
		}
		t.Logf("cluster=%s node=%s role=%s", info.Swarm.ClusterID, info.Swarm.NodeID, info.Swarm.Role)
	})

	t.Run("Nodes", func(t *testing.T) {
		// The manager reports the swarm's member list. The backend joins workers
		// to their cluster through it, so the manager's own node must be there,
		// under the node ID the agent also reports in HostInfo.Swarm.
		ctx := swarmITCtx(t)
		info, err := p.Info(ctx)
		if err != nil {
			t.Fatalf("Info: %v", err)
		}
		if info.Swarm == nil || info.Swarm.NodeID == "" {
			t.Fatalf("Info.Swarm = %+v, want a node id", info.Swarm)
		}
		nodes, err := p.SwarmNodes(ctx)
		if err != nil {
			t.Fatalf("SwarmNodes: %v", err)
		}
		if len(nodes) == 0 {
			t.Fatal("SwarmNodes returned no nodes on a manager")
		}
		var self *protocol.SwarmNode
		for i := range nodes {
			if nodes[i].ID == info.Swarm.NodeID {
				self = &nodes[i]
			}
		}
		if self == nil {
			t.Fatalf("manager node %s is not in its own node list %+v", info.Swarm.NodeID, nodes)
		}
		if self.Role != "manager" {
			t.Errorf("own node role = %q, want manager", self.Role)
		}
		if self.State != string(swarm.NodeStateReady) {
			t.Errorf("own node state = %q, want ready", self.State)
		}
		if self.Hostname == "" {
			t.Error("own node has no hostname")
		}
	})

	t.Run("List", func(t *testing.T) {
		replSvc, ok := swarmITFindService(t, p, repl)
		if !ok {
			t.Fatalf("replicated service %s not listed", repl)
		}
		if replSvc.Mode != "replicated" {
			t.Errorf("mode = %q, want replicated", replSvc.Mode)
		}
		if replSvc.Desired != 2 {
			t.Errorf("desired = %d, want 2", replSvc.Desired)
		}
		if replSvc.Stack != swarmITStack {
			t.Errorf("stack = %q, want %s", replSvc.Stack, swarmITStack)
		}
		if replSvc.Image != swarmITImage {
			t.Errorf("image = %q, want %s", replSvc.Image, swarmITImage)
		}
		swarmITWaitFor(t, "replicated service to run 2 tasks", func() (bool, string) {
			s, _ := swarmITFindService(t, p, repl)
			return s.Running == 2, fmt.Sprintf("running=%d", s.Running)
		})

		globalSvc, ok := swarmITFindService(t, p, global)
		if !ok {
			t.Fatalf("global service %s not listed", global)
		}
		if globalSvc.Mode != "global" {
			t.Errorf("global service mode = %q, want global", globalSvc.Mode)
		}
		if globalSvc.Stack != swarmITStack {
			t.Errorf("global service stack = %q, want %s", globalSvc.Stack, swarmITStack)
		}
	})

	t.Run("Tasks", func(t *testing.T) {
		tasks := swarmITWaitRunning(t, p, repl, 2)
		slots := map[int]bool{}
		for _, task := range tasks {
			if task.Slot <= 0 {
				t.Errorf("task %s has slot %d", task.ID, task.Slot)
			}
			if task.ContainerID == "" {
				t.Errorf("task %s has no container ID", task.ID)
			}
			slots[task.Slot] = true
		}
		if !slots[1] || !slots[2] {
			t.Errorf("slots = %v, want 1 and 2", slots)
		}
	})

	t.Run("ScaleUp", func(t *testing.T) {
		if err := p.ScaleSwarmService(swarmITCtx(t), repl, 3); err != nil {
			t.Fatalf("scale to 3: %v", err)
		}
		swarmITWaitRunning(t, p, repl, 3)
	})

	t.Run("ScaleGlobalRejected", func(t *testing.T) {
		err := p.ScaleSwarmService(swarmITCtx(t), global, 2)
		if !errors.Is(err, ErrSwarmNotReplicated) {
			t.Fatalf("scale global: got %v, want ErrSwarmNotReplicated", err)
		}
	})

	t.Run("ScaleConcurrent", func(t *testing.T) {
		// Two writers race on the same service. The retry loop must absorb any
		// out-of-sequence rejection, so both calls succeed.
		var wg sync.WaitGroup
		errs := make([]error, 2)
		for i, n := range []int{2, 3} {
			wg.Add(1)
			go func(i, n int) {
				defer wg.Done()
				errs[i] = p.ScaleSwarmService(context.Background(), repl, n)
			}(i, n)
		}
		wg.Wait()
		for i, err := range errs {
			if err != nil {
				t.Errorf("concurrent scale %d: %v", i, err)
			}
		}
		// Whichever write landed last wins; wait for the service to settle on it.
		swarmITWaitFor(t, "desired to settle on 2 or 3", func() (bool, string) {
			s, _ := swarmITFindService(t, p, repl)
			return s.Desired == 2 || s.Desired == 3, fmt.Sprintf("desired=%d", s.Desired)
		})
		if err := p.ScaleSwarmService(swarmITCtx(t), repl, 2); err != nil {
			t.Fatalf("scale back to 2: %v", err)
		}
		swarmITWaitRunning(t, p, repl, 2)
	})

	t.Run("StaleVersionIsConflict", func(t *testing.T) {
		// The retry loop only helps if the daemon's rejection is recognised as a
		// conflict. Bump the version under a stale one and check the classifier.
		ctx := swarmITCtx(t)
		svc, _, err := cli.ServiceInspectWithRaw(ctx, repl, types.ServiceInspectOptions{})
		if err != nil {
			t.Fatalf("inspect: %v", err)
		}
		if _, err := cli.ServiceUpdate(ctx, repl, svc.Version, svc.Spec, types.ServiceUpdateOptions{}); err != nil {
			t.Fatalf("fresh update: %v", err)
		}
		_, err = cli.ServiceUpdate(ctx, repl, svc.Version, svc.Spec, types.ServiceUpdateOptions{})
		if err == nil {
			t.Fatal("update with a stale version succeeded; expected the daemon to reject it")
		}
		if !isSwarmVersionConflict(err) {
			t.Fatalf("stale-version rejection not classified as conflict: %v", err)
		}
		t.Logf("daemon rejected stale version: %v", err)
	})

	t.Run("Restart", func(t *testing.T) {
		before := swarmITWaitRunning(t, p, repl, 2)
		oldIDs := map[string]bool{}
		for _, task := range before {
			oldIDs[task.ID] = true
		}
		if err := p.RestartSwarmService(swarmITCtx(t), repl); err != nil {
			t.Fatalf("restart: %v", err)
		}
		swarmITWaitFor(t, "every task replaced", func() (bool, string) {
			tasks := swarmITRunningTasks(t, p, repl)
			fresh := 0
			for _, task := range tasks {
				if !oldIDs[task.ID] && task.ContainerID != "" {
					fresh++
				}
			}
			s, _ := swarmITFindService(t, p, repl)
			return fresh == 2 && s.Running == 2,
				fmt.Sprintf("fresh-running=%d running=%d desired=%d", fresh, s.Running, s.Desired)
		})
	})

	t.Run("RollbackRestoresPreviousSpec", func(t *testing.T) {
		ctx := swarmITCtx(t)
		// Change the env var so the service has a previous spec to return to.
		svc, _, err := cli.ServiceInspectWithRaw(ctx, repl, types.ServiceInspectOptions{})
		if err != nil {
			t.Fatalf("inspect: %v", err)
		}
		spec := svc.Spec
		spec.TaskTemplate.ContainerSpec.Env = []string{"CONMAN_IT_REV=2"}
		if _, err := cli.ServiceUpdate(ctx, repl, svc.Version, spec, types.ServiceUpdateOptions{}); err != nil {
			t.Fatalf("update env: %v", err)
		}
		swarmITWaitFor(t, "env update to apply", func() (bool, string) {
			cur, _, err := cli.ServiceInspectWithRaw(swarmITCtx(t), repl, types.ServiceInspectOptions{})
			if err != nil {
				return false, err.Error()
			}
			return envValue(cur.Spec.TaskTemplate.ContainerSpec.Env, "CONMAN_IT_REV") == "2",
				fmt.Sprintf("env=%v", cur.Spec.TaskTemplate.ContainerSpec.Env)
		})

		if err := p.RollbackSwarmService(swarmITCtx(t), repl); err != nil {
			t.Fatalf("rollback: %v", err)
		}
		swarmITWaitFor(t, "spec to return to the previous env", func() (bool, string) {
			cur, _, err := cli.ServiceInspectWithRaw(swarmITCtx(t), repl, types.ServiceInspectOptions{})
			if err != nil {
				return false, err.Error()
			}
			got := envValue(cur.Spec.TaskTemplate.ContainerSpec.Env, "CONMAN_IT_REV")
			return got == "1", fmt.Sprintf("CONMAN_IT_REV=%q update_state=%v", got, cur.UpdateStatus)
		})
		swarmITWaitRunning(t, p, repl, 2)
	})

	t.Run("Logs", func(t *testing.T) {
		swarmITWaitRunning(t, p, repl, 2)
		swarmITWaitFor(t, "service logs to contain the marker", func() (bool, string) {
			stream, err := p.SwarmServiceLogs(swarmITCtx(t), repl, LogsOptions{Tail: "all"})
			if err != nil {
				return false, "open logs: " + err.Error()
			}
			defer stream.Close()
			found := false
			for {
				line, err := stream.Next()
				if err != nil {
					if !errors.Is(err, io.EOF) {
						t.Logf("log stream ended: %v", err)
					}
					break
				}
				if strings.Contains(line.Msg, swarmITMarker) {
					found = true
					break
				}
			}
			return found, "no marker line yet"
		})
	})
}

// envValue returns the value of KEY in a KEY=value list, or "" when unset.
func envValue(env []string, key string) string {
	prefix := key + "="
	for _, kv := range env {
		if strings.HasPrefix(kv, prefix) {
			return strings.TrimPrefix(kv, prefix)
		}
	}
	return ""
}
