package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"conman-agent/pkg/protocol"

	containerd "github.com/containerd/containerd/v2/client"
	"github.com/containerd/containerd/v2/core/containers"
	"github.com/containerd/errdefs"
	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/mount"
	"github.com/docker/docker/api/types/network"
	specs "github.com/opencontainers/runtime-spec/specs-go"
)

// Labels and annotations written by nerdctl, CRI (kubelet) and conman.
const (
	labelCRIKind        = "io.cri-containerd.kind"
	labelK8sContainer   = "io.kubernetes.container.name"
	labelK8sPodName     = "io.kubernetes.pod.name"
	labelK8sPodNS       = "io.kubernetes.pod.namespace"
	labelK8sPodUID      = "io.kubernetes.pod.uid"
	annoK8sRestartCount = "io.kubernetes.container.restartCount"
	labelNerdctlName    = "nerdctl/name"
	labelNerdctlPorts   = "nerdctl/ports"
	labelNerdctlNets    = "nerdctl/networks"
	labelNerdctlIP      = "nerdctl/ip"
	labelNerdctlState   = "nerdctl/state-dir"
	labelNerdctlLogURI  = "nerdctl/log-uri"
	labelConmanLogURI   = "io.conman.log-uri"
)

// containerdRecord is one container as read from containerd, with its
// namespace and current task state.
type containerdRecord struct {
	ctr   containerd.Container
	info  containers.Container
	ns    string
	state string
	pid   uint32
	spec  *specs.Spec
}

// containerdState maps the task state to the canonical vocabulary.
func (c *ContainerdProvider) recordState(nsCtx context.Context, ctr containerd.Container) (string, uint32) {
	task, err := ctr.Task(nsCtx, nil)
	if err != nil {
		// No task means the container was created but never started.
		return "created", 0
	}
	st, err := task.Status(nsCtx)
	if err != nil {
		return "unknown", 0
	}
	return canonicalContainerdState(string(st.Status)), task.Pid()
}

// loadRecord reads one container. withSpec controls whether the OCI spec is
// decoded; listing skips it unless the restart count is needed.
func (c *ContainerdProvider) loadRecord(ctx context.Context, ctr containerd.Container, ns string) (*containerdRecord, error) {
	nctx := nsCtx(ctx, ns)
	info, err := ctr.Info(nctx)
	if err != nil {
		return nil, err
	}
	state, pid := c.recordState(nctx, ctr)
	return &containerdRecord{ctr: ctr, info: info, ns: ns, state: state, pid: pid}, nil
}

// specOf returns the decoded OCI spec, cached on the record.
func (r *containerdRecord) specOf(ctx context.Context) *specs.Spec {
	if r.spec != nil {
		return r.spec
	}
	if s, err := r.ctr.Spec(nsCtx(ctx, r.ns)); err == nil {
		r.spec = s
	}
	return r.spec
}

// scan lists every watched namespace. Sandboxes become Pods; everything else is
// a container. The ID-to-namespace index is refreshed as a side effect.
func (c *ContainerdProvider) scan(ctx context.Context) ([]*containerdRecord, []protocol.Pod, error) {
	watched, err := c.watchedNamespaces(ctx)
	if err != nil {
		return nil, nil, err
	}
	var (
		records  []*containerdRecord
		pods     []protocol.Pod
		firstErr error
	)
	for _, ns := range watched {
		list, err := c.client.Containers(nsCtx(ctx, ns))
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		for _, ctr := range list {
			rec, err := c.loadRecord(ctx, ctr, ns)
			if err != nil {
				continue
			}
			c.setIndex(rec.info.ID, ns)
			c.setName(rec.info.ID, containerName(rec.info.Labels, rec.info.ID))
			if rec.info.Labels[labelCRIKind] == "sandbox" {
				pods = append(pods, podFromRecord(rec))
				continue
			}
			records = append(records, rec)
		}
	}
	if len(records) == 0 && len(pods) == 0 && firstErr != nil {
		return nil, nil, firstErr
	}
	// Link containers to their pod sandbox by pod UID (the kubelet copies pod
	// labels onto the sandbox only).
	podByUID := map[string]int{}
	for i, p := range pods {
		if p.UID != "" {
			podByUID[p.UID] = i
		}
	}
	for _, rec := range records {
		if uid := rec.info.Labels[labelK8sPodUID]; uid != "" {
			if i, ok := podByUID[uid]; ok {
				pods[i].ContainerIDs = append(pods[i].ContainerIDs, rec.info.ID)
			}
		}
	}
	sort.SliceStable(pods, func(i, j int) bool { return pods[i].ID < pods[j].ID })
	return records, pods, nil
}

