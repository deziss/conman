package runtime

import (
	"context"
	"errors"
	"io"
	"time"

	"conman-agent/pkg/protocol"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/api/types/volume"
)

// ErrNotSupported is returned when an operation is not supported by the runtime.
// HTTP handlers map it to 501 Not Implemented (JSON body with the capability key).
var ErrNotSupported = errors.New("operation not supported by this runtime")

// ContainerRuntime defines the interface for interacting with container engines
// (Docker, Podman, containerd).
//
// The wire contract is Docker-shaped: methods that return inspect, stats, df or
// prune data return the Docker SDK types, so the UI does not change per runtime.
// Providers translate their native data into these shapes.
//
// Every provider must report honestly through Capabilities; an operation the
// provider cannot perform returns ErrNotSupported (possibly wrapped).
type ContainerRuntime interface {
	// Lifecycle & Info
	Ping(ctx context.Context) error
	Info(ctx context.Context) (*protocol.HostInfo, error)
	ServerVersion(ctx context.Context) (string, error)
	Capabilities(ctx context.Context) map[string]protocol.Capability

	// Containers
	ListContainers(ctx context.Context, all bool) ([]protocol.Container, error)
	InspectContainer(ctx context.Context, id string) (*protocol.Container, error)
	InspectContainerDetail(ctx context.Context, id string) (types.ContainerJSON, error)
	CreateContainer(ctx context.Context, spec ContainerSpec) (string, error)
	RemoveContainer(ctx context.Context, id string, force bool) error
	ContainerStats(ctx context.Context, id string) (*protocol.ContainerMetrics, error)
	ContainerStart(ctx context.Context, id string) error
	ContainerStop(ctx context.Context, id string, timeout *int) error
	ContainerRestart(ctx context.Context, id string, timeout *int) error
	ContainerKill(ctx context.Context, id string, signal string) error
	ContainerPause(ctx context.Context, id string) error
	ContainerUnpause(ctx context.Context, id string) error
	ContainerUpdate(ctx context.Context, id string, cfg container.UpdateConfig) (container.ContainerUpdateOKBody, error)
	ContainerTop(ctx context.Context, id string, psArgs []string) (container.ContainerTopOKBody, error)
	PruneContainers(ctx context.Context) (types.ContainersPruneReport, error)

	// Streaming and in-container access
	ContainerLogs(ctx context.Context, id string, opts LogsOptions) (LogStream, error)
	ContainerStatsStream(ctx context.Context, id string) (io.ReadCloser, error)
	ExecInteractive(ctx context.Context, id string, cmd []string) (ExecSession, error)
	ExecOnce(ctx context.Context, id string, cmd []string) (ExecResult, error)
	ListContainerFiles(ctx context.Context, id string, path string) ([]FileEntry, error)
	DownloadContainerFile(ctx context.Context, id string, path string) (io.ReadCloser, error)
	UploadToContainer(ctx context.Context, id string, dstPath string, tarStream io.Reader, allowOverwriteDirWithFile bool) error

	// Images
	ListImages(ctx context.Context, all bool) ([]protocol.Image, error)
	InspectImage(ctx context.Context, id string) (*protocol.Image, error)
	InspectImageDetail(ctx context.Context, id string) (types.ImageInspect, error)
	RemoveImage(ctx context.Context, id string, force bool) error
	PullImage(ctx context.Context, image string) error
	PullImageStream(ctx context.Context, image string) (io.ReadCloser, error)
	CheckImageUpdate(ctx context.Context, image string, tag string) (*protocol.ImageUpdate, error)
	// RegistryDigest returns the digest the registry currently serves for ref.
	RegistryDigest(ctx context.Context, ref string) (string, error)
	PruneImages(ctx context.Context, pruneFilters filters.Args) (types.ImagesPruneReport, error)

	// Networks
	ListNetworks(ctx context.Context) ([]protocol.Network, error)
	InspectNetwork(ctx context.Context, id string) (*protocol.Network, error)
	InspectNetworkDetail(ctx context.Context, id string) (types.NetworkResource, error)
	RemoveNetwork(ctx context.Context, id string) error
	CreateNetwork(ctx context.Context, name string, driver string) (string, error)
	DuplicateNetwork(ctx context.Context, srcID string) (types.NetworkCreateResponse, error)
	ConnectContainerToNetwork(ctx context.Context, containerID, networkID string) error
	PruneNetworks(ctx context.Context) (types.NetworksPruneReport, error)

	// Volumes
	ListVolumes(ctx context.Context) ([]protocol.Volume, error)
	InspectVolume(ctx context.Context, id string) (*protocol.Volume, error)
	InspectVolumeDetail(ctx context.Context, name string) (volume.Volume, error)
	CreateVolume(ctx context.Context, opts volume.CreateOptions) (volume.Volume, error)
	RemoveVolume(ctx context.Context, id string, force bool) error
	PruneVolumes(ctx context.Context) (types.VolumesPruneReport, error)

	// System
	SystemDiskUsage(ctx context.Context) (types.DiskUsage, error)
	// PruneBuildCache drops build cache entries the runtime considers unused.
	// Distinct from the other prunes: it never touches images, containers or
	// volumes, only cache records, so it is safe to offer on its own.
	PruneBuildCache(ctx context.Context) (types.BuildCachePruneReport, error)
	WatchEvents(ctx context.Context) (<-chan protocol.ContainerEvent, <-chan error)

	// Close connection
	Close() error
}

