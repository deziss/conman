package runtime

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"

	"conman-agent/internal/paths"
	"conman-agent/pkg/protocol"

	containerd "github.com/containerd/containerd/v2/client"
	"github.com/containerd/containerd/v2/pkg/namespaces"
	"github.com/containerd/errdefs"
	"github.com/shirou/gopsutil/v3/cpu"
	"github.com/shirou/gopsutil/v3/host"
	"github.com/shirou/gopsutil/v3/mem"
)

// DefaultContainerdSocket is used when RUNTIME_TYPE=containerd has no socket.
// On Windows containerd serves a named pipe, not a unix socket, and containerd's
// own dialer strips the npipe:// scheme before calling DialPipe.
var DefaultContainerdSocket = paths.ContainerdSocket()

// DefaultContainerdFIFODir holds the FIFOs used by exec sessions. It must be
// bind-mounted when the agent runs in a container. Empty on Windows, where
// containerd's cio uses named pipes and ignores the directory.
var DefaultContainerdFIFODir = paths.FIFODir()

// DefaultLogDir is where conman's own binary:// log driver writes json-file
// logs (CONMAN_AGENT_LOG_DIR).
var DefaultLogDir = paths.LogDir()

// Kubernetes container-operation policies (K8S_CONTAINER_OPS).
const (
	K8sOpsOps     = "ops"
	K8sOpsObserve = "observe"
)

// ErrAmbiguousContainer means a container ID exists in more than one watched
// containerd namespace and the caller did not say which one (?ns=). HTTP
// handlers map it to 409 Conflict.
var ErrAmbiguousContainer = errors.New("container id exists in more than one namespace; specify the namespace")

// ContainerdOptions configures the containerd provider.
type ContainerdOptions struct {
	// SocketPath is the containerd gRPC socket. Empty means DefaultContainerdSocket.
	SocketPath string
	// Namespaces is the explicit list of watched namespaces. Empty (or "*")
	// means discover every namespace on the host except Excluded.
	Namespaces []string
	// Excluded lists namespaces skipped during discovery (moby, buildkit when
	// Docker shares the host).
	Excluded []string
	// FIFODir is used for exec streams. Empty means DefaultContainerdFIFODir.
	FIFODir string
	// LogDir is the conman log driver output directory. Empty means DefaultLogDir.
	LogDir string
	// K8sOps is "ops" (default) or "observe".
	K8sOps string
	// ProtectedNamespaces are Kubernetes namespaces whose containers cannot be
	// stopped or killed through conman.
	ProtectedNamespaces []string
	// DataRoot is nerdctl's data root (NERDCTL_DATA_ROOT). Empty means
	// NERDCTL_DATA_ROOT from the environment, else /var/lib/nerdctl.
	DataRoot string
	// CNIConfDir holds the CNI conflists (CNI_CONF_DIR). Empty means the
	// environment value, else /etc/cni/net.d.
	CNIConfDir string
	// LogDriverBinary is the executable containerd runs as conman's log driver.
	// Empty disables the conman log URI (containers keep nerdctl or NullIO logging).
	LogDriverBinary string
}

// ContainerdProvider implements ContainerRuntime for containerd. It watches one
// or more containerd namespaces and keeps a container-ID to namespace index so
// the id-only agent API keeps working.
type ContainerdProvider struct {
	client  *containerd.Client
	opts    ContainerdOptions
	cri     *criClient
	stats   *statsState
	nsIndex map[string]string
	names   map[string]string
	mu      sync.Mutex
	protect map[string]bool
}

var _ ContainerRuntime = (*ContainerdProvider)(nil)

