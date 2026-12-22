package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"conman-agent/pkg/protocol"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/api/types/image"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/api/types/swarm"
	"github.com/docker/docker/api/types/volume"
	"github.com/docker/docker/client"
	"github.com/docker/docker/pkg/stdcopy"
)

// DockerProvider implements ContainerRuntime. The assertion fails the build if the
// interface and the Docker provider drift apart.
var _ ContainerRuntime = (*DockerProvider)(nil)

type DockerProvider struct {
	cli *client.Client
	// cpu holds the previous CPU sample per container for delta CPU%.
	cpu cpuSampleCache
}

func NewDockerProvider(host string) (*DockerProvider, error) {
	cli, err := client.NewClientWithOpts(
		client.WithHost(host),
		client.WithAPIVersionNegotiation(),
	)
	if err != nil {
		return nil, fmt.Errorf("failed to create Docker client: %w", err)
	}
	return &DockerProvider{cli: cli}, nil
}

func (d *DockerProvider) Ping(ctx context.Context) error {
	_, err := d.cli.Ping(ctx)
	return err
}

func (d *DockerProvider) Info(ctx context.Context) (*protocol.HostInfo, error) {
	info, err := d.cli.Info(ctx)
	if err != nil {
		return nil, err
	}
	version, err := d.cli.ServerVersion(ctx)
	if err != nil {
		return nil, err
	}

	return &protocol.HostInfo{
		Hostname:       info.Name,
		OS:             info.OperatingSystem,
		KernelVersion:  info.KernelVersion,
		CPUs:           info.NCPU,
		MemoryTotal:    info.MemTotal,
		RuntimeType:    "docker",
		RuntimeVersion: version.Version,
		RuntimeRootDir: info.DockerRootDir,
		DockerVersion:  version.Version, // backward compat
		DockerRootDir:  info.DockerRootDir,
		StorageDriver:  info.Driver,
		ContainerCount: info.Containers,
		ImageCount:     info.Images,
		Swarm:          swarmInfo(info.Swarm),
	}, nil
}

// swarmInfo reports Swarm membership of the node, or nil when Swarm is not active.
func swarmInfo(s swarm.Info) *protocol.SwarmInfo {
	if s.LocalNodeState != swarm.LocalNodeStateActive {
		return nil
	}
	out := &protocol.SwarmInfo{
		NodeID:    s.NodeID,
		Role:      "worker",
		IsManager: s.ControlAvailable,
	}
	if s.ControlAvailable {
		out.Role = "manager"
	}
	if s.Cluster != nil {
		out.ClusterID = s.Cluster.ID
	}
	return out
}

func (d *DockerProvider) ServerVersion(ctx context.Context) (string, error) {
	v, err := d.cli.ServerVersion(ctx)
	if err != nil {
		return "", err
	}
	return v.Version, nil
}

func (d *DockerProvider) ListContainers(ctx context.Context, all bool) ([]protocol.Container, error) {
	containers, err := d.cli.ContainerList(ctx, container.ListOptions{All: all})
	if err != nil {
		return nil, err
	}

	var result []protocol.Container
	for _, c := range containers {
		name := ""
		if len(c.Names) > 0 {
			name = strings.TrimPrefix(c.Names[0], "/")
		}

		var ports []protocol.Port
		for _, p := range c.Ports {
			ports = append(ports, protocol.Port{
				IP:          p.IP,
				PrivatePort: p.PrivatePort,
				PublicPort:  p.PublicPort,
				Type:        p.Type,
			})
		}

		var mounts []protocol.Mount
		for _, m := range c.Mounts {
			mounts = append(mounts, protocol.Mount{
				Type:        string(m.Type),
				Name:        m.Name,
				Source:      m.Source,
				Destination: m.Destination,
				Driver:      m.Driver,
				Mode:        m.Mode,
				RW:          m.RW,
			})
		}

		ipAddress := ""
		var networks []string
		if c.NetworkSettings != nil && c.NetworkSettings.Networks != nil {
			for netName, netSettings := range c.NetworkSettings.Networks {
				networks = append(networks, netName)
				if netSettings != nil && netSettings.IPAddress != "" && ipAddress == "" {
					ipAddress = netSettings.IPAddress
				}
			}
			sort.Strings(networks)
		}

		result = append(result, protocol.Container{
			ID:          c.ID,
			Name:        name,
			Image:       c.Image,
			ImageID:     c.ImageID,
			Command:     c.Command,
			Created:     c.Created,
			State:       c.State,
			Status:      c.Status,
			Ports:       ports,
			Labels:      c.Labels,
			NetworkMode: c.HostConfig.NetworkMode,
			Networks:    networks,
			Mounts:      mounts,
			IPAddress:   ipAddress,
		})
	}
	return result, nil
}

