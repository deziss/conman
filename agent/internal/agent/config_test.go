package agent

import (
	"runtime"
	"testing"
)

// TestLoadConfigContainerdSocketDefault checks RUNTIME_TYPE=containerd with no
// socket dials the standard containerd socket, and CLUSTER_NAME reaches the config.
func TestLoadConfigContainerdSocketDefault(t *testing.T) {
	t.Setenv("RUNTIME_TYPE", "containerd")
	t.Setenv("RUNTIME_SOCKET_PATH", "")
	t.Setenv("AGENT_ID", "agent-test")
	t.Setenv("PUSH_ENABLED", "false")
	t.Setenv("SCRAPE_ENABLED", "false")
	t.Setenv("CLUSTER_NAME", "edge-1")

	cfg, err := LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.RuntimeType != "containerd" {
		t.Fatalf("RuntimeType = %q", cfg.RuntimeType)
	}
	// RUNTIME_TYPE=containerd must dial containerd's own endpoint on every OS,
	// never another engine's socket. The endpoints are pinned as literals (rather
	// than read back from internal/paths) so a wrong default fails here; the
	// Windows one is containerd's named pipe in the npipe URL form its dialer wants.
	want := "/run/containerd/containerd.sock"
	if runtime.GOOS == "windows" {
		want = "npipe:////./pipe/containerd-containerd"
	}
	if cfg.RuntimeSocketPath != want {
		t.Fatalf("RuntimeSocketPath = %q, want %q", cfg.RuntimeSocketPath, want)
	}
	if cfg.ClusterName != "edge-1" {
		t.Fatalf("ClusterName = %q, want edge-1", cfg.ClusterName)
	}
}
