package runtime

import (
	"context"
	"fmt"
	"io"
	"os/exec"
	"strings"

	"conman-agent/pkg/protocol"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/api/types/volume"
	"github.com/docker/docker/client"
)

// PodmanProvider talks to Podman. In API mode (the default) it delegates to the
// Docker-compatible provider over the Podman socket. In CLI mode (RUNTIME_USE_CLI)
// only the operations below have a podman CLI implementation; everything else
// returns ErrNotSupported and reports that through Capabilities.
type PodmanProvider struct {
	cli        *client.Client
	socketPath string
	useCLI     bool
}

var _ ContainerRuntime = (*PodmanProvider)(nil)

func NewPodmanProvider(socketPath string, useCLI bool) (*PodmanProvider, error) {
	var cli *client.Client
	var err error

	if !useCLI {
		cli, err = client.NewClientWithOpts(
			client.WithHost("unix://"+socketPath),
			client.WithAPIVersionNegotiation(),
		)
		if err != nil {
			return nil, fmt.Errorf("failed to create Podman API client: %w", err)
		}
	}

	return &PodmanProvider{
		cli:        cli,
		socketPath: socketPath,
		useCLI:     useCLI,
	}, nil
}

// api returns the Docker-compatible provider for API mode. CLI mode, or a
// provider without a client, has no API surface and yields ErrNotSupported.
func (p *PodmanProvider) api() (*DockerProvider, error) {
	if p.useCLI || p.cli == nil {
		return nil, ErrNotSupported
	}
	return &DockerProvider{cli: p.cli}, nil
}

func (p *PodmanProvider) cliOnly(err error) error {
	return fmt.Errorf("%w (podman CLI mode, RUNTIME_USE_CLI=true)", err)
}

func (p *PodmanProvider) Ping(ctx context.Context) error {
	if p.useCLI {
		return exec.CommandContext(ctx, "podman", "info").Run()
	}
	if p.cli == nil {
		return fmt.Errorf("podman API client not initialized")
	}
	_, err := p.cli.Ping(ctx)
	return err
}

func (p *PodmanProvider) Info(ctx context.Context) (*protocol.HostInfo, error) {
	if p.useCLI {
		return &protocol.HostInfo{
			OS:          "Linux (Podman CLI)",
			RuntimeType: "podman",
		}, nil
	}
	d, err := p.api()
	if err != nil {
		return nil, err
	}
	return d.Info(ctx)
}

func (p *PodmanProvider) ServerVersion(ctx context.Context) (string, error) {
	if p.useCLI {
		out, err := exec.CommandContext(ctx, "podman", "version", "--format", "{{.Version}}").Output()
		if err != nil {
			return "", err
		}
		return strings.TrimSpace(string(out)), nil
	}
	d, err := p.api()
	if err != nil {
		return "", err
	}
	return d.ServerVersion(ctx)
}

// Capabilities reports the honest support level for the configured mode.
func (p *PodmanProvider) Capabilities(ctx context.Context) map[string]protocol.Capability {
	if !p.useCLI && p.cli != nil {
		return dockerAPICapabilities("native", binaryOnPath("docker"))
	}
	const cliReason = "not available in podman CLI mode; use the Podman API socket (RUNTIME_USE_CLI=false)"
	caps := map[string]protocol.Capability{}
	for _, k := range allCapabilityKeys {
		caps[k] = no(cliReason)
	}
	cliYes := yes("cli")
	for _, k := range []string{
		protocol.CapContainerStart, protocol.CapContainerStop, protocol.CapContainerRestart,
		protocol.CapContainerRemove, protocol.CapImageRemove, protocol.CapImagePull,
		protocol.CapNetworkCreate, protocol.CapNetworkRemove, protocol.CapVolumeRemove,
	} {
		caps[k] = cliYes
	}
	return caps
}

func (p *PodmanProvider) InspectContainer(ctx context.Context, id string) (*protocol.Container, error) {
	d, err := p.api()
	if err != nil {
		return nil, err
	}
	return d.InspectContainer(ctx, id)
}

func (p *PodmanProvider) InspectContainerDetail(ctx context.Context, id string) (types.ContainerJSON, error) {
	d, err := p.api()
	if err != nil {
		return types.ContainerJSON{}, err
	}
	return d.InspectContainerDetail(ctx, id)
}

func (p *PodmanProvider) ListContainers(ctx context.Context, all bool) ([]protocol.Container, error) {
	d, err := p.api()
	if err != nil {
		return nil, err
	}
	return d.ListContainers(ctx, all)
}

func (p *PodmanProvider) CreateContainer(ctx context.Context, spec ContainerSpec) (string, error) {
	d, err := p.api()
	if err != nil {
		return "", err
	}
	return d.CreateContainer(ctx, spec)
}