// PodLister is implemented by runtimes that group containers into pods (the
// containerd CRI sandboxes). The agent reports pods alongside containers.
type PodLister interface {
	ListPods(ctx context.Context) ([]protocol.Pod, error)
}

// ComposeRunner runs Compose operations for a stack directory. It is injected
// into the stack reconciler and the stack handlers so they never shell out
// directly and can be faked in tests.
type ComposeRunner interface {
	Up(ctx context.Context, p ComposeProject, opts ComposeUpOptions) ([]byte, error)
	Down(ctx context.Context, p ComposeProject) ([]byte, error)
	Restart(ctx context.Context, p ComposeProject) ([]byte, error)
	Ps(ctx context.Context, p ComposeProject) ([]byte, error)
	Scale(ctx context.Context, p ComposeProject, service string, replicas int) ([]byte, error)
}

// ComposeProject identifies a compose project for a ComposeRunner call.
type ComposeProject struct {
	// Dir is the working directory the compose command runs in.
	Dir string
	// Name is the project name (-p). Used when Global does not already name it.
	Name string
	// Global holds the global compose arguments that precede the subcommand,
	// such as the -f manifests of a multi-file stack or --env-file.
	Global []string
}

// ComposeUpOptions tunes a Compose up call.
type ComposeUpOptions struct {
	RemoveOrphans bool
	NoBuild       bool
	// Service limits the up to one service when non-empty. The caller must have
	// validated it; it is passed as a positional argument.
	Service string
}

// ContainerSpec describes a container to create. The field shapes match the
// Docker create API so the wire format stays Docker-shaped.
type ContainerSpec struct {
	Name             string                    `json:"name,omitempty"`
	Config           *container.Config         `json:"config"`
	HostConfig       *container.HostConfig     `json:"host_config,omitempty"`
	NetworkingConfig *network.NetworkingConfig `json:"networking_config,omitempty"`
}

// LogsOptions configures container log streaming.
type LogsOptions struct {
	Follow     bool
	Tail       string // "all" or number of lines
	Since      string // RFC3339 timestamp
	Timestamps bool
}

// LogLine is one line of container output.
type LogLine struct {
	TS     time.Time
	Stream string // "stdout" or "stderr"
	Msg    string
}

// LogStream yields container log lines. Next returns io.EOF when the stream ends.
type LogStream interface {
	Next() (LogLine, error)
	Close() error
}

// ExecSession represents an interactive exec session in a container.
type ExecSession interface {
	io.ReadWriteCloser
	Resize(rows, cols uint) error
}

// ExecResult is the outcome of a non-interactive exec.
type ExecResult struct {
	ExitCode int
	Stdout   []byte
	Stderr   []byte
}

// FileEntry represents a file or directory inside a container.
type FileEntry struct {
	Name    string `json:"name"`
	Size    int64  `json:"size"`
	Mode    string `json:"mode"`
	ModTime string `json:"mod_time"`
	IsDir   bool   `json:"is_dir"`
}
