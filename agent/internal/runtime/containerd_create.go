package runtime

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"strings"

	containerd "github.com/containerd/containerd/v2/client"
	"github.com/containerd/containerd/v2/pkg/oci"
	"github.com/containerd/errdefs"
	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	specs "github.com/opencontainers/runtime-spec/specs-go"
)

// reasonNativeNet explains why a native create cannot attach a bridge network.
const reasonNativeNet = "bridge networking needs the host nerdctl (CNI); without it conman only creates host-network containers"

// CreateContainer creates a container through the host nerdctl when it is
// installed, which gives CNI networking, published ports, volumes and nerdctl's
// logging. Without nerdctl it creates a host-network container natively.
func (c *ContainerdProvider) CreateContainer(ctx context.Context, spec ContainerSpec) (string, error) {
	ns := c.defaultNamespaceName(ctx)
	if bin, ok := nerdctlOnHost(); ok {
		args, err := BuildRunArgs(spec, c.logDriverURI())
		if err != nil {
			return "", err
		}
		out, err := newNerdctlCLI(bin, c.opts.SocketPath, ns).run(ctx, args...)
		if err != nil {
			return "", fmt.Errorf("nerdctl run: %w: %s", err, strings.TrimSpace(string(out)))
		}
		return lastLine(string(out)), nil
	}
	return c.createNative(ctx, ns, spec)
}

// lastLine returns the final non-empty line of command output. nerdctl prints
// the new container ID there.
func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

// createNative creates a container and its snapshot without nerdctl. It only
// supports host networking, and the task it starts later logs through the
// conman log driver.
func (c *ContainerdProvider) createNative(ctx context.Context, ns string, spec ContainerSpec) (string, error) {
	if spec.Config == nil || spec.Config.Image == "" {
		return "", fmt.Errorf("container image is required")
	}
	hc := spec.HostConfig
	if hc == nil {
		hc = &container.HostConfig{}
	}
	if mode := string(hc.NetworkMode); mode != "" && mode != "host" {
		return "", fmt.Errorf("%w: %s", ErrNotSupported, reasonNativeNet)
	}
	if hc.Privileged || len(hc.CapAdd) > 0 || len(hc.Mounts) > 0 || len(hc.PortBindings) > 0 {
		return "", fmt.Errorf("%w: privileged mode, capabilities, mounts and published ports need the host nerdctl", ErrNotSupported)
	}
	nctx := nsCtx(ctx, ns)
	img, err := c.client.GetImage(nctx, spec.Config.Image)
	if err != nil {
		if errdefs.IsNotFound(err) {
			return "", fmt.Errorf("image %s is not present on this host; pull it first", spec.Config.Image)
		}
		return "", err
	}

	id := spec.Name
	if id == "" {
		buf := make([]byte, 16)
		if _, err := rand.Read(buf); err != nil {
			return "", err
		}
		id = hex.EncodeToString(buf)
	}
	if !containerNameRE.MatchString(id) {
		return "", fmt.Errorf("invalid container name %q", id)
	}

	opts := []oci.SpecOpts{
		oci.WithImageConfig(img),
		oci.WithHostNamespace(specs.NetworkNamespace),
	}
	if len(spec.Config.Env) > 0 {
		opts = append(opts, oci.WithEnv(spec.Config.Env))
	}
	args := append(append([]string{}, spec.Config.Entrypoint...), spec.Config.Cmd...)
	if len(args) > 0 {
		opts = append(opts, oci.WithProcessArgs(args...))
	}
	if spec.Config.WorkingDir != "" {
		opts = append(opts, oci.WithProcessCwd(spec.Config.WorkingDir))
	}
	if spec.Config.User != "" {
		opts = append(opts, oci.WithUser(spec.Config.User))
	}
	if spec.Config.Tty {
		opts = append(opts, oci.WithTTY)
	}
	for _, b := range hc.Binds {
		m, err := bindMount(b)
		if err != nil {
			return "", err
		}
		opts = append(opts, oci.WithMounts([]specs.Mount{m}))
	}

	labels := map[string]string{}
	for k, v := range spec.Config.Labels {
		labels[k] = v
	}
	if spec.Name != "" {
		labels[labelNerdctlName] = spec.Name
	}
	if hc.LogConfig.Type == conmanLogDriverType && c.logDriverURI() != "" {
		labels[labelConmanLogURI] = c.logDriverURI()
	}

	if _, err := c.client.NewContainer(nctx, id,
		containerd.WithNewSnapshot(id, img),
		containerd.WithNewSpec(opts...),
		containerd.WithContainerLabels(labels),
	); err != nil {
		return "", err
	}
	return id, nil
}

// bindMount parses a "src:dst[:ro]" bind into an OCI bind mount.
func bindMount(b string) (specs.Mount, error) {
	parts := strings.Split(b, ":")
	if len(parts) < 2 || len(parts) > 3 || !filepath.IsAbs(parts[0]) || !filepath.IsAbs(parts[1]) {
		return specs.Mount{}, fmt.Errorf("bind %q must be an absolute src:dst[:ro] pair", b)
	}
	opts := []string{"rbind", "rw"}
	if len(parts) == 3 {
		switch parts[2] {
		case "ro":
			opts[1] = "ro"
		case "rw":
		default:
			return specs.Mount{}, fmt.Errorf("bind %q has unsupported option %q", b, parts[2])
		}
	}
	return specs.Mount{Source: parts[0], Destination: parts[1], Type: "bind", Options: opts}, nil
}

// PruneContainers removes stopped containers the policy allows conman to
// remove. Kubelet-owned containers are skipped through the same guard as remove.
func (c *ContainerdProvider) PruneContainers(ctx context.Context) (types.ContainersPruneReport, error) {
	report := types.ContainersPruneReport{}
	records, _, err := c.scan(ctx)
	if err != nil {
		return report, err
	}
	for _, rec := range records {
		if rec.state == "running" || rec.state == "paused" || rec.state == "restarting" {
			continue
		}
		if err := c.guardOp("remove", rec.info.Labels, rec.ns); err != nil {
			continue
		}
		id := rec.ctr.ID()
		if err := c.RemoveContainer(nsCtx(ctx, rec.ns), id, false); err != nil {
			continue
		}
		report.ContainersDeleted = append(report.ContainersDeleted, id)
	}
	return report, nil
}

// logDriverURI is the conman log URI for new containers, or "" when no driver
// binary was staged.
func (c *ContainerdProvider) logDriverURI() string {
	if c.opts.LogDriverBinary == "" {
		return ""
	}
	return binaryLogURI(c.opts.LogDriverBinary, c.opts.LogDir)
}