// canonicalInspectState maps a Docker inspect state blob to the canonical
// state vocabulary used by ListContainers
// (created, running, paused, restarting, exited, dead, removing, unknown).
func canonicalInspectState(state *types.ContainerState) string {
	if state == nil || state.Status == "" {
		return "unknown"
	}
	switch state.Status {
	case "created", "running", "paused", "restarting", "removing", "exited", "dead":
		return state.Status
	default:
		return "unknown"
	}
}

// networkNames returns the sorted names of every network a Docker inspect
// result reports for the container.
func networkNames(c types.ContainerJSON) []string {
	if c.NetworkSettings == nil {
		return nil
	}
	var names []string
	for n := range c.NetworkSettings.Networks {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

func (d *DockerProvider) InspectContainer(ctx context.Context, id string) (*protocol.Container, error) {
	c, err := d.cli.ContainerInspect(ctx, id)
	if err != nil {
		return nil, err
	}

	name := ""
	if len(c.Name) > 0 {
		name = strings.TrimPrefix(c.Name, "/")
	}

	var ports []protocol.Port
	for port, bindings := range c.NetworkSettings.Ports {
		for _, b := range bindings {
			pp := port.Int()
			hp := 0
			fmt.Sscanf(b.HostPort, "%d", &hp)
			ports = append(ports, protocol.Port{
				IP:          b.HostIP,
				PrivatePort: uint16(pp),
				PublicPort:  uint16(hp),
				Type:        port.Proto(),
			})
		}
	}

	var mounts []protocol.Mount
	for _, m := range c.Mounts {
		mounts = append(mounts, protocol.Mount{
			Type:        string(m.Type),
			Name:        m.Name,
			Source:      m.Source,
			Destination: m.Destination,
			Driver:      m.Driver,
			Mode:        m.Mode,
			RW:          m.RW,
		})
	}

	cmd := ""
	if c.Config != nil && len(c.Config.Cmd) > 0 {
		cmd = strings.Join(c.Config.Cmd, " ")
	}

	var created int64
	if t, err := time.Parse(time.RFC3339Nano, c.Created); err == nil {
		created = t.Unix()
	}

	status := ""
	if c.State != nil {
		status = c.State.Status
	}
	f := FactsFromInspect(c)

	return &protocol.Container{
		ID:           c.ID,
		Name:         name,
		Image:        c.Config.Image,
		ImageID:      c.Image,
		Command:      cmd,
		Created:      created,
		State:        canonicalInspectState(c.State),
		Status:       status,
		Ports:        ports,
		Labels:       c.Config.Labels,
		NetworkMode:  string(c.HostConfig.NetworkMode),
		Networks:     networkNames(c),
		Mounts:       mounts,
		RestartCount: c.RestartCount,
		StartedAt:    f.StartedAt,
		FinishedAt:   f.FinishedAt,
		ExitCode:     f.ExitCode,
		OOMKilled:    f.OOMKilled,
		Health:       f.Health,
	}, nil
}

func (d *DockerProvider) RemoveContainer(ctx context.Context, id string, force bool) error {
	return d.cli.ContainerRemove(ctx, id, container.RemoveOptions{Force: force})
}

func (d *DockerProvider) ContainerStats(ctx context.Context, id string) (*protocol.ContainerMetrics, error) {
	stats, err := d.cli.ContainerStatsOneShot(ctx, id)
	if err != nil {
		return nil, err
	}
	defer stats.Body.Close()

	var s types.StatsJSON
	if err := json.NewDecoder(stats.Body).Decode(&s); err != nil {
		return nil, err
	}

	now := time.Now()
	// One-shot samples carry no pre-CPU reading, so CPU% is computed against the
	// previous sample for this container (see metricsFromStats).
	prev, ok := d.cpu.swap(id, now, s.CPUStats.CPUUsage.TotalUsage, s.CPUStats.SystemUsage)
	var prevSample *cpuSample
	if ok {
		prevSample = &prev
	}
	m := metricsFromStats(id, s, now, prevSample)
	return &m, nil
}

func (d *DockerProvider) ListImages(ctx context.Context, all bool) ([]protocol.Image, error) {
	images, err := d.cli.ImageList(ctx, image.ListOptions{All: all})
	if err != nil {
		return nil, err
	}

	var result []protocol.Image
	for _, img := range images {
		containers := 0
		if img.Containers > 0 {
			containers = int(img.Containers)
		}
		result = append(result, protocol.Image{
			ID:          img.ID,
			RepoTags:    img.RepoTags,
			RepoDigests: img.RepoDigests,
			Created:     img.Created,
			Size:        img.Size,
			VirtualSize: img.VirtualSize,
			Labels:      img.Labels,
			Containers:  containers,
		})
	}
	return result, nil
}

func (d *DockerProvider) InspectImage(ctx context.Context, id string) (*protocol.Image, error) {
	img, _, err := d.cli.ImageInspectWithRaw(ctx, id)
	if err != nil {
		return nil, err
	}

	var created int64
	if t, tErr := time.Parse(time.RFC3339Nano, img.Created); tErr == nil {
		created = t.Unix()
	}

	var labels map[string]string
	if img.Config != nil {
		labels = img.Config.Labels
	}

	return &protocol.Image{
		ID:          img.ID,
		RepoTags:    img.RepoTags,
		RepoDigests: img.RepoDigests,
		Created:     created,
		Size:        img.Size,
		VirtualSize: img.VirtualSize,
		Labels:      labels,
	}, nil
}

func (d *DockerProvider) RemoveImage(ctx context.Context, id string, force bool) error {
	_, err := d.cli.ImageRemove(ctx, id, image.RemoveOptions{Force: force})
	return err
}

func (d *DockerProvider) PullImage(ctx context.Context, imageStr string) error {
	// This requires an auth config in the client
	rc, err := d.cli.ImagePull(ctx, imageStr, image.PullOptions{})
	if err != nil {
		return err
	}
	defer rc.Close()
	// The pull only completes once the progress stream is drained.
	_, err = io.Copy(io.Discard, rc)
	return err
}

func (d *DockerProvider) CheckImageUpdate(ctx context.Context, imageStr string, tag string) (*protocol.ImageUpdate, error) {
	local, err := d.InspectImage(ctx, imageStr)
	if err != nil {
		return nil, err
	}
	remote, err := d.RegistryDigest(ctx, refWithTag(imageStr, tag))
	if err != nil {
		return nil, err
	}
	return ImageUpdateFromDigests(imageStr, tag, local.RepoDigests, remote), nil
}

func (d *DockerProvider) ListNetworks(ctx context.Context) ([]protocol.Network, error) {
	networks, err := d.cli.NetworkList(ctx, types.NetworkListOptions{})
	if err != nil {
		return nil, err
	}

	var result []protocol.Network
	for _, n := range networks {
		var ipamConfig []protocol.IPAMConfig
		for _, cfg := range n.IPAM.Config {
			ipamConfig = append(ipamConfig, protocol.IPAMConfig{
				Subnet:  cfg.Subnet,
				Gateway: cfg.Gateway,
			})
		}

		result = append(result, protocol.Network{
			ID:         n.ID,
			Name:       n.Name,
			Driver:     n.Driver,
			Scope:      n.Scope,
			Internal:   n.Internal,
			Attachable: n.Attachable,
			IPAM: protocol.IPAM{
				Driver: n.IPAM.Driver,
				Config: ipamConfig,
			},
			Labels:  n.Labels,
			Created: n.Created,
		})
	}
	return result, nil
}

func (d *DockerProvider) InspectNetwork(ctx context.Context, id string) (*protocol.Network, error) {
	n, err := d.cli.NetworkInspect(ctx, id, types.NetworkInspectOptions{})
	if err != nil {
		return nil, err
	}

	var ipamConfig []protocol.IPAMConfig
	for _, cfg := range n.IPAM.Config {
		ipamConfig = append(ipamConfig, protocol.IPAMConfig{
			Subnet:  cfg.Subnet,
			Gateway: cfg.Gateway,
		})
	}

	return &protocol.Network{
		ID:         n.ID,
		Name:       n.Name,
		Driver:     n.Driver,
		Scope:      n.Scope,
		Internal:   n.Internal,
		Attachable: n.Attachable,
		IPAM: protocol.IPAM{
			Driver: n.IPAM.Driver,
			Config: ipamConfig,
		},
		Labels:  n.Labels,
		Created: n.Created,
	}, nil
}

func (d *DockerProvider) RemoveNetwork(ctx context.Context, id string) error {
	return d.cli.NetworkRemove(ctx, id)
}

func (d *DockerProvider) ConnectContainerToNetwork(ctx context.Context, containerID, networkID string) error {
	return d.cli.NetworkConnect(ctx, networkID, containerID, nil)
}

func (d *DockerProvider) ListVolumes(ctx context.Context) ([]protocol.Volume, error) {
	vols, err := d.cli.VolumeList(ctx, volume.ListOptions{})
	if err != nil {
		return nil, err
	}

	var result []protocol.Volume
	for _, v := range vols.Volumes {
		vol := protocol.Volume{
			Name:       v.Name,
			Driver:     v.Driver,
			Mountpoint: v.Mountpoint,
			CreatedAt:  v.CreatedAt,
			Labels:     v.Labels,
			Scope:      v.Scope,
			Status:     v.Status,
		}
		if v.UsageData != nil {
			vol.UsageData = &protocol.VolumeUsage{
				Size:     v.UsageData.Size,
				RefCount: v.UsageData.RefCount,
			}
		}
		result = append(result, vol)
	}
	return result, nil
}

func (d *DockerProvider) InspectVolume(ctx context.Context, id string) (*protocol.Volume, error) {
	v, err := d.cli.VolumeInspect(ctx, id)
	if err != nil {
		return nil, err
	}

	vol := protocol.Volume{
		Name:       v.Name,
		Driver:     v.Driver,
		Mountpoint: v.Mountpoint,
		CreatedAt:  v.CreatedAt,
		Labels:     v.Labels,
		Scope:      v.Scope,
		Status:     v.Status,
	}
	if v.UsageData != nil {
		vol.UsageData = &protocol.VolumeUsage{
			Size:     v.UsageData.Size,
			RefCount: v.UsageData.RefCount,
		}
	}
	return &vol, nil
}

func (d *DockerProvider) RemoveVolume(ctx context.Context, id string, force bool) error {
	return d.cli.VolumeRemove(ctx, id, force)
}

// --- Container lifecycle ---

func (d *DockerProvider) InspectContainerDetail(ctx context.Context, id string) (types.ContainerJSON, error) {
	return d.cli.ContainerInspect(ctx, id)
}

func (d *DockerProvider) CreateContainer(ctx context.Context, spec ContainerSpec) (string, error) {
	if spec.Config == nil {
		return "", fmt.Errorf("container config is required")
	}
	resp, err := d.cli.ContainerCreate(ctx, spec.Config, spec.HostConfig, spec.NetworkingConfig, nil, spec.Name)
	if err != nil {
		return "", err
	}
	return resp.ID, nil
}

func (d *DockerProvider) ContainerStart(ctx context.Context, id string) error {
	return d.cli.ContainerStart(ctx, id, container.StartOptions{})
}

func (d *DockerProvider) ContainerStop(ctx context.Context, id string, timeout *int) error {
	opts := container.StopOptions{}
	if timeout != nil {
		t := *timeout
		opts.Timeout = &t
	}
	return d.cli.ContainerStop(ctx, id, opts)
}

func (d *DockerProvider) ContainerRestart(ctx context.Context, id string, timeout *int) error {
	opts := container.StopOptions{}
	if timeout != nil {
		t := *timeout
		opts.Timeout = &t
	}
	return d.cli.ContainerRestart(ctx, id, opts)
}

func (d *DockerProvider) ContainerKill(ctx context.Context, id string, signal string) error {
	return d.cli.ContainerKill(ctx, id, signal)
}

func (d *DockerProvider) ContainerPause(ctx context.Context, id string) error {
	return d.cli.ContainerPause(ctx, id)
}

func (d *DockerProvider) ContainerUnpause(ctx context.Context, id string) error {
	return d.cli.ContainerUnpause(ctx, id)
}

func (d *DockerProvider) ContainerUpdate(ctx context.Context, id string, cfg container.UpdateConfig) (container.ContainerUpdateOKBody, error) {
	return d.cli.ContainerUpdate(ctx, id, cfg)
}

func (d *DockerProvider) ContainerTop(ctx context.Context, id string, psArgs []string) (container.ContainerTopOKBody, error) {
	return d.cli.ContainerTop(ctx, id, psArgs)
}

func (d *DockerProvider) PruneContainers(ctx context.Context) (types.ContainersPruneReport, error) {
	return d.cli.ContainersPrune(ctx, filters.Args{})
}

// --- Streaming ---

func (d *DockerProvider) ContainerLogs(ctx context.Context, id string, opts LogsOptions) (LogStream, error) {
	dockerOpts := container.LogsOptions{
		ShowStdout: true,
		ShowStderr: true,
		Follow:     opts.Follow,
		Timestamps: opts.Timestamps,
		Tail:       opts.Tail,
		Since:      opts.Since,
	}
	rc, err := d.cli.ContainerLogs(ctx, id, dockerOpts)
	if err != nil {
		return nil, err
	}
	return newDockerLogStream(rc, opts.Timestamps), nil
}

func (d *DockerProvider) ContainerStatsStream(ctx context.Context, id string) (io.ReadCloser, error) {
	resp, err := d.cli.ContainerStats(ctx, id, true)
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}

func (d *DockerProvider) ExecInteractive(ctx context.Context, id string, cmd []string) (ExecSession, error) {
	execCfg := types.ExecConfig{
		Cmd:          cmd,
		AttachStdin:  true,
		AttachStdout: true,
		AttachStderr: true,
		Tty:          true,
	}
	execID, err := d.cli.ContainerExecCreate(ctx, id, execCfg)
	if err != nil {
		return nil, fmt.Errorf("exec create failed: %w", err)
	}

	resp, err := d.cli.ContainerExecAttach(ctx, execID.ID, types.ExecStartCheck{Tty: true})
	if err != nil {
		return nil, fmt.Errorf("exec attach failed: %w", err)
	}

	return &dockerExecSession{
		conn:   resp.Conn,
		reader: resp.Reader,
		cli:    d.cli,
		execID: execID.ID,
	}, nil
}

// ExecOnce runs a command without a TTY and returns its exit code and output.
func (d *DockerProvider) ExecOnce(ctx context.Context, id string, cmd []string) (ExecResult, error) {
	execID, err := d.cli.ContainerExecCreate(ctx, id, types.ExecConfig{
		Cmd:          cmd,
		AttachStdout: true,
		AttachStderr: true,
	})
	if err != nil {
		return ExecResult{}, err
	}
	resp, err := d.cli.ContainerExecAttach(ctx, execID.ID, types.ExecStartCheck{})
	if err != nil {
		return ExecResult{}, err
	}
	defer resp.Close()

	var outBuf, errBuf bytes.Buffer
	if _, err := stdcopy.StdCopy(&outBuf, &errBuf, resp.Reader); err != nil && !errors.Is(err, io.EOF) {
		return ExecResult{}, err
	}
	inspect, err := d.cli.ContainerExecInspect(ctx, execID.ID)
	if err != nil {
		return ExecResult{}, err
	}
	return ExecResult{ExitCode: inspect.ExitCode, Stdout: outBuf.Bytes(), Stderr: errBuf.Bytes()}, nil
}

type dockerExecSession struct {
	conn   io.WriteCloser
	reader io.Reader
	cli    *client.Client
	execID string
}

func (s *dockerExecSession) Read(p []byte) (int, error)  { return s.reader.Read(p) }
func (s *dockerExecSession) Write(p []byte) (int, error) { return s.conn.Write(p) }
func (s *dockerExecSession) Close() error                { return s.conn.Close() }
func (s *dockerExecSession) Resize(rows, cols uint) error {
	return s.cli.ContainerExecResize(context.Background(), s.execID, container.ResizeOptions{
		Height: rows,
		Width:  cols,
	})
}

func (d *DockerProvider) ListContainerFiles(ctx context.Context, id string, path string) ([]FileEntry, error) {
	if path == "" {
		path = "/"
	}
	// Use exec to list files
	execCfg := types.ExecConfig{
		Cmd:          []string{"ls", "-la", "--time-style=long-iso", path},
		AttachStdout: true,
		AttachStderr: true,
	}
	execID, err := d.cli.ContainerExecCreate(ctx, id, execCfg)
	if err != nil {
		return nil, err
	}
	resp, err := d.cli.ContainerExecAttach(ctx, execID.ID, types.ExecStartCheck{})
	if err != nil {
		return nil, err
	}
	defer resp.Close()

	output, _ := io.ReadAll(resp.Reader)
	return parseLsOutput(string(output)), nil
}

func parseLsOutput(output string) []FileEntry {
	var entries []FileEntry
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "total") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 8 {
			continue
		}
		name := strings.Join(fields[7:], " ")
		size := int64(0)
		fmt.Sscanf(fields[4], "%d", &size)
		entries = append(entries, FileEntry{
			Name:    name,
			Size:    size,
			Mode:    fields[0],
			ModTime: fields[5] + " " + fields[6],
			IsDir:   fields[0][0] == 'd',
		})
	}
	return entries
}