func podFromRecord(rec *containerdRecord) protocol.Pod {
	return protocol.Pod{
		ID:        rec.info.ID,
		Name:      rec.info.Labels[labelK8sPodName],
		Namespace: rec.info.Labels[labelK8sPodNS],
		UID:       rec.info.Labels[labelK8sPodUID],
		State:     rec.state,
		Kind:      "cri",
		Labels:    rec.info.Labels,
	}
}

// ListPods reports CRI pod sandboxes in every watched namespace. The agent
// reports them as protocol Pods; they are never listed as containers.
func (c *ContainerdProvider) ListPods(ctx context.Context) ([]protocol.Pod, error) {
	_, pods, err := c.scan(ctx)
	return pods, err
}

// --- Containers ---

// containerName is nerdctl/name, then the CRI container name, then a short ID.
func containerName(labels map[string]string, id string) string {
	if n := labels[labelNerdctlName]; n != "" {
		return n
	}
	if n := labels[labelK8sContainer]; n != "" {
		return n
	}
	return shortID(id)
}

// toProtocolContainer converts a record. ImageID is the target digest of the
// image, looked up by name in the record's namespace.
func (c *ContainerdProvider) toProtocolContainer(ctx context.Context, rec *containerdRecord, imageDigests map[string]string) protocol.Container {
	labels := rec.info.Labels
	out := protocol.Container{
		ID:          rec.info.ID,
		Name:        containerName(labels, rec.info.ID),
		Image:       rec.info.Image,
		ImageID:     rec.info.Image,
		Created:     rec.info.CreatedAt.Unix(),
		State:       rec.state,
		Status:      rec.state,
		Labels:      labels,
		Namespace:   rec.ns,
		NetworkMode: "host",
	}
	key := rec.ns + "/" + rec.info.Image
	if d, ok := imageDigests[key]; ok {
		out.ImageID = d
	} else if img, err := c.client.GetImage(nsCtx(ctx, rec.ns), rec.info.Image); err == nil {
		out.ImageID = img.Target().Digest.String()
		imageDigests[key] = out.ImageID
	}

	spec := rec.specOf(ctx)
	if spec != nil {
		if spec.Process != nil {
			out.Command = strings.Join(spec.Process.Args, " ")
		}
		out.Mounts = mountsFromSpec(spec)
		if n := restartCountOf(spec); n > 0 {
			out.RestartCount = n
		}
		out.NetworkMode = networkModeOf(spec, labels)
		out.Networks = parseNetworks(labels[labelNerdctlNets])
	}
	out.Ports = portsFromLabel(labels[labelNerdctlPorts])
	if len(out.Ports) == 0 {
		// Current nerdctl does not write nerdctl/ports; the real port
		// mappings live in its per-container network-config.json.
		out.Ports = portsFromNetworkConfig(labels[labelNerdctlState])
	}
	out.IPAddress = labels[labelNerdctlIP]
	if pod := labels[labelK8sPodUID]; pod != "" {
		out.PodName = labels[labelK8sPodName]
		out.PodID = pod
	}
	return out
}

func restartCountOf(spec *specs.Spec) int {
	if spec == nil || spec.Annotations == nil {
		return 0
	}
	n, err := strconv.Atoi(spec.Annotations[annoK8sRestartCount])
	if err != nil {
		return 0
	}
	return n
}

// networkModeOf returns the nerdctl network name, "host" when the container
// has no network namespace of its own, or "default" for a CNI-less container.
func networkModeOf(spec *specs.Spec, labels map[string]string) string {
	if nets := parseNetworks(labels[labelNerdctlNets]); len(nets) > 0 {
		return nets[0]
	}
	if spec.Linux == nil {
		return "host"
	}
	for _, ns := range spec.Linux.Namespaces {
		if ns.Type == specs.NetworkNamespace {
			return "default"
		}
	}
	return "host"
}

func parseNetworks(raw string) []string {
	if raw == "" {
		return nil
	}
	var nets []string
	if err := json.Unmarshal([]byte(raw), &nets); err != nil {
		return nil
	}
	return nets
}

// mountsFromSpec maps OCI mounts (skipping the implicit /proc, /dev, ... ones
// that every container gets) to the Docker-shaped Mount type.
func mountsFromSpec(spec *specs.Spec) []protocol.Mount {
	var out []protocol.Mount
	for _, m := range spec.Mounts {
		if isSystemMount(m.Destination) {
			continue
		}
		mt := protocol.Mount{
			Type:        m.Type,
			Source:      m.Source,
			Destination: m.Destination,
			Mode:        strings.Join(m.Options, ","),
			RW:          true,
		}
		if m.Type == "bind" || m.Type == "rbind" {
			mt.Type = "bind"
		}
		for _, o := range m.Options {
			if o == "ro" {
				mt.RW = false
			}
		}
		out = append(out, mt)
	}
	return out
}

