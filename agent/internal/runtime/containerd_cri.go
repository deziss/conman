package runtime

import (
	"context"
	"strings"
	"sync"
	"time"

	runtimeapi "k8s.io/cri-api/pkg/apis/runtime/v1"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
)

// criNamespace is the containerd namespace the CRI plugin manages.
const criNamespace = "k8s.io"

// criClient is a read-only CRI RuntimeService client over the containerd
// socket. Only ContainerStatus (log_path) and Version (presence probe) are
// used. A gRPC Unimplemented answer means the CRI plugin is disabled, as on
// Docker's containerd.io packages, and is reported as absence, not an error.
type criClient struct {
	socket string

	once sync.Once
	conn *grpc.ClientConn
	rt   runtimeapi.RuntimeServiceClient

	mu     sync.Mutex
	absent bool
}

func newCRIClient(socket string) *criClient {
	return &criClient{socket: socket}
}

func (c *criClient) service() (runtimeapi.RuntimeServiceClient, error) {
	var err error
	c.once.Do(func() {
		var conn *grpc.ClientConn
		conn, err = grpc.NewClient("unix://"+c.socket, grpc.WithTransportCredentials(insecure.NewCredentials()))
		if err != nil {
			return
		}
		c.conn = conn
		c.rt = runtimeapi.NewRuntimeServiceClient(conn)
	})
	return c.rt, err
}

func (c *criClient) isAbsent() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.absent
}

func (c *criClient) markAbsent(err error) bool {
	if status.Code(err) == codes.Unimplemented {
		c.mu.Lock()
		c.absent = true
		c.mu.Unlock()
		return true
	}
	return false
}

// available probes the CRI plugin with a Version call.
func (c *criClient) available(ctx context.Context) bool {
	if c.isAbsent() {
		return false
	}
	rt, err := c.service()
	if err != nil {
		return false
	}
	cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if _, err := rt.Version(cctx, &runtimeapi.VersionRequest{}); err != nil {
		c.markAbsent(err)
		return false
	}
	return true
}

// logPath returns the kubelet log file for a CRI container, or "" when CRI is
// absent or does not know the container.
func (c *criClient) logPath(ctx context.Context, id string) string {
	if c.isAbsent() {
		return ""
	}
	rt, err := c.service()
	if err != nil {
		return ""
	}
	cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	resp, err := rt.ContainerStatus(cctx, &runtimeapi.ContainerStatusRequest{ContainerId: id})
	if err != nil {
		c.markAbsent(err)
		return ""
	}
	if resp.GetStatus() == nil {
		return ""
	}
	return resp.GetStatus().GetLogPath()
}

// restartCount returns the CRI restart count, or -1 when unknown.
func (c *criClient) restartCount(ctx context.Context, id string) int {
	if c.isAbsent() {
		return -1
	}
	rt, err := c.service()
	if err != nil {
		return -1
	}
	cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	resp, err := rt.ContainerStatus(cctx, &runtimeapi.ContainerStatusRequest{ContainerId: id})
	if err != nil {
		c.markAbsent(err)
		return -1
	}
	return int(resp.GetStatus().GetMetadata().GetAttempt())
}

func (c *criClient) close() {
	if c.conn != nil {
		_ = c.conn.Close()
	}
}

// isCRIContainer reports whether a container is kubelet-managed, the only kind
// the CRI plugin knows about.
func isCRIContainer(ns string, labels map[string]string) bool {
	return ns == criNamespace || strings.TrimSpace(labels[labelK8sContainer]) != ""
}