func (d *DockerProvider) DownloadContainerFile(ctx context.Context, id string, path string) (io.ReadCloser, error) {
	reader, _, err := d.cli.CopyFromContainer(ctx, id, path)
	if err != nil {
		return nil, err
	}
	return reader, nil
}

func (d *DockerProvider) UploadToContainer(ctx context.Context, id string, dstPath string, tarStream io.Reader, allowOverwriteDirWithFile bool) error {
	return d.cli.CopyToContainer(ctx, id, dstPath, tarStream, types.CopyToContainerOptions{
		AllowOverwriteDirWithFile: allowOverwriteDirWithFile,
	})
}

// --- Images ---

func (d *DockerProvider) InspectImageDetail(ctx context.Context, id string) (types.ImageInspect, error) {
	info, _, err := d.cli.ImageInspectWithRaw(ctx, id)
	return info, err
}

func (d *DockerProvider) PullImageStream(ctx context.Context, imageStr string) (io.ReadCloser, error) {
	return d.cli.ImagePull(ctx, imageStr, image.PullOptions{})
}

func (d *DockerProvider) RegistryDigest(ctx context.Context, ref string) (string, error) {
	dist, err := d.cli.DistributionInspect(ctx, ref, "")
	if err != nil {
		return "", err
	}
	return dist.Descriptor.Digest.String(), nil
}

