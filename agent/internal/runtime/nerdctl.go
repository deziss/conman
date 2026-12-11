package runtime

import (
	"context"
	"fmt"
	"net/url"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/mount"
	"github.com/docker/go-connections/nat"
)

// nerdctlBinary is looked up on the agent host PATH. nerdctl is never bundled:
// its OCI hooks, logger and CNI plugins must run in the host mount namespace.
const nerdctlBinary = "nerdctl"

// nerdctlOnHost reports whether the host nerdctl is installed, and where.
func nerdctlOnHost() (string, bool) {
	p, err := exec.LookPath(nerdctlBinary)
	return p, err == nil
}

// nerdctlCLI runs nerdctl against one containerd socket and namespace.
type nerdctlCLI struct {
	bin       string
	socket    string
	namespace string
}

// newNerdctlCLI pins a nerdctl invocation to a socket and namespace.
func newNerdctlCLI(bin, socket, namespace string) nerdctlCLI {
	return nerdctlCLI{bin: bin, socket: socket, namespace: namespace}
}

// argv prepends the global flags that select the daemon and namespace.
func (n nerdctlCLI) argv(args ...string) []string {
	return append([]string{"--address", n.socket, "--namespace", n.namespace}, args...)
}

func (n nerdctlCLI) run(ctx context.Context, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, n.bin, n.argv(args...)...)
	return cmd.CombinedOutput()
}

// conmanLogURI is the binary:// URI that makes containerd start the conman log
// driver for a task. The driver binary is the one staged on the host, because
// containerd executes it in the host mount namespace.
func binaryLogURI(driverBin, logDir string) string {
	u := url.URL{Scheme: "binary", Path: driverBin, RawQuery: conmanLogDriverArg + "=" + url.QueryEscape(logDir)}
	return u.String()
}

// conmanLogDriverType is the HostConfig.LogConfig.Type that asks for conman's own
// binary:// log driver instead of nerdctl's logging.
const conmanLogDriverType = "conman-agent"

var containerNameRE = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)

