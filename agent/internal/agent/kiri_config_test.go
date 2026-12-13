package agent

import (
	"runtime"
	"strings"
	"testing"
)

// An explicitly selected runtime must never fall back to another engine's
// socket, and on Windows Kiri's only endpoint is its named pipe.
func TestDefaultSocketForKiri(t *testing.T) {
	got := defaultSocketFor("kiri")
	if got == "" {
		t.Fatal("kiri has no default socket")
	}
	if runtime.GOOS == "windows" {
		if got != kiriWindowsNamedPipe {
			t.Fatalf("windows default = %q, want %q", got, kiriWindowsNamedPipe)
		}
		return
	}
	if got != kiriSystemSocket && !strings.HasSuffix(got, kiriUserSocket) {
		t.Fatalf("linux default = %q, want a kiri socket", got)
	}
}

// Detecting Kiri through \\.\pipe\docker_engine would mislabel a Docker Desktop
// host, so the pipe Kiri owns is the only thing discovery may probe.
func TestKiriWindowsEndpointIsNotDockerEngine(t *testing.T) {
	if kiriWindowsPipeName == `\\.\pipe\docker_engine` {
		t.Fatal("kiri must not be identified by the docker_engine pipe")
	}
	if kiriWindowsNamedPipe != "npipe:////./pipe/kiri" {
		t.Fatalf("named pipe form = %q", kiriWindowsNamedPipe)
	}
}