func (d *DockerProvider) PruneImages(ctx context.Context, pruneFilters filters.Args) (types.ImagesPruneReport, error) {
	return d.cli.ImagesPrune(ctx, pruneFilters)
}

// --- Networks ---

func (d *DockerProvider) InspectNetworkDetail(ctx context.Context, id string) (types.NetworkResource, error) {
	return d.cli.NetworkInspect(ctx, id, types.NetworkInspectOptions{})
}

func (d *DockerProvider) CreateNetwork(ctx context.Context, name string, driver string) (string, error) {
	if driver == "" {
		driver = "bridge"
	}
	resp, err := d.cli.NetworkCreate(ctx, name, types.NetworkCreate{Driver: driver})
	if err != nil {
		return "", err
	}
	return resp.ID, nil
}

// DuplicateNetwork creates a copy of srcID carrying over the driver, IPAM and
// options (except the bridge interface name, which must stay unique).
func (d *DockerProvider) DuplicateNetwork(ctx context.Context, srcID string) (types.NetworkCreateResponse, error) {
	source, err := d.cli.NetworkInspect(ctx, srcID, types.NetworkInspectOptions{})
	if err != nil {
		return types.NetworkCreateResponse{}, err
	}

	ipam := network.IPAM{Driver: source.IPAM.Driver}
	options := make(map[string]string)
	for k, v := range source.Options {
		if k != "com.docker.network.bridge.name" {
			options[k] = v
		}
	}

	return d.cli.NetworkCreate(ctx, source.Name+"-copy", types.NetworkCreate{
		CheckDuplicate: true,
		Driver:         source.Driver,
		Scope:          source.Scope,
		EnableIPv6:     source.EnableIPv6,
		IPAM:           &ipam,
		Internal:       source.Internal,
		Attachable:     source.Attachable,
		Ingress:        source.Ingress,
		ConfigOnly:     source.ConfigOnly,
		Options:        options,
		Labels:         source.Labels,
	})
}

