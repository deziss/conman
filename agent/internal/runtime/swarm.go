package runtime

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"conman-agent/pkg/protocol"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/api/types/swarm"
	"github.com/docker/docker/errdefs"
)

// Swarm reasons shown when swarm.services is unsupported on a host.
const (
	reasonSwarmNone     = "this host is not part of a Docker Swarm"
	reasonSwarmInactive = "Docker Swarm is not active on this host"
	reasonSwarmWorker   = "this host is a Swarm worker; services are managed through a manager node"
	reasonSwarmRuntime  = "Swarm services are a Docker feature; this runtime does not provide them"
)

// swarmUpdateAttempts bounds how many times a service update is retried when
// the daemon rejects it as out of sequence (another writer changed the service
// between inspect and update).
const swarmUpdateAttempts = 3

// ErrSwarmNotReplicated is returned for an operation that only applies to
// replicated services (scale), when the service is global or a job.
var ErrSwarmNotReplicated = errors.New("service is not in replicated mode")

// ErrSwarmVersionConflict is returned when a service update kept losing the
// version race after swarmUpdateAttempts tries.
var ErrSwarmVersionConflict = errors.New("service was changed concurrently; retry the request")

// SwarmRuntime is implemented by providers that manage Docker Swarm services.
// It is optional: a provider without it reports swarm.services unsupported and
// the swarm handlers answer 501. Only manager nodes can serve these calls.
type SwarmRuntime interface {
	SwarmServices(ctx context.Context) ([]protocol.SwarmService, error)
	SwarmNodes(ctx context.Context) ([]protocol.SwarmNode, error)
	SwarmServiceTasks(ctx context.Context, id string) ([]protocol.SwarmTask, error)
	ScaleSwarmService(ctx context.Context, id string, replicas int) error
	RestartSwarmService(ctx context.Context, id string) error
	RollbackSwarmService(ctx context.Context, id string) error
	SwarmServiceLogs(ctx context.Context, id string, opts LogsOptions) (LogStream, error)
}

var _ SwarmRuntime = (*DockerProvider)(nil)

// swarmServicesCapability reports whether this Docker daemon is a Swarm manager.
// Services can be listed and changed only from a manager; a worker or a daemon
// outside a swarm reports the reason.
func (d *DockerProvider) swarmServicesCapability(ctx context.Context) protocol.Capability {
	info, err := d.cli.Info(ctx)
	if err != nil {
		return no("could not read Swarm state from the Docker daemon: " + err.Error())
	}
	switch {
	case info.Swarm.LocalNodeState == swarm.LocalNodeStateInactive || info.Swarm.LocalNodeState == "":
		return no(reasonSwarmNone)
	case info.Swarm.LocalNodeState != swarm.LocalNodeStateActive:
		return no(reasonSwarmInactive)
	case !info.Swarm.ControlAvailable:
		return no(reasonSwarmWorker)
	}
	return yes("native")
}

