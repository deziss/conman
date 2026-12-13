package runtime

import (
	"context"
	"runtime"
	"testing"

	"conman-agent/pkg/protocol"
)

func TestNewKiriProviderUsesKiriEndpoint(t *testing.T) {
	// Construction must not dial: an unreachable endpoint still yields a
	// provider, because identity and capabilities are what make it Kiri.
	p, err := NewKiriProvider("")
	if err != nil {
		t.Fatal(err)
	}
	if p.DockerProvider == nil {
		t.Fatal("no docker provider behind the kiri wrapper")
	}
}

func TestKiriHostNormalisation(t *testing.T) {
	if got := kiriHost("/run/kiri/docker.sock"); got != "unix:///run/kiri/docker.sock" {
		t.Fatalf("unix path = %q", got)
	}
	if got := kiriHost("npipe:////./pipe/kiri"); got != "npipe:////./pipe/kiri" {
		t.Fatalf("already prefixed = %q", got)
	}
	if got := kiriHost(`\\.\pipe\kiri`); got != "npipe:////./pipe/kiri" {
		t.Fatalf("raw pipe = %q", got)
	}
	want := kiriDefaultSocket
	if runtime.GOOS == "windows" {
		want = "npipe:////./pipe/kiri"
	} else {
		want = "unix://" + kiriDefaultSocket
	}
	if got := kiriHost(""); got != want {
		t.Fatalf("empty = %q, want %q", got, want)
	}
}

// A Kiri host answers the Docker API exactly like Docker, so the only thing
// distinguishing it is the identity the agent reports and the Swarm capability
// being refused instead of offered.
func TestKiriCapabilitiesRefuseSwarm(t *testing.T) {
	p, err := NewKiriProvider("/run/kiri/docker.sock")
	if err != nil {
		t.Fatal(err)
	}
	caps := p.Capabilities(context.Background())
	if caps[protocol.CapSwarmServices].Supported {
		t.Fatal("kiri must not advertise Swarm services")
	}
	if caps[protocol.CapSwarmServices].Reason == "" {
		t.Fatal("refused capability needs a reason")
	}
	for _, key := range []string{protocol.CapContainerLogs, protocol.CapContainerCreate, protocol.CapNetworkList} {
		if !caps[key].Supported {
			t.Fatalf("%s must stay supported on a Docker-API runtime, got %+v", key, caps[key])
		}
	}
}

func TestNewRuntimeKiri(t *testing.T) {
	rt, err := NewRuntime(RuntimeConfig{Type: RuntimeKiri, SocketPath: "/run/kiri/docker.sock"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := rt.(*KiriProvider); !ok {
		t.Fatalf("NewRuntime(kiri) = %T, want *KiriProvider", rt)
	}
}
