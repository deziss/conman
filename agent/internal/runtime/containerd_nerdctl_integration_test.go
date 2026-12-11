package runtime

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/containerd/containerd/v2/pkg/namespaces"
	"github.com/docker/docker/api/types/container"
)

// Gated nerdctl paths, same switches as the lifecycle test above: they run only
// with RUN_INTEGRATION_TESTS=1, CONTAINERD_TEST_SOCKET set, and nerdctl on the
// PATH. Everything is confined to the conman-test namespace, which is removed
// afterwards; the moby namespace is never touched.
func TestNerdctlCreateRemoveIntegration(t *testing.T) {
	sock := integrationSocket(t)
	bin, ok := nerdctlOnHost()
	if !ok {
		t.Skip("nerdctl is not installed on this host")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	nctl := newNerdctlCLI(bin, sock, integrationNS)
	t.Cleanup(func() {
		_, _ = nctl.run(context.Background(), "rm", "-f", "conman-nctl-it")
	})

	p, err := NewContainerdProvider(ContainerdOptions{SocketPath: sock, Namespaces: []string{integrationNS}, DataRoot: t.TempDir(), CNIConfDir: t.TempDir()})
	if err != nil {
		t.Fatalf("provider: %v", err)
	}
	defer p.Close()
	nctx := namespaces.WithNamespace(ctx, integrationNS)

	spec := ContainerSpec{
		Name:       "conman-nctl-it",
		Config:     &container.Config{Image: "docker.io/library/busybox:latest", Cmd: []string{"sleep", "60"}},
		HostConfig: &container.HostConfig{NetworkMode: "host"},
	}
	id, err := p.CreateContainer(nctx, spec)
	if err != nil {
		t.Fatalf("create via nerdctl: %v", err)
	}
	if strings.TrimSpace(id) == "" {
		t.Fatal("nerdctl returned no container id")
	}
	if err := p.RemoveContainer(nctx, id, true); err != nil {
		t.Fatalf("remove: %v", err)
	}
}

func TestNerdctlComposeMissingIsUnsupportedIntegration(t *testing.T) {
	integrationSocket(t)
	if _, ok := nerdctlOnHost(); ok {
		t.Skip("nerdctl is installed; the missing-binary path is not exercised")
	}
	c := NewNerdctlComposeRunner(os.Getenv("CONTAINERD_TEST_SOCKET"), integrationNS)
	if _, err := c.Ps(context.Background(), ComposeProject{Dir: t.TempDir()}); err == nil || !strings.Contains(err.Error(), ErrNotSupported.Error()) {
		t.Fatalf("expected ErrNotSupported, got %v", err)
	}
}