// NewContainerdProvider connects to containerd via Unix socket.
func NewContainerdProvider(opts ContainerdOptions) (*ContainerdProvider, error) {
	opts.SocketPath = strings.TrimPrefix(opts.SocketPath, "unix://")
	if opts.SocketPath == "" {
		opts.SocketPath = DefaultContainerdSocket
	}
	if opts.FIFODir == "" {
		opts.FIFODir = DefaultContainerdFIFODir
	}
	if opts.LogDir == "" {
		opts.LogDir = DefaultLogDir
	}
	if opts.K8sOps == "" {
		opts.K8sOps = K8sOpsOps
	}
	if opts.DataRoot == "" {
		opts.DataRoot = envOr("NERDCTL_DATA_ROOT", defaultNerdctlDataRoot)
	}
	if opts.CNIConfDir == "" {
		opts.CNIConfDir = envOr("CNI_CONF_DIR", defaultCNIConfDir)
	}
	if opts.K8sOps != K8sOpsOps && opts.K8sOps != K8sOpsObserve {
		return nil, fmt.Errorf("K8S_CONTAINER_OPS must be %q or %q, got %q", K8sOpsOps, K8sOpsObserve, opts.K8sOps)
	}
	// "*" is the same as an empty list: discover.
	var explicit []string
	for _, ns := range opts.Namespaces {
		ns = strings.TrimSpace(ns)
		if ns == "" || ns == "*" {
			explicit = nil
			break
		}
		explicit = append(explicit, ns)
	}
	opts.Namespaces = explicit

	client, err := containerd.New(opts.SocketPath)
	if err != nil {
		return nil, fmt.Errorf("failed to create containerd client: %w", err)
	}
	protect := map[string]bool{}
	for _, ns := range opts.ProtectedNamespaces {
		if ns = strings.TrimSpace(ns); ns != "" {
			protect[ns] = true
		}
	}
	return &ContainerdProvider{
		client:  client,
		opts:    opts,
		cri:     newCRIClient(opts.SocketPath),
		stats:   newStatsState(),
		nsIndex: map[string]string{},
		names:   map[string]string{},
		protect: protect,
	}, nil
}

// watchedNamespaces returns the namespaces the provider operates on. With an
// explicit list it is that list; otherwise every namespace containerd reports
// minus the excluded ones.
func (c *ContainerdProvider) watchedNamespaces(ctx context.Context) ([]string, error) {
	if len(c.opts.Namespaces) > 0 {
		return append([]string(nil), c.opts.Namespaces...), nil
	}
	all, err := c.client.NamespaceService().List(ctx)
	if err != nil {
		return nil, fmt.Errorf("list containerd namespaces: %w", err)
	}
	excluded := map[string]bool{}
	for _, ns := range c.opts.Excluded {
		excluded[ns] = true
	}
	var out []string
	for _, ns := range all {
		if !excluded[ns] {
			out = append(out, ns)
		}
	}
	sort.Strings(out)
	if len(out) == 0 {
		out = []string{namespaces.Default}
	}
	return out, nil
}

// nsOf returns the namespace on ctx, for logging.
func nsOf(ctx context.Context) string {
	ns, err := namespaces.NamespaceRequired(ctx)
	if err != nil {
		return ""
	}
	return ns
}

// nsCtx scopes ctx to ns.
func nsCtx(ctx context.Context, ns string) context.Context {
	return namespaces.WithNamespace(ctx, ns)
}

