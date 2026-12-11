package runtime

import (
	"fmt"
)

type RuntimeType string

const (
	RuntimeDocker     RuntimeType = "docker"
	RuntimePodman     RuntimeType = "podman"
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