// SwarmServices lists every service with its task counts (ServiceStatus).
func (d *DockerProvider) SwarmServices(ctx context.Context) ([]protocol.SwarmService, error) {
	services, err := d.cli.ServiceList(ctx, types.ServiceListOptions{Status: true})
	if err != nil {
		return nil, err
	}
	out := make([]protocol.SwarmService, 0, len(services))
	for _, s := range services {
		out = append(out, mapSwarmService(s))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Stack != out[j].Stack {
			return out[i].Stack < out[j].Stack
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

// SwarmNodes lists the members of the swarm. Only a manager can answer. The
// backend joins a worker to its cluster through this list, because a worker
// cannot read the cluster ID from its own daemon but does know its own node ID.
func (d *DockerProvider) SwarmNodes(ctx context.Context) ([]protocol.SwarmNode, error) {
	nodes, err := d.cli.NodeList(ctx, types.NodeListOptions{})
	if err != nil {
		return nil, err
	}
	return mapSwarmNodes(nodes), nil
}

// mapSwarmNodes translates the daemon's node list into raw protocol facts,
// ordered by hostname then id so the report is stable between ticks.
func mapSwarmNodes(nodes []swarm.Node) []protocol.SwarmNode {
	out := make([]protocol.SwarmNode, 0, len(nodes))
	for _, n := range nodes {
		out = append(out, protocol.SwarmNode{
			ID:       n.ID,
			Hostname: n.Description.Hostname,
			Role:     string(n.Spec.Role),
			State:    string(n.Status.State),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Hostname != out[j].Hostname {
			return out[i].Hostname < out[j].Hostname
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// mapSwarmService translates a Swarm service into the raw protocol fact.
func mapSwarmService(s swarm.Service) protocol.SwarmService {
	mode := swarmMode(s.Spec.Mode)
	var desired, running int
	if s.ServiceStatus != nil {
		running = int(s.ServiceStatus.RunningTasks)
		desired = int(s.ServiceStatus.DesiredTasks)
	}
	if s.Spec.Mode.Replicated != nil && s.Spec.Mode.Replicated.Replicas != nil {
		desired = int(*s.Spec.Mode.Replicated.Replicas)
	}
	image := ""
	if cs := s.Spec.TaskTemplate.ContainerSpec; cs != nil {
		image = cs.Image
	}
	out := protocol.SwarmService{
		ID:        s.ID,
		Name:      s.Spec.Name,
		Stack:     s.Spec.Labels["com.docker.stack.namespace"],
		Mode:      mode,
		Desired:   desired,
		Running:   running,
		Image:     image,
		CreatedAt: rfc3339(s.CreatedAt),
		UpdatedAt: rfc3339(s.UpdatedAt),
		Labels:    s.Spec.Labels,
	}
	if s.UpdateStatus != nil {
		out.UpdateState = string(s.UpdateStatus.State)
		out.UpdateMessage = s.UpdateStatus.Message
	}
	return out
}

func swarmMode(m swarm.ServiceMode) string {
	switch {
	case m.Replicated != nil:
		return "replicated"
	case m.Global != nil:
		return "global"
	case m.ReplicatedJob != nil:
		return "replicated-job"
	case m.GlobalJob != nil:
		return "global-job"
	}
	return ""
}

func rfc3339(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// SwarmServiceTasks lists the tasks of one service, ordered by slot.
func (d *DockerProvider) SwarmServiceTasks(ctx context.Context, id string) ([]protocol.SwarmTask, error) {
	tasks, err := d.cli.TaskList(ctx, types.TaskListOptions{
		Filters: filters.NewArgs(filters.Arg("service", id)),
	})
	if err != nil {
		return nil, err
	}
	out := make([]protocol.SwarmTask, 0, len(tasks))
	for _, t := range tasks {
		containerID := ""
		if t.Status.ContainerStatus != nil {
			containerID = t.Status.ContainerStatus.ContainerID
		}
		out = append(out, protocol.SwarmTask{
			ID:           t.ID,
			Slot:         t.Slot,
			NodeID:       t.NodeID,
			State:        string(t.Status.State),
			DesiredState: string(t.DesiredState),
			ContainerID:  containerID,
			Message:      t.Status.Message,
			Error:        t.Status.Err,
			UpdatedAt:    rfc3339(t.UpdatedAt),
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Slot != out[j].Slot {
			return out[i].Slot < out[j].Slot
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// ScaleSwarmService sets the replica count of a replicated service. Global and
// job services are rejected with ErrSwarmNotReplicated before anything changes.
func (d *DockerProvider) ScaleSwarmService(ctx context.Context, id string, replicas int) error {
	if replicas < 0 {
		return fmt.Errorf("%w: replicas must not be negative", ErrScaleInvalid)
	}
	return d.updateSwarmService(ctx, id, types.ServiceUpdateOptions{}, func(spec *swarm.ServiceSpec) error {
		if spec.Mode.Replicated == nil {
			return ErrSwarmNotReplicated
		}
		n := uint64(replicas)
		spec.Mode.Replicated.Replicas = &n
		return nil
	})
}

// RestartSwarmService forces every task to be replaced by bumping ForceUpdate.
func (d *DockerProvider) RestartSwarmService(ctx context.Context, id string) error {
	return d.updateSwarmService(ctx, id, types.ServiceUpdateOptions{}, func(spec *swarm.ServiceSpec) error {
		spec.TaskTemplate.ForceUpdate++
		return nil
	})
}

// RollbackSwarmService asks the daemon to roll the service back to its previous
// spec. The spec sent is the current one; the daemon ignores it for rollback.
func (d *DockerProvider) RollbackSwarmService(ctx context.Context, id string) error {
	return d.updateSwarmService(ctx, id, types.ServiceUpdateOptions{Rollback: "previous"}, func(*swarm.ServiceSpec) error {
		return nil
	})
}

// updateSwarmService is inspect → mutate → ServiceUpdate with the inspected
// version, retried while the daemon reports a version conflict.
func (d *DockerProvider) updateSwarmService(ctx context.Context, id string, opts types.ServiceUpdateOptions, mutate func(*swarm.ServiceSpec) error) error {
	var lastErr error
	for attempt := 0; attempt < swarmUpdateAttempts; attempt++ {
		svc, _, err := d.cli.ServiceInspectWithRaw(ctx, id, types.ServiceInspectOptions{})
		if err != nil {
			return err
		}
		spec := svc.Spec
		if err := mutate(&spec); err != nil {
			return err
		}
		_, err = d.cli.ServiceUpdate(ctx, svc.ID, svc.Version, spec, opts)
		if err == nil {
			return nil
		}
		if !isSwarmVersionConflict(err) {
			return err
		}
		lastErr = err
	}
	return fmt.Errorf("%w: %v", ErrSwarmVersionConflict, lastErr)
}

// isSwarmVersionConflict recognises the daemon's out-of-sequence rejection. Older
// daemons report it as a server error, newer ones as a conflict.
func isSwarmVersionConflict(err error) bool {
	return errdefs.IsConflict(err) || strings.Contains(err.Error(), "update out of sequence")
}

// SwarmServiceLogs streams service logs. Service log output is multiplexed the
// same way container output is, so the container log demultiplexer is reused.
func (d *DockerProvider) SwarmServiceLogs(ctx context.Context, id string, opts LogsOptions) (LogStream, error) {
	rc, err := d.cli.ServiceLogs(ctx, id, container.LogsOptions{
		ShowStdout: true,
		ShowStderr: true,
		Follow:     opts.Follow,
		Timestamps: opts.Timestamps,
		Tail:       opts.Tail,
		Since:      opts.Since,
	})
	if err != nil {
		return nil, err
	}
	return newDockerLogStream(rc, opts.Timestamps), nil
}