// shortID returns at most the first 12 characters of an ID without panicking
// on shorter inputs.
func shortID(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

// resolve finds a container by ID and returns it with a namespace-scoped
// context. A namespace on ctx (WithNamespace) is used as-is. Otherwise the
// cached id-to-namespace index is tried, then every watched namespace; an ID in
// more than one namespace is ErrAmbiguousContainer.
func (c *ContainerdProvider) resolve(ctx context.Context, id string) (containerd.Container, string, error) {
	if ns, ok := NamespaceFromContext(ctx); ok {
		ctr, err := c.client.LoadContainer(nsCtx(ctx, ns), id)
		if err != nil {
			return nil, "", err
		}
		return ctr, ns, nil
	}

	c.mu.Lock()
	cached, hit := c.nsIndex[id]
	c.mu.Unlock()
	if hit {
		if ctr, err := c.client.LoadContainer(nsCtx(ctx, cached), id); err == nil {
			return ctr, cached, nil
		}
	}

	watched, err := c.watchedNamespaces(ctx)
	if err != nil {
		return nil, "", err
	}
	var found []string
	hits := map[string]containerd.Container{}
	for _, ns := range watched {
		ctr, err := c.client.LoadContainer(nsCtx(ctx, ns), id)
		if err != nil {
			if errdefs.IsNotFound(err) {
				continue
			}
			return nil, "", err
		}
		found = append(found, ns)
		hits[ns] = ctr
	}
	ns, err := pickNamespace(id, found)
	if err != nil {
		return nil, "", err
	}
	c.setIndex(id, ns)
	return hits[ns], ns, nil
}

// pickNamespace resolves the namespaces a container ID was found in. Zero
// matches is not-found; more than one is ErrAmbiguousContainer, because the
// caller must then say which namespace it means.
func pickNamespace(id string, found []string) (string, error) {
	switch len(found) {
	case 0:
		return "", fmt.Errorf("container %s: %w", id, errdefs.ErrNotFound)
	case 1:
		return found[0], nil
	default:
		return "", fmt.Errorf("%w: %s is in %s", ErrAmbiguousContainer, shortID(id), strings.Join(found, ", "))
	}
}

func (c *ContainerdProvider) setIndex(id, ns string) {
	c.mu.Lock()
	c.nsIndex[id] = ns
	c.mu.Unlock()
}

// setName caches a container's display name for event attribution.
func (c *ContainerdProvider) setName(id, name string) {
	c.mu.Lock()
	c.names[id] = name
	c.mu.Unlock()
}

// resolveCtx returns the namespace-scoped context for a container found by
// resolve, so follow-up calls on the same container hit the same namespace.
func (c *ContainerdProvider) resolveCtx(ctx context.Context, id string) (containerd.Container, context.Context, string, error) {
	ctr, ns, err := c.resolve(ctx, id)
	if err != nil {
		return nil, nil, "", err
	}
	return ctr, nsCtx(ctx, ns), ns, nil
}

// --- Lifecycle & Info ---

func (c *ContainerdProvider) Ping(ctx context.Context) error {
	serving, err := c.client.IsServing(ctx)
	if err != nil {
		return err
	}
	if !serving {
		return fmt.Errorf("containerd is not serving")
	}
	return nil
}

func (c *ContainerdProvider) Info(ctx context.Context) (*protocol.HostInfo, error) {
	ver, err := c.client.Version(ctx)
	if err != nil {
		return nil, err
	}
	watched, err := c.watchedNamespaces(ctx)
	if err != nil {
		return nil, err
	}

	info := &protocol.HostInfo{
		RuntimeType:    "containerd",
		RuntimeVersion: ver.Version,
		Namespace:      strings.Join(watched, ","),
		StorageDriver:  "overlayfs", // default snapshotter
	}

	if h, err := host.Info(); err == nil {
		info.Hostname = h.Hostname
		info.OS = h.OS + " " + h.PlatformVersion
		info.Architecture = h.KernelArch
		info.KernelVersion = h.KernelVersion
	}
	if cpus, err := cpu.Counts(true); err == nil {
		info.CPUs = cpus
	}
	if m, err := mem.VirtualMemory(); err == nil {
		info.MemoryTotal = int64(m.Total)
	}

	for _, ns := range watched {
		if containers, err := c.client.Containers(nsCtx(ctx, ns)); err == nil {
			info.ContainerCount += len(containers)
		}
		if images, err := c.client.ListImages(nsCtx(ctx, ns)); err == nil {
			info.ImageCount += len(images)
		}
	}

	// Every containerd namespace on the host; the server groups by these.
	if names, err := c.client.NamespaceService().List(ctx); err == nil {
		info.Namespaces = names
	}
	info.Capabilities = c.capabilities(ctx)
	info.DockerVersion = "containerd " + ver.Version
	return info, nil
}

func (c *ContainerdProvider) ServerVersion(ctx context.Context) (string, error) {
	ver, err := c.client.Version(ctx)
	if err != nil {
		return "", err
	}
	return ver.Version, nil
}

func (c *ContainerdProvider) Close() error {
	c.cri.close()
	return c.client.Close()
}

// --- Kubernetes ownership guard ---

// isKubeletOwned reports whether a container was created by the kubelet, which
// re-creates it if conman changes its state.
func isKubeletOwned(labels map[string]string) bool {
	return labels["io.kubernetes.container.name"] != "" || labels["io.kubernetes.pod.uid"] != ""
}

// guardOp decides whether op may run on a container with these labels and
// namespace. It returns an error wrapping ErrNotSupported with the reason when
// the policy forbids it.
func (c *ContainerdProvider) guardOp(op string, labels map[string]string, ns string) error {
	if !isKubeletOwned(labels) {
		return nil
	}
	podNS := labels["io.kubernetes.pod.namespace"]
	if c.opts.K8sOps == K8sOpsObserve {
		switch op {
		case "exec", "stop", "kill", "start", "restart", "remove", "pause", "unpause", "update":
			return fmt.Errorf("%w: kubelet-owned container; K8S_CONTAINER_OPS=observe allows read-only access only (use kubectl)", ErrNotSupported)
		}
	}
	if c.protect[podNS] {
		switch op {
		case "stop", "kill", "restart":
			return fmt.Errorf("%w: container is in protected Kubernetes namespace %q (K8S_PROTECTED_NAMESPACES)", ErrNotSupported, podNS)
		}
	}
	return nil
}

// envOr returns the environment value of key, or fallback when it is unset.
func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
