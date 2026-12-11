package runtime

import (
	"context"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	containerd "github.com/containerd/containerd/v2/client"
	"github.com/containerd/containerd/v2/pkg/namespaces"
	"github.com/containerd/containerd/v2/pkg/oci"
)

// Integration tests run only with RUN_INTEGRATION_TESTS=1 and a containerd
// socket in CONTAINERD_TEST_SOCKET. Everything happens in the conman-test
// namespace, which the test creates and removes; the moby namespace is never
// touched. The fixture container is created with the containerd client
// directly, because container create is not part of the provider yet.
//
// CONMAN_AGENT_BIN (default /usr/local/bin/conman-agent) is the agent binary
// used as the log driver. Without it the logs step is skipped.

const integrationNS = "conman-test"

func integrationSocket(t *testing.T) string {
	t.Helper()
	if os.Getenv("RUN_INTEGRATION_TESTS") != "1" {
		t.Skip("set RUN_INTEGRATION_TESTS=1 and CONTAINERD_TEST_SOCKET to run")
	}
	sock := os.Getenv("CONTAINERD_TEST_SOCKET")
	if sock == "" {
		t.Skip("CONTAINERD_TEST_SOCKET not set")
	}
	return sock
}

func TestContainerdLifecycleIntegration(t *testing.T) {
	sock := integrationSocket(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	logDir := t.TempDir()
	fifoDir := t.TempDir()
	const id = "conman-it-busybox"

	client, err := containerd.New(sock)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer client.Close()
	nctx := namespaces.WithNamespace(ctx, integrationNS)

	// Always clean up the fixture container, even when a step fails.
	t.Cleanup(func() {
		cctx := namespaces.WithNamespace(context.Background(), integrationNS)
		if ctr, err := client.LoadContainer(cctx, id); err == nil {
			if task, err := ctr.Task(cctx, nil); err == nil {
				_ = task.Kill(cctx, 9)
				_, _ = task.Delete(cctx, containerd.WithProcessKill)
			}
			_ = ctr.Delete(cctx, containerd.WithSnapshotCleanup)
		}
	})

	img, err := client.Pull(nctx, "docker.io/library/busybox:latest", containerd.WithPullUnpack)
	if err != nil {
		t.Skipf("cannot pull busybox (no network?): %v", err)
	}

	labels := map[string]string{labelNerdctlName: "it-busybox"}
	if bin := os.Getenv("CONMAN_AGENT_BIN"); bin == "" {
		if _, err := os.Stat("/usr/local/bin/conman-agent"); err == nil {
			labels[labelConmanLogURI] = conmanLogURI("/usr/local/bin/conman-agent", logDir)
		}
	} else {
		labels[labelConmanLogURI] = conmanLogURI(bin, logDir)
	}
	_, err = client.NewContainer(nctx, id,
		containerd.WithNewSnapshot(id+"-snap", img),
		containerd.WithNewSpec(oci.WithImageConfig(img),
			oci.WithProcessArgs("sh", "-c", "echo conman-hello; sleep 300")),
		containerd.WithContainerLabels(labels),
	)
	if err != nil {
		t.Fatalf("create fixture: %v", err)
	}

	p, err := NewContainerdProvider(ContainerdOptions{
		SocketPath: sock,
		Namespaces: []string{integrationNS},
		FIFODir:    fifoDir,
		LogDir:     logDir,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()

	// start
	if err := p.ContainerStart(ctx, id); err != nil {
		t.Fatalf("start: %v", err)
	}
	ctrs, err := p.ListContainers(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, c := range ctrs {
		if c.ID == id {
			found = true
			if c.State != "running" || c.Namespace != integrationNS {
				t.Fatalf("listed container = %+v", c)
			}
		}
	}
	if !found {
		t.Fatal("fixture not in ListContainers")
	}

	// logs (needs the conman log driver binary)
	if labels[labelConmanLogURI] != "" {
		deadline := time.Now().Add(20 * time.Second)
		var got string
		for time.Now().Before(deadline) {
			ls, err := p.ContainerLogs(ctx, id, LogsOptions{Tail: "all"})
			if err == nil {
				for {
					line, err := ls.Next()
					if err != nil {
						break
					}
					got += line.Msg
				}
				_ = ls.Close()
			}
			if strings.Contains(got, "conman-hello") {
				break
			}
			time.Sleep(300 * time.Millisecond)
		}
		if !strings.Contains(got, "conman-hello") {
			t.Fatalf("logs did not contain fixture output, got %q", got)
		}
	}

	// exec
	res, err := p.ExecOnce(ctx, id, []string{"sh", "-c", "echo exec-ok"})
	if err != nil {
		t.Fatalf("exec: %v", err)
	}
	if res.ExitCode != 0 || !strings.Contains(string(res.Stdout), "exec-ok") {
		t.Fatalf("exec result = %+v", res)
	}

	// stats
	m, err := p.ContainerStats(ctx, id)
	if err != nil {
		t.Fatalf("stats: %v", err)
	}
	if m.MemoryUsage == 0 {
		t.Fatalf("stats reported zero memory: %+v", m)
	}

	// stop, then remove
	timeout := 2
	if err := p.ContainerStop(ctx, id, &timeout); err != nil {
		t.Fatalf("stop: %v", err)
	}
	inspected, err := p.InspectContainer(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if inspected.State == "running" {
		t.Fatalf("still running after stop")
	}
	if err := p.RemoveContainer(ctx, id, false); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if _, err := p.InspectContainer(ctx, id); err == nil {
		t.Fatal("container still present after remove")
	}
}

// conmanLogURI builds the binary:// log driver URI containerd runs.
func conmanLogURI(bin, dir string) string {
	u := url.URL{Scheme: "binary", Path: bin, RawQuery: url.Values{"log-driver": {dir}}.Encode()}
	return u.String()
}
