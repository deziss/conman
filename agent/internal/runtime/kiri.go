package runtime

import (
	"context"
	"fmt"
	"runtime"
	"strings"

	"conman-agent/pkg/protocol"
)

// KiriProvider talks to Kiri (libracoder/kiri), which implements the Docker
// Engine API. Nothing here needs Kiri-specific behaviour, so the provider is
// the Docker provider with Kiri's identity and honest capabilities:
// everything not overridden below is promoted from *DockerProvider.
type KiriProvider struct {
	*DockerProvider
}

var _ ContainerRuntime = (*KiriProvider)(nil)

// kiriDefaultSocket is the Linux system-wide Kiri socket, used when a caller
// constructs the provider without an endpoint. On Windows the endpoint is always
// the named pipe below.
const (
	kiriDefaultSocket = "/run/kiri/docker.sock"
	// kiriNamedPipeWindows is the Docker client host form of \\.\pipe\kiri.
	// Kiri deliberately hands \\.\pipe\docker_engine back to Docker Desktop, so
	// this pipe is the only endpoint that can identify a Kiri host.
	kiriNamedPipeWindows = "npipe:////./pipe/kiri"
)

// kiriHost normalises a discovered endpoint into a Docker client host. Unix
// sockets arrive as plain paths (like the Podman provider's) and get the unix://
// scheme; a raw Windows pipe gets the npipe form the Docker client requires.
func kiriHost(socketPath string) string {
	switch {
	case socketPath == "":
		if runtime.GOOS == "windows" {
			return kiriNamedPipeWindows
		}
		return "unix://" + kiriDefaultSocket
	case strings.Contains(socketPath, "://"):
		return socketPath
	case strings.HasPrefix(socketPath, `\\.\pipe\`):
		return "npipe:////./pipe/" + strings.TrimPrefix(socketPath, `\\.\pipe\`)
	default:
		return "unix://" + socketPath
	}
}

func NewKiriProvider(socketPath string) (*KiriProvider, error) {
	docker, err := NewDockerProvider(kiriHost(socketPath))
	if err != nil {
		return nil, fmt.Errorf("failed to create Kiri API client: %w", err)
	}
	return &KiriProvider{DockerProvider: docker}, nil
}

// Info reports the runtime as Kiri. The Docker API reply says "docker", which
// would make a Kiri host indistinguishable from a Docker Desktop one in the UI.
func (k *KiriProvider) Info(ctx context.Context) (*protocol.HostInfo, error) {
	info, err := k.DockerProvider.Info(ctx)
	if err != nil {
		return nil, err
	}
	info.RuntimeType = string(RuntimeKiri)
	return info, nil
}

// Capabilities is the Docker API capability set minus Swarm: Kiri has no Swarm
// manager and no CRI/pod support, so claiming Swarm would let the UI offer
// actions that cannot work.
func (k *KiriProvider) Capabilities(ctx context.Context) map[string]protocol.Capability {
	caps := dockerAPICapabilities("native", binaryOnPath("docker"))
	caps[protocol.CapSwarmServices] = no("kiri has no Swarm manager")
	return caps
}