// BuildRunArgs maps a ContainerSpec to `nerdctl run -d` arguments. Every value
// goes into a "--flag=value" token, so a value can never be parsed as a flag.
// logURI is the conman log driver URI. It becomes the io.conman.log-uri label
// only when the spec selects the conman log driver; otherwise nerdctl logs the
// container itself.
func BuildRunArgs(spec ContainerSpec, logURI string) ([]string, error) {
	cfg := spec.Config
	if cfg == nil || cfg.Image == "" {
		return nil, fmt.Errorf("container image is required")
	}
	if err := ValidateCLIPositional("image", cfg.Image); err != nil {
		return nil, err
	}
	hc := spec.HostConfig
	if hc == nil {
		hc = &container.HostConfig{}
	}

	args := []string{"run", "-d"}
	if spec.Name != "" {
		if !containerNameRE.MatchString(spec.Name) {
			return nil, fmt.Errorf("invalid container name %q", spec.Name)
		}
		args = append(args, "--name="+spec.Name)
	}
	if cfg.Hostname != "" {
		args = append(args, "--hostname="+cfg.Hostname)
	}
	if cfg.User != "" {
		args = append(args, "--user="+cfg.User)
	}
	if cfg.WorkingDir != "" {
		args = append(args, "--workdir="+cfg.WorkingDir)
	}
	if cfg.StopSignal != "" {
		args = append(args, "--stop-signal="+cfg.StopSignal)
	}
	if cfg.Tty {
		args = append(args, "-t")
	}

	for _, e := range cfg.Env {
		args = append(args, "--env="+e)
	}
	labelKeys := make([]string, 0, len(cfg.Labels))
	for k := range cfg.Labels {
		labelKeys = append(labelKeys, k)
	}
	sort.Strings(labelKeys)
	for _, k := range labelKeys {
		args = append(args, "--label="+k+"="+cfg.Labels[k])
	}
	if hc.LogConfig.Type == conmanLogDriverType && logURI != "" {
		args = append(args, "--label="+labelConmanLogURI+"="+logURI)
	}

	var entrypointRest []string
	if len(cfg.Entrypoint) > 0 {
		args = append(args, "--entrypoint="+cfg.Entrypoint[0])
		entrypointRest = cfg.Entrypoint[1:]
	}

	ports, err := portFlags(hc.PortBindings)
	if err != nil {
		return nil, err
	}
	for _, p := range ports {
		args = append(args, "--publish="+p)
	}
	for _, b := range hc.Binds {
		if strings.HasPrefix(b, "-") {
			return nil, fmt.Errorf("invalid bind %q", b)
		}
		args = append(args, "--volume="+b)
	}
	for _, m := range hc.Mounts {
		flag, err := mountFlag(m)
		if err != nil {
			return nil, err
		}
		args = append(args, "--mount="+flag)
	}

	if hc.NetworkMode != "" {
		args = append(args, "--network="+string(hc.NetworkMode))
	} else if spec.NetworkingConfig != nil {
		names := make([]string, 0, len(spec.NetworkingConfig.EndpointsConfig))
		for n := range spec.NetworkingConfig.EndpointsConfig {
			names = append(names, n)
		}
		sort.Strings(names)
		if len(names) > 0 {
			args = append(args, "--network="+names[0])
		}
	}
	for _, d := range hc.DNS {
		args = append(args, "--dns="+d)
	}
	for _, h := range hc.ExtraHosts {
		args = append(args, "--add-host="+h)
	}
	if hc.RestartPolicy.Name != "" && hc.RestartPolicy.Name != "no" {
		restart := string(hc.RestartPolicy.Name)
		if hc.RestartPolicy.MaximumRetryCount > 0 && restart == "on-failure" {
			restart += ":" + strconv.Itoa(hc.RestartPolicy.MaximumRetryCount)
		}
		args = append(args, "--restart="+restart)
	}
	if hc.Privileged {
		args = append(args, "--privileged")
	}
	for _, c := range hc.CapAdd {
		args = append(args, "--cap-add="+c)
	}
	for _, c := range hc.CapDrop {
		args = append(args, "--cap-drop="+c)
	}
	if hc.Memory > 0 {
		args = append(args, "--memory="+strconv.FormatInt(hc.Memory, 10))
	}
	if hc.NanoCPUs > 0 {
		args = append(args, "--cpus="+strconv.FormatFloat(float64(hc.NanoCPUs)/1e9, 'f', -1, 64))
	}
	if hc.CPUShares > 0 {
		args = append(args, "--cpu-shares="+strconv.FormatInt(hc.CPUShares, 10))
	}
	if hc.LogConfig.Type != "" && hc.LogConfig.Type != conmanLogDriverType {
		args = append(args, "--log-driver="+hc.LogConfig.Type)
	}

	args = append(args, cfg.Image)
	if len(entrypointRest) > 0 || len(cfg.Cmd) > 0 {
		args = append(args, append(entrypointRest, cfg.Cmd...)...)
	}
	return args, nil
}

// portFlags renders port bindings as nerdctl -p values:
// [hostIP:]hostPort:containerPort[/proto], or containerPort[/proto] for a
// random host port.
func portFlags(bindings nat.PortMap) ([]string, error) {
	var out []string
	keys := make([]string, 0, len(bindings))
	for p := range bindings {
		keys = append(keys, string(p))
	}
	sort.Strings(keys)
	for _, k := range keys {
		port := nat.Port(k)
		cp := port.Port()
		proto := port.Proto()
		if cp == "" {
			return nil, fmt.Errorf("invalid container port %q", k)
		}
		suffix := cp
		if proto != "" && proto != "tcp" {
			suffix += "/" + proto
		}
		for _, b := range bindings[port] {
			switch {
			case b.HostPort == "" && b.HostIP == "":
				out = append(out, suffix)
			case b.HostIP == "":
				out = append(out, b.HostPort+":"+suffix)
			default:
				out = append(out, b.HostIP+":"+b.HostPort+":"+suffix)
			}
		}
	}
	return out, nil
}

// mountFlag renders one mount.Mount as the --mount key=value list nerdctl takes.
func mountFlag(m mount.Mount) (string, error) {
	if m.Target == "" {
		return "", fmt.Errorf("mount target is required")
	}
	switch m.Type {
	case mount.TypeBind, mount.TypeVolume, mount.TypeTmpfs:
	default:
		return "", fmt.Errorf("unsupported mount type %q", m.Type)
	}
	parts := []string{"type=" + string(m.Type), "dst=" + m.Target}
	if m.Source != "" {
		parts = append(parts, "src="+m.Source)
	}
	if m.ReadOnly {
		parts = append(parts, "ro")
	}
	return strings.Join(parts, ","), nil
}
