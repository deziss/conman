package agent

import (
	"runtime"
	"strings"
	"testing"

	"conman-agent/internal/paths"
)

// The Docker endpoint is the one engine default that was not platform-aware, so
// a Windows agent reported "docker at unix:///var/run/docker.sock" and then
// couldn't dial it: go-connections answers a unix:// host on Windows with
// "A socket operation encountered a dead network". These tests pin the endpoint
// per OS so the regression can't come back on either platform.

func TestDefaultSocketForDockerIsPlatformEndpoint(t *testing.T) {
	got := defaultSocketFor("docker")
	if runtime.GOOS == "windows" {
		if got != "npipe:////./pipe/docker_engine" {
			t.Fatalf("defaultSocketFor(docker) = %q, want the docker_engine named pipe", got)
		}
		return
	}
	if got != "unix:///var/run/docker.sock" {
		t.Fatalf("defaultSocketFor(docker) = %q, want unix:///var/run/docker.sock", got)
	}
}

// TestDetectRuntimeNeverReturnsUndialableDockerSocket is the contract that
// actually broke: whatever detection finds, the Docker endpoint it hands back
// must be one the Docker client can open on this operating system.
func TestDetectRuntimeNeverReturnsUndialableDockerSocket(t *testing.T) {
	runtimeType, socket := detectRuntime()
	if runtimeType != "docker" {
		t.Skipf("detected %s, nothing to assert about the docker endpoint", runtimeType)
	}
	if runtime.GOOS == "windows" {
		if strings.HasPrefix(socket, "unix://") {
			t.Fatalf("detectRuntime returned %q: a unix socket cannot be dialled on Windows", socket)
		}
		if socket != "npipe:////./pipe/docker_engine" {
			t.Fatalf("detectRuntime = %q, want npipe:////./pipe/docker_engine", socket)
		}
		return
	}
	if !strings.HasPrefix(socket, "unix://") {
		t.Fatalf("detectRuntime = %q, want a unix:// endpoint on %s", socket, runtime.GOOS)
	}
}

// TestLoadConfigDockerSocketDefault mirrors the containerd default test: an
// operator who sets RUNTIME_TYPE=docker and says nothing about the socket must
// get the endpoint that exists on their OS.
func TestLoadConfigDockerSocketDefault(t *testing.T) {
	t.Setenv("RUNTIME_TYPE", "docker")
	t.Setenv("RUNTIME_SOCKET_PATH", "")
	t.Setenv("AGENT_ID", "agent-test")
	t.Setenv("PUSH_ENABLED", "false")
	t.Setenv("SCRAPE_ENABLED", "false")

	cfg, err := LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.RuntimeType != "docker" {
		t.Fatalf("RuntimeType = %q, want docker", cfg.RuntimeType)
	}
	want := "unix:///var/run/docker.sock"
	if runtime.GOOS == "windows" {
		want = "npipe:////./pipe/docker_engine"
	}
	if cfg.RuntimeSocketPath != want {
		t.Fatalf("RuntimeSocketPath = %q, want %q", cfg.RuntimeSocketPath, want)
	}
}

// TestContainerdProbePathIsStatAble guards the shape of the bug rather than the
// answer: a socket used for detection has to be a path the filesystem can open.
// On Windows the dialled endpoint is an npipe:// URL, which os.Stat rejects with
// "syntax is incorrect", so detection could never find a running containerd.
func TestContainerdProbePathIsStatAble(t *testing.T) {
	probe := paths.ContainerdSocketProbePath()
	if strings.Contains(probe, "://") {
		t.Fatalf("ContainerdSocketProbePath() = %q: a URL is not a stat-able path", probe)
	}
	if runtime.GOOS != "windows" && probe != paths.ContainerdSocket() {
		t.Fatalf("on %s the probe path and the endpoint must be the same socket, got %q and %q",
			runtime.GOOS, probe, paths.ContainerdSocket())
	}
	// The endpoint containerd's client dials keeps its scheme.
	if runtime.GOOS == "windows" && paths.ContainerdSocket() != "npipe:////./pipe/containerd-containerd" {
		t.Fatalf("ContainerdSocket() = %q, want the npipe URL the dialer strips", paths.ContainerdSocket())
	}
}

// TestDockerWindowsPipeNameIsNotKirisPipe restates the project rule that only
// Kiri's own pipe may identify Kiri. Docker is allowed to read
// \\.\pipe\docker_engine precisely because Kiri gives that pipe back to Docker
// Desktop, so it must stay Docker's endpoint and must not be Kiri's.
func TestDockerWindowsPipeNameIsNotKirisPipe(t *testing.T) {
	if dockerWindowsPipeName == kiriWindowsPipeName {
		t.Fatal("docker and kiri must not share a pipe name")
	}
	if dockerWindowsNamedPipe == kiriWindowsNamedPipe {
		t.Fatal("docker and kiri must not share a client host")
	}
}