func (p *PodmanProvider) RemoveContainer(ctx context.Context, id string, force bool) error {
	if p.useCLI {
		if err := ValidateCLIPositional("container id", id); err != nil {
			return err
		}
		return exec.CommandContext(ctx, "podman", "rm", "-f", id).Run()
	}
	d, err := p.api()
	if err != nil {
		return err
	}
	return d.RemoveContainer(ctx, id, force)
}

func (p *PodmanProvider) ContainerStats(ctx context.Context, id string) (*protocol.ContainerMetrics, error) {
	d, err := p.api()
	if err != nil {
		return nil, err
	}
	return d.ContainerStats(ctx, id)
}

func (p *PodmanProvider) ContainerStart(ctx context.Context, id string) error {
	if p.useCLI {
		if err := ValidateCLIPositional("container id", id); err != nil {
			return err
		}
		return exec.CommandContext(ctx, "podman", "start", id).Run()
	}
	d, err := p.api()
	if err != nil {
		return err
	}
	return d.ContainerStart(ctx, id)
}

func (p *PodmanProvider) ContainerStop(ctx context.Context, id string, timeout *int) error {
	if p.useCLI {
		if err := ValidateCLIPositional("container id", id); err != nil {
			return err
		}
		args := []string{"stop"}
		if timeout != nil {
			args = append(args, fmt.Sprintf("--time=%d", *timeout))
		}
		args = append(args, id)
		return exec.CommandContext(ctx, "podman", args...).Run()
	}
	d, err := p.api()
	if err != nil {
		return err
	}
	return d.ContainerStop(ctx, id, timeout)
}

func (p *PodmanProvider) ContainerRestart(ctx context.Context, id string, timeout *int) error {
	if p.useCLI {
		if err := ValidateCLIPositional("container id", id); err != nil {
			return err
		}
		args := []string{"restart"}
		if timeout != nil {
			args = append(args, fmt.Sprintf("--time=%d", *timeout))
		}
		args = append(args, id)
		return exec.CommandContext(ctx, "podman", args...).Run()
	}
	d, err := p.api()
	if err != nil {
		return err
	}
	return d.ContainerRestart(ctx, id, timeout)
}

func (p *PodmanProvider) ContainerKill(ctx context.Context, id string, signal string) error {
	d, err := p.api()
	if err != nil {
		return err
	}
	return d.ContainerKill(ctx, id, signal)
}

func (p *PodmanProvider) ContainerPause(ctx context.Context, id string) error {
	d, err := p.api()
	if err != nil {
		return err
	}
	return d.ContainerPause(ctx, id)
}

func (p *PodmanProvider) ContainerUnpause(ctx context.Context, id string) error {
	d, err := p.api()
	if err != nil {
		return err
	}
	return d.ContainerUnpause(ctx, id)
}

func (p *PodmanProvider) ContainerUpdate(ctx context.Context, id string, cfg container.UpdateConfig) (container.ContainerUpdateOKBody, error) {
	d, err := p.api()
	if err != nil {
		return container.ContainerUpdateOKBody{}, err
	}
	return d.ContainerUpdate(ctx, id, cfg)
}

func (p *PodmanProvider) ContainerTop(ctx context.Context, id string, psArgs []string) (container.ContainerTopOKBody, error) {
	d, err := p.api()
	if err != nil {
		return container.ContainerTopOKBody{}, err
	}
	return d.ContainerTop(ctx, id, psArgs)
}

func (p *PodmanProvider) PruneContainers(ctx context.Context) (types.ContainersPruneReport, error) {
	d, err := p.api()
	if err != nil {
		return types.ContainersPruneReport{}, err
	}
	return d.PruneContainers(ctx)
}

// --- Images ---

func (p *PodmanProvider) ListImages(ctx context.Context, all bool) ([]protocol.Image, error) {
	d, err := p.api()
	if err != nil {
		return nil, err
	}
	return d.ListImages(ctx, all)
}

func (p *PodmanProvider) InspectImage(ctx context.Context, id string) (*protocol.Image, error) {
	d, err := p.api()
	if err != nil {
		return nil, err
	}
	return d.InspectImage(ctx, id)
}

func (p *PodmanProvider) InspectImageDetail(ctx context.Context, id string) (types.ImageInspect, error) {
	d, err := p.api()
	if err != nil {
		return types.ImageInspect{}, err
	}
	return d.InspectImageDetail(ctx, id)
}

func (p *PodmanProvider) RemoveImage(ctx context.Context, id string, force bool) error {
	if p.useCLI {
		if err := ValidateCLIPositional("image id", id); err != nil {
			return err
		}
		return exec.CommandContext(ctx, "podman", "rmi", "-f", id).Run()
	}
	d, err := p.api()
	if err != nil {
		return err
	}
	return d.RemoveImage(ctx, id, force)
}

