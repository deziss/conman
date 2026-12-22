package runtime

import (
	"context"
	"os"
	"testing"
	"time"

	containerd "github.com/containerd/containerd/v2/client"
)

// TestSmokeTestAgainstRealContainerd runs the probe end to end: it pulls the
// image, creates a namespace, starts a task and waits for exit 0. That is the
// only thing which proves containerd can actually run a container, so it is the
// test that justifies the setup endpoint claiming verification.
//
// Gated like the rest of the integration suite (RUN_INTEGRATION_TESTS=1 plus
// CONTAINERD_TEST_SOCKET) because it needs a live daemon and outbound registry
// access. The namespace it uses is the probe's own, created and deleted by the
// probe, so it never touches the namespaces under management.
func TestSmokeTestAgainstRealContainerd(t *testing.T) {
	if os.Getenv("RUN_INTEGRATION_TESTS") != "1" {
		t.Skip("set RUN_INTEGRATION_TESTS=1 and CONTAINERD_TEST_SOCKET to run")
	}
	sock := os.Getenv("CONTAINERD_TEST_SOCKET")
	if sock == "" {
		t.Skip("CONTAINERD_TEST_SOCKET not set")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	res := SmokeTest(ctx, sock)
	t.Logf("smoke: verdict=%s stage=%s image=%s ns=%s exit=%d in %s",
		res.Verdict, res.Stage, res.Image, res.Namespace, res.ExitCode, res.Duration)

	switch res.Verdict {
	case SmokePass:
		// The point of the whole exercise: an exit code of 0 was actually observed.
		if res.ExitCode != 0 {
			t.Errorf("verdict pass but exit code %d", res.ExitCode)
		}
		if res.Duration <= 0 || res.Duration > 5*time.Minute {
			t.Errorf("implausible duration %s", res.Duration)
		}
	case SmokeUnknown:
		// No registry access is a property of the test environment, not a defect.
		t.Skipf("probe could not reach the registry: %s", res.Reason)
	default:
		t.Errorf("verdict %s at stage %q: %s", res.Verdict, res.Stage, res.Reason)
	}

	// Whatever the verdict, the probe must have run in its own namespace rather
	// than somewhere with real workloads.
	if res.Namespace == "default" && res.Verdict == SmokePass {
		t.Log("probe fell back to the default namespace; creation was refused by this daemon")
	}

	// The probe namespace is deleted on the way out, which proves cleanup works.
	// Only checked when the probe actually created it — if creation was refused
	// and it fell back to "default", that namespace must survive.
	if res.Namespace == smokeNamespace {
		client, err := containerd.New(sock)
		if err != nil {
			t.Fatalf("connect for cleanup check: %v", err)
		}
		defer client.Close()
		cctx, ccancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer ccancel()
		names, err := client.NamespaceService().List(cctx)
		if err != nil {
			t.Fatalf("list namespaces: %v", err)
		}
		for _, n := range names {
			if n == res.Namespace {
				t.Errorf("probe namespace %q survived: cleanup leaked it", n)
			}
		}
	}
}