func isSystemMount(dst string) bool {
	switch dst {
	case "/proc", "/dev", "/dev/pts", "/dev/shm", "/dev/mqueue", "/sys", "/sys/fs/cgroup", "/etc/hosts", "/etc/resolv.conf", "/etc/hostname":
		return true
	}
	return false
}

// portsFromLabel decodes nerdctl/ports, a JSON list of CNI port mappings.
func portsFromLabel(raw string) []protocol.Port {
	if raw == "" {
		return nil
	}
	var mappings []struct {
		HostIP        string `json:"hostIP"`
		HostPort      int    `json:"hostPort"`
		ContainerPort int    `json:"containerPort"`
		Protocol      string `json:"protocol"`
	}
	if err := json.Unmarshal([]byte(raw), &mappings); err != nil {
		return nil
	}
	ports := make([]protocol.Port, 0, len(mappings))
	for _, m := range mappings {
		proto := m.Protocol
		if proto == "" {
			proto = "tcp"
		}
		ports = append(ports, protocol.Port{
			IP:          m.HostIP,
			PrivatePort: uint16(m.ContainerPort),
			PublicPort:  uint16(m.HostPort),
			Type:        proto,
		})
	}
	return ports
}

// portsFromNetworkConfig reads nerdctl's per-container network-config.json
// (found under the nerdctl/state-dir label). Current nerdctl releases do not
// populate the nerdctl/ports label, so this file is the only place the
// published host ports are recorded. The HostIP is preserved so a bind to a
// specific address is shown instead of the usual 0.0.0.0.
func portsFromNetworkConfig(stateDir string) []protocol.Port {
	if stateDir == "" {
		return nil
	}
	raw, err := os.ReadFile(filepath.Join(stateDir, "network-config.json"))
	if err != nil {
		return nil
	}
	var doc struct {
		PortMappings []struct {
			HostIP        string `json:"HostIP"`
			HostPort      int    `json:"HostPort"`
			ContainerPort int    `json:"ContainerPort"`
			Protocol      string `json:"Protocol"`
		} `json:"portMappings"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil
	}
	ports := make([]protocol.Port, 0, len(doc.PortMappings))
	for _, m := range doc.PortMappings {
		if m.ContainerPort == 0 {
			continue
		}
		proto := m.Protocol
		if proto == "" {
			proto = "tcp"
		}
		ports = append(ports, protocol.Port{
			IP:          m.HostIP,
			PrivatePort: uint16(m.ContainerPort),
			PublicPort:  uint16(m.HostPort),
			Type:        proto,
		})
	}
	if len(ports) == 0 {
		return nil
	}
	return ports
}

func (c *ContainerdProvider) ListContainers(ctx context.Context, all bool) ([]protocol.Container, error) {
	records, _, err := c.scan(ctx)
	if err != nil {
		return nil, err
	}
	digests := map[string]string{}
	result := make([]protocol.Container, 0, len(records))
	for _, rec := range records {
		if !all && rec.state != "running" {
			continue
		}
		result = append(result, c.toProtocolContainer(ctx, rec, digests))
	}
	return result, nil
}

func (c *ContainerdProvider) InspectContainer(ctx context.Context, id string) (*protocol.Container, error) {
	ctr, nctx, ns, err := c.resolveCtx(ctx, id)
	if err != nil {
		return nil, err
	}
	rec, err := c.loadRecord(nctx, ctr, ns)
	if err != nil {
		return nil, err
	}
	out := c.toProtocolContainer(nctx, rec, map[string]string{})
	return &out, nil
}

// InspectContainerDetail synthesizes the Docker inspect shape from containerd
// state and the OCI spec, so the UI's inspect view works unchanged.
func (c *ContainerdProvider) InspectContainerDetail(ctx context.Context, id string) (types.ContainerJSON, error) {
	ctr, nctx, ns, err := c.resolveCtx(ctx, id)
	if err != nil {
		return types.ContainerJSON{}, err
	}
	rec, err := c.loadRecord(nctx, ctr, ns)
	if err != nil {
		return types.ContainerJSON{}, err
	}
	pc := c.toProtocolContainer(nctx, rec, map[string]string{})
	spec := rec.specOf(nctx)

	state := &types.ContainerState{
		Status:  rec.state,
		Running: rec.state == "running",
		Paused:  rec.state == "paused",
		Pid:     int(rec.pid),
		Dead:    rec.state == "dead",
	}
	created := rec.info.CreatedAt.UTC().Format("2006-01-02T15:04:05.999999999Z07:00")

	cfg := &container.Config{
		Image:  rec.info.Image,
		Labels: rec.info.Labels,
	}
	hc := &container.HostConfig{}
	var path string
	var args []string
	if spec != nil && spec.Process != nil {
		cfg.Env = spec.Process.Env
		cfg.Cmd = spec.Process.Args
		cfg.WorkingDir = spec.Process.Cwd
		if spec.Process.User.Username != "" {
			cfg.User = spec.Process.User.Username
		}
		if len(spec.Process.Args) > 0 {
			path = spec.Process.Args[0]
			args = spec.Process.Args[1:]
		}
	}
	if spec != nil && spec.Linux != nil && spec.Linux.Resources != nil {
		hc.Resources = resourcesFromSpec(spec.Linux.Resources)
	}
	hc.NetworkMode = container.NetworkMode(pc.NetworkMode)

	mounts := make([]types.MountPoint, 0)
	{
		for _, m := range pc.Mounts {
			mounts = append(mounts, types.MountPoint{Type: mount.Type(m.Type), Source: m.Source, Destination: m.Destination, Mode: m.Mode, RW: m.RW})
		}
	}

	base := &types.ContainerJSONBase{
		ID:           rec.info.ID,
		Created:      created,
		Path:         path,
		Args:         args,
		State:        state,
		Image:        rec.info.Image,
		Name:         "/" + pc.Name,
		RestartCount: pc.RestartCount,
		HostConfig:   hc,
		Driver:       "overlayfs",
	}
	netSettings := &types.NetworkSettings{
		Networks: map[string]*network.EndpointSettings{},
	}
	if pc.IPAddress != "" {
		netSettings.Networks[pc.NetworkMode] = &network.EndpointSettings{IPAddress: pc.IPAddress}
	}
	return types.ContainerJSON{
		ContainerJSONBase: base,
		Mounts:            mounts,
		Config:            cfg,
		NetworkSettings:   netSettings,
	}, nil
}

// --- Images ---

// imageRecord is one image summarised across namespaces.
type imageRecord struct {
	digest string
	name   string
	size   int64
	labels map[string]string
	ns     string
}

func (c *ContainerdProvider) ListImages(ctx context.Context, all bool) ([]protocol.Image, error) {
	watched, err := c.watchedNamespaces(ctx)
	if err != nil {
		return nil, err
	}
	byDigest := map[string]*protocol.Image{}
	var order []string
	for _, ns := range watched {
		nctx := nsCtx(ctx, ns)
		images, err := c.client.ListImages(nctx)
		if err != nil {
			continue
		}
		for _, img := range images {
			target := img.Target()
			size, _ := img.Size(nctx)
			d := target.Digest.String()
			p, ok := byDigest[d]
			if !ok {
				p = &protocol.Image{
					ID:          d,
					RepoDigests: []string{d},
					Size:        size,
					Labels:      img.Labels(),
				}
				byDigest[d] = p
				order = append(order, d)
			}
			p.RepoTags = append(p.RepoTags, img.Name())
		}
	}
	result := make([]protocol.Image, 0, len(order))
	for _, d := range order {
		result = append(result, *byDigest[d])
	}
	return result, nil
}

func (c *ContainerdProvider) InspectImage(ctx context.Context, id string) (*protocol.Image, error) {
	img, ns, err := c.findImage(ctx, id)
	if err != nil {
		return nil, err
	}
	target := img.Target()
	size, _ := img.Size(nsCtx(ctx, ns))
	return &protocol.Image{
		ID:          target.Digest.String(),
		RepoTags:    []string{img.Name()},
		RepoDigests: []string{target.Digest.String()},
		Size:        size,
		Labels:      img.Labels(),
	}, nil
}

// findImage looks an image up by name or digest across the watched namespaces
// (or the namespace pinned on ctx).
func (c *ContainerdProvider) findImage(ctx context.Context, ref string) (containerd.Image, string, error) {
	var spaces []string
	if ns, ok := NamespaceFromContext(ctx); ok {
		spaces = []string{ns}
	} else {
		w, err := c.watchedNamespaces(ctx)
		if err != nil {
			return nil, "", err
		}
		spaces = w
	}
	for _, ns := range spaces {
		img, err := c.client.GetImage(nsCtx(ctx, ns), ref)
		if err == nil {
			return img, ns, nil
		}
		if !errdefs.IsNotFound(err) {
			return nil, "", err
		}
	}
	return nil, "", fmt.Errorf("image %s: %w", ref, errdefs.ErrNotFound)
}

func (c *ContainerdProvider) RemoveImage(ctx context.Context, id string, force bool) error {
	_, ns, err := c.findImage(ctx, id)
	if err != nil {
		return err
	}
	return c.client.ImageService().Delete(nsCtx(ctx, ns), id)
}