func (p *PodmanProvider) PullImage(ctx context.Context, imageStr string) error {
	if p.useCLI {
		if err := ValidateCLIPositional("image reference", imageStr); err != nil {
			return err
		}
		return exec.CommandContext(ctx, "podman", "pull", imageStr).Run()
	}
	d, err := p.api()
	if err != nil {
		return err
	}
	return d.PullImage(ctx, imageStr)
}

func (p *PodmanProvider) PullImageStream(ctx context.Context, imageStr string) (io.ReadCloser, error) {
	d, err := p.api()
	if err != nil {
		return nil, err
	}
	return d.PullImageStream(ctx, imageStr)
}

func (p *PodmanProvider) CheckImageUpdate(ctx context.Context, imageStr string, tag string) (*protocol.ImageUpdate, error) {
	local, err := p.InspectImage(ctx, imageStr)
	if err != nil {
		return nil, err
	}
	return CheckRegistryUpdate(ctx, local.RepoDigests, imageStr, tag)
}

func (p *PodmanProvider) RegistryDigest(ctx context.Context, ref string) (string, error) {
	d, err := p.api()
	if err != nil {
		return "", err
	}
	return d.RegistryDigest(ctx, ref)
}

func (p *PodmanProvider) PruneImages(ctx context.Context, pruneFilters filters.Args) (types.ImagesPruneReport, error) {
	d, err := p.api()
	if err != nil {
		return types.ImagesPruneReport{}, err
	}
	return d.PruneImages(ctx, pruneFilters)
}

// --- Networks ---

func (p *PodmanProvider) ListNetworks(ctx context.Context) ([]protocol.Network, error) {
	d, err := p.api()
	if err != nil {
		return nil, err
	}
	return d.ListNetworks(ctx)
}

func (p *PodmanProvider) InspectNetwork(ctx context.Context, id string) (*protocol.Network, error) {
	d, err := p.api()
	if err != nil {
		return nil, err
	}
	return d.InspectNetwork(ctx, id)
}

func (p *PodmanProvider) InspectNetworkDetail(ctx context.Context, id string) (types.NetworkResource, error) {
	d, err := p.api()
	if err != nil {
		return types.NetworkResource{}, err
	}
	return d.InspectNetworkDetail(ctx, id)
}

func (p *PodmanProvider) RemoveNetwork(ctx context.Context, id string) error {
	if p.useCLI {
		if err := ValidateCLIPositional("network id", id); err != nil {
			return err
		}
		return exec.CommandContext(ctx, "podman", "network", "rm", id).Run()
	}
	d, err := p.api()
	if err != nil {
		return err
	}
	return d.RemoveNetwork(ctx, id)
}

func (p *PodmanProvider) ConnectContainerToNetwork(ctx context.Context, containerID, networkID string) error {
	if p.useCLI {
		if err := ValidateCLIPositional("network id", networkID); err != nil {
			return err
		}
		if err := ValidateCLIPositional("container id", containerID); err != nil {
			return err
		}
		return exec.CommandContext(ctx, "podman", "network", "connect", networkID, containerID).Run()
	}
	d, err := p.api()
	if err != nil {
		return err
	}
	return d.ConnectContainerToNetwork(ctx, containerID, networkID)
}

func (p *PodmanProvider) CreateNetwork(ctx context.Context, name string, driver string) (string, error) {
	if p.useCLI {
		if err := ValidateCLIPositional("network name", name); err != nil {
			return "", err
		}
		out, err := exec.CommandContext(ctx, "podman", "network", "create", name).Output()
		if err != nil {
			return "", err
		}
		return strings.TrimSpace(string(out)), nil
	}
	d, err := p.api()
	if err != nil {
		return "", err
	}
	return d.CreateNetwork(ctx, name, driver)
}

func (p *PodmanProvider) DuplicateNetwork(ctx context.Context, srcID string) (types.NetworkCreateResponse, error) {
	d, err := p.api()
	if err != nil {
		return types.NetworkCreateResponse{}, err
	}
	return d.DuplicateNetwork(ctx, srcID)
}

func (p *PodmanProvider) PruneNetworks(ctx context.Context) (types.NetworksPruneReport, error) {
	d, err := p.api()
	if err != nil {
		return types.NetworksPruneReport{}, err
	}
	return d.PruneNetworks(ctx)
}

// --- Volumes ---

func (p *PodmanProvider) ListVolumes(ctx context.Context) ([]protocol.Volume, error) {
	d, err := p.api()
	if err != nil {
		return nil, err
	}
	return d.ListVolumes(ctx)
}

