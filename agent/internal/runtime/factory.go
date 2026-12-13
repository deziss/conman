package runtime

import (
	"fmt"
)

type RuntimeType string

const (
	RuntimeDocker     RuntimeType = "docker"
	RuntimePodman     RuntimeType = "podman"
	RuntimeKiri       RuntimeType = "kiri"
	RuntimeContainerd RuntimeType = "containerd"
)

type RuntimeConfig struct {
	Type       RuntimeType
	SocketPath string
	UseCLI     bool
	// Containerd configures the containerd provider (namespaces, FIFO and log
	// directories, Kubernetes policy). Ignored for other runtimes.
	Containerd ContainerdOptions
}

func NewRuntime(cfg RuntimeConfig) (ContainerRuntime, error) {
	switch cfg.Type {
	case RuntimeDocker:
		return NewDockerProvider(cfg.SocketPath)
	case RuntimePodman:
		return NewPodmanProvider(cfg.SocketPath, cfg.UseCLI)
	case RuntimeKiri:
		// Kiri serves the Docker Engine API, so it needs no CLI mode and no
		// Kiri-specific client — only the identity/capability wrapper.
		return NewKiriProvider(cfg.SocketPath)
	case RuntimeContainerd:
		opts := cfg.Containerd
		if opts.SocketPath == "" {
			opts.SocketPath = cfg.SocketPath
		}
		return NewContainerdProvider(opts)
	default:
		return nil, fmt.Errorf("unsupported runtime type: %s", cfg.Type)
	}
}
