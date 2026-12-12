package runtime

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"conman-agent/pkg/protocol"
)

// Kubernetes integration test: runs only with RUN_K8S_INTEGRATION_TESTS=1 and
// K8S_TEST_SOCKET pointing at the containerd socket of a real Kubernetes node
// (CI installs k3s and applies agent/internal/runtime/testdata/k8s-it.yaml).
// Everything the test reads or changes is in the conman-it namespace: the
// provider lists containers of every namespace, but assertions and actions
// only touch pods whose io.kubernetes.pod.namespace is conman-it. kube-system
// is never touched.

const (
	k8sTestNamespace  = "conman-it"
	k8sContainerdNS   = "k8s.io"
	k8sTestContainer  = "tick" // container name in testdata/k8s-it.yaml
	k8sTestLine       = "conman-it tick"
	k8sSandboxKindKey = "io.cri-containerd.kind"
)

func k8sIntegrationSocket(t *testing.T) string {
	t.Helper()
	if os.Getenv("RUN_K8S_INTEGRATION_TESTS") != "1" {
		t.Skip("set RUN_K8S_INTEGRATION_TESTS=1 and K8S_TEST_SOCKET to run")
	}
	sock := os.Getenv("K8S_TEST_SOCKET")
	if sock == "" {
		t.Skip("K8S_TEST_SOCKET not set")
	}
	return sock
}

// k8sTestAppContainers returns the app containers (not sandboxes) of the
// conman-it deployment, in every state.
func k8sTestAppContainers(ctx context.Context, p *ContainerdProvider) ([]protocol.Container, error) {
	all, err := p.ListContainers(ctx, true)
	if err != nil {
		return nil, err
	}
	var out []protocol.Container
	for _, c := range all {
		if c.Labels["io.kubernetes.pod.namespace"] == k8sTestNamespace {
			out = append(out, c)
		}
	}
	return out, nil
}

// k8sRunningApps returns the running app containers of the conman-it pods.
func k8sRunningApps(ctx context.Context, p *ContainerdProvider) ([]protocol.Container, error) {
	all, err := k8sTestAppContainers(ctx, p)
	if err != nil {
		return nil, err
	}
	var out []protocol.Container
	for _, c := range all {
		if c.State == "running" {
			out = append(out, c)
		}
	}
	return out, nil
}

