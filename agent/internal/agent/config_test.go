package agent

import "testing"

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
	if cfg.RuntimeSocketPath != "/run/containerd/containerd.sock" {
		t.Fatalf("RuntimeSocketPath = %q, want /run/containerd/containerd.sock", cfg.RuntimeSocketPath)
	}
	if cfg.ClusterName != "edge-1" {
		t.Fatalf("ClusterName = %q, want edge-1", cfg.ClusterName)
	}
}