func (d *DockerProvider) PruneNetworks(ctx context.Context) (types.NetworksPruneReport, error) {
	return d.cli.NetworksPrune(ctx, filters.Args{})
}

// --- Volumes ---

func (d *DockerProvider) InspectVolumeDetail(ctx context.Context, name string) (volume.Volume, error) {
	return d.cli.VolumeInspect(ctx, name)
}

func (d *DockerProvider) CreateVolume(ctx context.Context, opts volume.CreateOptions) (volume.Volume, error) {
	return d.cli.VolumeCreate(ctx, opts)
}

func (d *DockerProvider) PruneVolumes(ctx context.Context) (types.VolumesPruneReport, error) {
	return d.cli.VolumesPrune(ctx, filters.Args{})
}

// --- System ---

func (d *DockerProvider) SystemDiskUsage(ctx context.Context) (types.DiskUsage, error) {
	return d.cli.DiskUsage(ctx, types.DiskUsageOptions{})
}

// PruneBuildCache clears unused build cache. All=true is deliberately not set:
// the daemon then also removes in-use records, and a build running on this host
// would lose its intermediate layers mid-flight.
func (d *DockerProvider) PruneBuildCache(ctx context.Context) (types.BuildCachePruneReport, error) {
	rep, err := d.cli.BuildCachePrune(ctx, types.BuildCachePruneOptions{})
	if err != nil {
		return types.BuildCachePruneReport{}, err
	}
	if rep == nil {
		return types.BuildCachePruneReport{}, nil
	}
	return *rep, nil
}