// k8sPollUntil calls cond every 500ms until it returns true or the timeout
// passes. It reports whether cond became true.
func k8sPollUntil(timeout time.Duration, cond func() bool) bool {
	deadline := time.Now().Add(timeout)
	for {
		if cond() {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(500 * time.Millisecond)
	}
}

func TestK8sContainerdIntegration(t *testing.T) {
	sock := k8sIntegrationSocket(t)
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	defer cancel()

	// Same options the agent builds from its config: namespace k8s.io, the
	// default K8S_PROTECTED_NAMESPACES (kube-system) and K8S_CONTAINER_OPS=ops.
	p, err := NewContainerdProvider(ContainerdOptions{
		SocketPath:          sock,
		Namespaces:          []string{k8sContainerdNS},
		FIFODir:             t.TempDir(),
		LogDir:              t.TempDir(),
		K8sOps:              K8sOpsOps,
		ProtectedNamespaces: []string{"kube-system"},
	})
	if err != nil {
		t.Fatalf("provider: %v", err)
	}
	defer p.Close()

	// The CI step already waits for rollout; this only covers the window in
	// which the containerd view lags the API server.
	var apps []protocol.Container
	if !k8sPollUntil(90*time.Second, func() bool {
		running, err := k8sRunningApps(ctx, p)
		if err != nil {
			t.Logf("list containers: %v", err)
			return false
		}
		apps = running
		return len(running) == 2
	}) {
		t.Fatalf("want 2 running %s containers in %s, got %d", k8sTestContainer, k8sTestNamespace, len(apps))
	}

	t.Run("inventory", func(t *testing.T) {
		podUIDs := map[string]bool{}
		for _, c := range apps {
			if c.Name != k8sTestContainer {
				t.Errorf("container name = %q, want %q (from io.kubernetes.container.name)", c.Name, k8sTestContainer)
			}
			if c.Namespace != k8sContainerdNS {
				t.Errorf("container namespace = %q, want %q", c.Namespace, k8sContainerdNS)
			}
			if c.Labels[k8sSandboxKindKey] == "sandbox" {
				t.Errorf("sandbox %s listed as a container", c.ID)
			}
			podUIDs[c.Labels["io.kubernetes.pod.uid"]] = true
		}
		if len(podUIDs) != 2 {
			t.Errorf("app containers belong to %d pods, want 2", len(podUIDs))
		}

		pods, err := p.ListPods(ctx)
		if err != nil {
			t.Fatalf("ListPods: %v", err)
		}
		var mine []protocol.Pod
		for _, pod := range pods {
			if pod.Namespace == k8sTestNamespace {
				mine = append(mine, pod)
			}
		}
		if len(mine) != 2 {
			t.Fatalf("pods in %s = %d, want 2", k8sTestNamespace, len(mine))
		}
		for _, pod := range mine {
			if pod.Kind != "cri" {
				t.Errorf("pod %s kind = %q, want cri", pod.Name, pod.Kind)
			}
			if pod.Labels["pod-template-hash"] == "" {
				t.Errorf("pod %s sandbox has no pod-template-hash label", pod.Name)
			}
			if len(pod.ContainerIDs) != 1 {
				t.Errorf("pod %s container_ids = %v, want 1", pod.Name, pod.ContainerIDs)
			}
		}
	})

	victim := apps[0]

	t.Run("logs", func(t *testing.T) {
		// Non-follow, last 5 lines.
		ls, err := p.ContainerLogs(ctx, victim.ID, LogsOptions{Tail: "5"})
		if err != nil {
			t.Fatalf("ContainerLogs tail: %v", err)
		}
		var lines []string
		for {
			line, err := ls.Next()
			if err != nil {
				break
			}
			lines = append(lines, line.Msg)
		}
		_ = ls.Close()
		if len(lines) == 0 || len(lines) > 5 {
			t.Fatalf("tail 5 returned %d lines", len(lines))
		}
		for _, l := range lines {
			if !strings.Contains(l, k8sTestLine) {
				t.Errorf("unexpected log line %q", l)
			}
		}

		// Follow for up to 20s: a new tick line must arrive.
		fctx, fcancel := context.WithTimeout(ctx, 20*time.Second)
		defer fcancel()
		fs, err := p.ContainerLogs(fctx, victim.ID, LogsOptions{Follow: true, Tail: "0"})
		if err != nil {
			t.Fatalf("ContainerLogs follow: %v", err)
		}
		defer fs.Close()
		for {
			line, err := fs.Next()
			if err != nil {
				t.Fatalf("follow ended before a tick line: %v", err)
			}
			if strings.Contains(line.Msg, k8sTestLine) {
				return
			}
		}
	})

	t.Run("exec", func(t *testing.T) {
		res, err := p.ExecOnce(ctx, victim.ID, []string{"sh", "-c", "echo hello"})
		if err != nil {
			t.Fatalf("ExecOnce: %v", err)
		}
		if res.ExitCode != 0 || strings.TrimSpace(string(res.Stdout)) != "hello" {
			t.Fatalf("exec result = exit %d stdout %q", res.ExitCode, res.Stdout)
		}
	})

	t.Run("stats", func(t *testing.T) {
		m, err := p.ContainerStats(ctx, victim.ID)
		if err != nil {
			t.Fatalf("ContainerStats: %v", err)
		}
		if m.MemoryUsage == 0 {
			t.Fatalf("ContainerStats reported zero memory: %+v", m)
		}
	})

	t.Run("protected namespace refuses kill", func(t *testing.T) {
		// A provider whose protected list includes conman-it must refuse a
		// kill before it reaches containerd, so the container keeps running.
		guard, err := NewContainerdProvider(ContainerdOptions{
			SocketPath:          sock,
			Namespaces:          []string{k8sContainerdNS},
			FIFODir:             t.TempDir(),
			LogDir:              t.TempDir(),
			ProtectedNamespaces: []string{k8sTestNamespace},
		})
		if err != nil {
			t.Fatalf("guard provider: %v", err)
		}
		defer guard.Close()
		err = guard.ContainerKill(ctx, victim.ID, "SIGKILL")
		if !errors.Is(err, ErrNotSupported) {
			t.Fatalf("kill in protected namespace: err = %v, want ErrNotSupported", err)
		}
		still, err := k8sRunningApps(ctx, p)
		if err != nil {
			t.Fatal(err)
		}
		if len(still) != 2 {
			t.Fatalf("protected kill changed the workload: %d running", len(still))
		}
	})

	t.Run("kill emits exit event and kubelet recreates the container", func(t *testing.T) {
		ectx, ecancel := context.WithCancel(ctx)
		defer ecancel()
		events, _ := p.WatchEvents(ectx)

		if err := p.ContainerKill(ctx, victim.ID, "SIGKILL"); err != nil {
			t.Fatalf("ContainerKill: %v", err)
		}

		gotDie := false
		timeout := time.After(30 * time.Second)
		for !gotDie {
			select {
			case ev, ok := <-events:
				if !ok {
					t.Fatal("event stream closed before a die event")
				}
				if ev.ContainerID == victim.ID && ev.Action == "die" {
					gotDie = true
				}
			case <-timeout:
				t.Fatal("no die event for the killed container within 30s")
			}
		}

		// kubelet restarts the container (restartPolicy Always) as a new
		// container in the same pod.
		var replacement protocol.Container
		if !k8sPollUntil(60*time.Second, func() bool {
			running, err := k8sRunningApps(ctx, p)
			if err != nil {
				return false
			}
			for _, c := range running {
				if c.ID != victim.ID && c.Labels["io.kubernetes.pod.uid"] == victim.Labels["io.kubernetes.pod.uid"] {
					replacement = c
					return true
				}
			}
			return false
		}) {
			t.Fatal("kubelet did not re-create the killed container within 60s")
		}
		if replacement.Name != k8sTestContainer {
			t.Errorf("replacement name = %q, want %q", replacement.Name, k8sTestContainer)
		}
	})
}