func (p *PodmanProvider) InspectVolume(ctx context.Context, id string) (*protocol.Volume, error) {
	d, err := p.api()
	if err != nil {
		return nil, err
	}
	return d.InspectVolume(ctx, id)
}

func (p *PodmanProvider) InspectVolumeDetail(ctx context.Context, name string) (volume.Volume, error) {
	d, err := p.api()
	if err != nil {
		return volume.Volume{}, err
	}
	return d.InspectVolumeDetail(ctx, name)
}

func (p *PodmanProvider) CreateVolume(ctx context.Context, opts volume.CreateOptions) (volume.Volume, error) {
	d, err := p.api()
	if err != nil {
		return volume.Volume{}, err
	}
	return d.CreateVolume(ctx, opts)
}

func (p *PodmanProvider) RemoveVolume(ctx context.Context, id string, force bool) error {
	if p.useCLI {
		if err := ValidateCLIPositional("volume id", id); err != nil {
			return err
		}
		return exec.CommandContext(ctx, "podman", "volume", "rm", id).Run()
	}
	d, err := p.api()
	if err != nil {
		return err
	}
	return d.RemoveVolume(ctx, id, force)
}

func (p *PodmanProvider) PruneVolumes(ctx context.Context) (types.VolumesPruneReport, error) {
	d, err := p.api()
	if err != nil {
		return types.VolumesPruneReport{}, err
	}
	return d.PruneVolumes(ctx)
}

// PruneBuildCache goes through the same Docker-compatible endpoint as the other
// prunes. Older Podman builds do not serve it; the resulting error is passed
// through rather than masked, so the operator sees what the host actually did.
func (p *PodmanProvider) PruneBuildCache(ctx context.Context) (types.BuildCachePruneReport, error) {
	d, err := p.api()
	if err != nil {
		return types.BuildCachePruneReport{}, err
	}
	return d.PruneBuildCache(ctx)
}

// --- Streaming and in-container access ---

func (p *PodmanProvider) ContainerLogs(ctx context.Context, id string, opts LogsOptions) (LogStream, error) {
	d, err := p.api()
	if err != nil {
		return nil, err
	}
	return d.ContainerLogs(ctx, id, opts)
}

func (p *PodmanProvider) ContainerStatsStream(ctx context.Context, id string) (io.ReadCloser, error) {
	d, err := p.api()
	if err != nil {
		return nil, err
	}
	return d.ContainerStatsStream(ctx, id)
}

func (p *PodmanProvider) ExecInteractive(ctx context.Context, id string, cmd []string) (ExecSession, error) {
	d, err := p.api()
	if err != nil {
		return nil, err
	}
	return d.ExecInteractive(ctx, id, cmd)
}

func (p *PodmanProvider) ExecOnce(ctx context.Context, id string, cmd []string) (ExecResult, error) {
	d, err := p.api()
	if err != nil {
		return ExecResult{}, err
	}
	return d.ExecOnce(ctx, id, cmd)
}

func (p *PodmanProvider) ListContainerFiles(ctx context.Context, id string, path string) ([]FileEntry, error) {
	d, err := p.api()
	if err != nil {
		return nil, err
	}
	return d.ListContainerFiles(ctx, id, path)
}

func (p *PodmanProvider) DownloadContainerFile(ctx context.Context, id string, path string) (io.ReadCloser, error) {
	d, err := p.api()
	if err != nil {
		return nil, err
	}
	return d.DownloadContainerFile(ctx, id, path)
}

func (p *PodmanProvider) UploadToContainer(ctx context.Context, id string, dstPath string, tarStream io.Reader, allowOverwriteDirWithFile bool) error {
	d, err := p.api()
	if err != nil {
		return err
	}
	return d.UploadToContainer(ctx, id, dstPath, tarStream, allowOverwriteDirWithFile)
}

// --- System ---

func (p *PodmanProvider) SystemDiskUsage(ctx context.Context) (types.DiskUsage, error) {
	d, err := p.api()
	if err != nil {
		return types.DiskUsage{}, err
	}
	return d.SystemDiskUsage(ctx)
}

func (p *PodmanProvider) WatchEvents(ctx context.Context) (<-chan protocol.ContainerEvent, <-chan error) {
	if p.useCLI {
		ch := make(chan protocol.ContainerEvent)
		errCh := make(chan error, 1)
		errCh <- ErrNotSupported
		close(ch)
		close(errCh)
		return ch, errCh
	}
	d, err := p.api()
	if err != nil {
		ch := make(chan protocol.ContainerEvent)
		errCh := make(chan error, 1)
		errCh <- err
		close(ch)
		close(errCh)
		return ch, errCh
	}
	return d.WatchEvents(ctx)
}

func (p *PodmanProvider) Close() error {
	if p.cli != nil {
		return p.cli.Close()
	}
	return nil
}