func (d *DockerProvider) WatchEvents(ctx context.Context) (<-chan protocol.ContainerEvent, <-chan error) {
	eventsCh := make(chan protocol.ContainerEvent, 100)
	errsCh := make(chan error, 1)

	dockerEvents, dockerErrs := d.cli.Events(ctx, types.EventsOptions{})

	go func() {
		defer close(eventsCh)
		defer close(errsCh)
		for {
			select {
			case <-ctx.Done():
				return
			case err := <-dockerErrs:
				if err != nil {
					errsCh <- err
				}
				return
			case event := <-dockerEvents:
				if forwardedDockerEventType(string(event.Type)) {
					var eventTs time.Time
					if event.TimeNano > 0 {
						eventTs = time.Unix(0, event.TimeNano)
					} else if event.Time > 0 {
						eventTs = time.Unix(event.Time, 0)
					} else {
						eventTs = time.Now()
					}

					eventsCh <- protocol.ContainerEvent{
						Type:          string(event.Type),
						ContainerID:   event.Actor.ID,
						ContainerName: event.Actor.Attributes["name"],
						Action:        string(event.Action),
						Timestamp:     eventTs,
						Attributes:    event.Actor.Attributes,
					}
				}
			}
		}
	}()

	return eventsCh, errsCh
}

// Capabilities reports what the Docker provider supports. Compose and image
// scanning shell out to the docker CLI, so they are reported by its presence.
func (d *DockerProvider) Capabilities(ctx context.Context) map[string]protocol.Capability {
	caps := dockerAPICapabilities("native", binaryOnPath("docker"))
	caps[protocol.CapSwarmServices] = d.swarmServicesCapability(ctx)
	return caps
}

func (d *DockerProvider) Close() error {
	return d.cli.Close()
}
