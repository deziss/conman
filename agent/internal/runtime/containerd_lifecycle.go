package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"

	containerd "github.com/containerd/containerd/v2/client"
	"github.com/containerd/containerd/v2/core/containers"
	"github.com/containerd/containerd/v2/pkg/cio"
	"github.com/containerd/errdefs"
	"github.com/containerd/typeurl/v2"
	"github.com/docker/docker/api/types/container"
	specs "github.com/opencontainers/runtime-spec/specs-go"
)

// defaultStopTimeout is Docker's default grace period for stop and restart.
const defaultStopTimeout = 10 * time.Second

// killWait bounds how long remove or a forced stop waits for SIGKILL to land.
const killWait = 10 * time.Second

// stopTimeout returns the grace period for a stop request in seconds.
func stopTimeout(timeout *int) time.Duration {
	if timeout == nil {
		return defaultStopTimeout
	}
	if *timeout < 0 {
		return killWait
	}
	return time.Duration(*timeout) * time.Second
}

// logCreatorFor picks the log destination for a task being started. nerdctl's
// log URI wins, then conman's own label, else output is discarded. The agent
// never creates FIFOs that it owns, because they hang after an agent restart.
func logCreatorFor(labels map[string]string) (cio.Creator, error) {
	for _, key := range []string{labelNerdctlLogURI, labelConmanLogURI} {
		raw := labels[key]
		if raw == "" {
			continue
		}
		u, err := url.Parse(raw)
		if err != nil {
			return nil, fmt.Errorf("invalid %s label: %w", key, err)
		}
		return cio.LogURI(u), nil
	}
	return cio.NullIO, nil
}

// signalNames maps the names the UI and the Docker CLI send to signals.
var signalNames = map[string]syscall.Signal{
	"HUP": syscall.SIGHUP, "INT": syscall.SIGINT, "QUIT": syscall.SIGQUIT,
	"KILL": syscall.SIGKILL, "USR1": syscall.SIGUSR1, "USR2": syscall.SIGUSR2,
	"PIPE": syscall.SIGPIPE, "ALRM": syscall.SIGALRM, "TERM": syscall.SIGTERM,
	"CHLD": syscall.SIGCHLD, "CONT": syscall.SIGCONT, "STOP": syscall.SIGSTOP,
	"TSTP": syscall.SIGTSTP, "WINCH": syscall.SIGWINCH,
}

// parseSignal accepts "", a name with or without SIG, or a number. Empty means
// SIGKILL, the Docker default for kill.
func parseSignal(s string) (syscall.Signal, error) {
	s = strings.TrimSpace(strings.ToUpper(s))
	if s == "" {
		return syscall.SIGKILL, nil
	}
	if n, err := strconv.Atoi(s); err == nil {
		if n <= 0 || n > 64 {
			return 0, fmt.Errorf("invalid signal number %d", n)
		}
		return syscall.Signal(n), nil
	}
	name := strings.TrimPrefix(s, "SIG")
	if sig, ok := signalNames[name]; ok {
		return sig, nil
	}
	return 0, fmt.Errorf("unknown signal %q", s)
}

// taskOf returns the container's task, or nil when it has never been started.
func taskOf(ctx context.Context, ctr containerd.Container) (containerd.Task, error) {
	t, err := ctr.Task(ctx, nil)
	if err != nil {
		if errdefs.IsNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	return t, nil
}

// stopTask sends SIGTERM, waits up to timeout, then SIGKILL, and deletes the
// task. The wait channel is taken before the signal so a fast exit is not lost.
func stopTask(ctx context.Context, task containerd.Task, timeout time.Duration) error {
	waitCh, err := task.Wait(ctx)
	if err != nil {
		return err
	}
	if err := task.Kill(ctx, syscall.SIGTERM); err != nil && !errdefs.IsNotFound(err) {
		return err
	}
	select {
	case <-waitCh:
	case <-time.After(timeout):
		if err := task.Kill(ctx, syscall.SIGKILL); err != nil && !errdefs.IsNotFound(err) {
			return err
		}
		select {
		case <-waitCh:
		case <-time.After(killWait):
			return errors.New("task did not exit after SIGKILL")
		case <-ctx.Done():
			return ctx.Err()
		}
	case <-ctx.Done():
		return ctx.Err()
	}
	if _, err := task.Delete(ctx); err != nil && !errdefs.IsNotFound(err) {
		return err
	}
	return nil
}

// killTaskAndWait sends SIGKILL and waits for exit, then deletes the task.
func killTaskAndWait(ctx context.Context, task containerd.Task) error {
	return stopTask(ctx, task, 0)
}

// --- Lifecycle ---

func (c *ContainerdProvider) ContainerStart(ctx context.Context, id string) error {
	ctr, nctx, _, err := c.resolveCtx(ctx, id)
	if err != nil {
		return err
	}
	info, err := ctr.Info(nctx)
	if err != nil {
		return err
	}
	if err := c.guardOp("start", info.Labels, ""); err != nil {
		return err
	}
	if task, err := taskOf(nctx, ctr); err != nil {
		return err
	} else if task != nil {
		if st, err := task.Status(nctx); err == nil && string(st.Status) == "running" {
			return nil
		}
		// A stale, stopped task blocks NewTask; clear it first.
		if _, err := task.Delete(nctx); err != nil && !errdefs.IsNotFound(err) {
			return fmt.Errorf("clear stopped task: %w", err)
		}
	}
	creator, err := logCreatorFor(info.Labels)
	if err != nil {
		return err
	}
	task, err := ctr.NewTask(nctx, creator)
	if err != nil {
		return err
	}
	if err := task.Start(nctx); err != nil {
		_, _ = task.Delete(nctx)
		return err
	}
	return nil
}

func (c *ContainerdProvider) ContainerStop(ctx context.Context, id string, timeout *int) error {
	ctr, nctx, _, err := c.resolveCtx(ctx, id)
	if err != nil {
		return err
	}
	info, err := ctr.Info(nctx)
	if err != nil {
		return err
	}
	if err := c.guardOp("stop", info.Labels, ""); err != nil {
		return err
	}
	return c.stopContainer(nctx, ctr, timeout)
}

func (c *ContainerdProvider) stopContainer(nctx context.Context, ctr containerd.Container, timeout *int) error {
	task, err := taskOf(nctx, ctr)
	if err != nil || task == nil {
		return err
	}
	return stopTask(nctx, task, stopTimeout(timeout))
}

func (c *ContainerdProvider) ContainerRestart(ctx context.Context, id string, timeout *int) error {
	ctr, nctx, _, err := c.resolveCtx(ctx, id)
	if err != nil {
		return err
	}
	info, err := ctr.Info(nctx)
	if err != nil {
		return err
	}
	if err := c.guardOp("restart", info.Labels, ""); err != nil {
		return err
	}
	if err := c.stopContainer(nctx, ctr, timeout); err != nil {
		return err
	}
	creator, err := logCreatorFor(info.Labels)
	if err != nil {
		return err
	}
	task, err := ctr.NewTask(nctx, creator)
	if err != nil {
		return err
	}
	if err := task.Start(nctx); err != nil {
		_, _ = task.Delete(nctx)
		return err
	}
	return nil
}

func (c *ContainerdProvider) ContainerKill(ctx context.Context, id string, signal string) error {
	ctr, nctx, _, err := c.resolveCtx(ctx, id)
	if err != nil {
		return err
	}
	info, err := ctr.Info(nctx)
	if err != nil {
		return err
	}
	if err := c.guardOp("kill", info.Labels, ""); err != nil {
		return err
	}
	sig, err := parseSignal(signal)
	if err != nil {
		return err
	}
	task, err := taskOf(nctx, ctr)
	if err != nil {
		return err
	}
	if task == nil {
		return fmt.Errorf("container %s is not running", shortID(id))
	}
	return task.Kill(nctx, sig)
}

func (c *ContainerdProvider) ContainerPause(ctx context.Context, id string) error {
	return c.pauseOrResume(ctx, id, "pause")
}

func (c *ContainerdProvider) ContainerUnpause(ctx context.Context, id string) error {
	return c.pauseOrResume(ctx, id, "unpause")
}

func (c *ContainerdProvider) pauseOrResume(ctx context.Context, id, op string) error {
	ctr, nctx, _, err := c.resolveCtx(ctx, id)
	if err != nil {
		return err
	}
	info, err := ctr.Info(nctx)
	if err != nil {
		return err
	}
	if err := c.guardOp(op, info.Labels, ""); err != nil {
		return err
	}
	task, err := taskOf(nctx, ctr)
	if err != nil {
		return err
	}
	if task == nil {
		return fmt.Errorf("container %s is not running", shortID(id))
	}
	if op == "pause" {
		return task.Pause(nctx)
	}
	return task.Resume(nctx)
}

// RemoveContainer removes a container. A running or paused container needs
// force, which kills it first; the task is deleted before the container, and
// the snapshot is cleaned up with it.
func (c *ContainerdProvider) RemoveContainer(ctx context.Context, id string, force bool) error {
	ctr, nctx, _, err := c.resolveCtx(ctx, id)
	if err != nil {
		return err
	}
	info, err := ctr.Info(nctx)
	if err != nil {
		return err
	}
	if err := c.guardOp("remove", info.Labels, ""); err != nil {
		return err
	}
	task, err := taskOf(nctx, ctr)
	if err != nil {
		return err
	}
	if task != nil {
		st, statusErr := task.Status(nctx)
		live := statusErr == nil && (string(st.Status) == "running" || string(st.Status) == "paused" || string(st.Status) == "pausing")
		switch {
		case live && !force:
			return fmt.Errorf("container %s is %s; stop it or remove with force", shortID(id), canonicalContainerdState(string(st.Status)))
		case live:
			if err := killTaskAndWait(nctx, task); err != nil {
				return fmt.Errorf("kill before remove: %w", err)
			}
		default:
			if _, err := task.Delete(nctx); err != nil && !errdefs.IsNotFound(err) {
				return err
			}
		}
	}
	return ctr.Delete(nctx, containerd.WithSnapshotCleanup)
}

// ContainerUpdate changes resource limits on a running task and persists them
// in the container spec, so they survive a restart.
func (c *ContainerdProvider) ContainerUpdate(ctx context.Context, id string, cfg container.UpdateConfig) (container.ContainerUpdateOKBody, error) {
	ctr, nctx, _, err := c.resolveCtx(ctx, id)
	if err != nil {
		return container.ContainerUpdateOKBody{}, err
	}
	info, err := ctr.Info(nctx)
	if err != nil {
		return container.ContainerUpdateOKBody{}, err
	}
	if err := c.guardOp("update", info.Labels, ""); err != nil {
		return container.ContainerUpdateOKBody{}, err
	}
	res := linuxResourcesFromConfig(cfg.Resources)
	if task, err := taskOf(nctx, ctr); err != nil {
		return container.ContainerUpdateOKBody{}, err
	} else if task != nil {
		if err := task.Update(nctx, containerd.WithResources(res)); err != nil {
			return container.ContainerUpdateOKBody{}, err
		}
	}
	err = ctr.Update(nctx, func(_ context.Context, _ *containerd.Client, cr *containers.Container) error {
		var spec specs.Spec
		if cr.Spec == nil {
			return errors.New("container has no spec")
		}
		if err := json.Unmarshal(cr.Spec.GetValue(), &spec); err != nil {
			return fmt.Errorf("decode spec: %w", err)
		}
		if spec.Linux == nil {
			spec.Linux = &specs.Linux{}
		}
		spec.Linux.Resources = mergeResources(spec.Linux.Resources, res)
		anyVal, err := typeurl.MarshalAny(&spec)
		if err != nil {
			return err
		}
		cr.Spec = anyVal
		return nil
	})
	if err != nil {
		return container.ContainerUpdateOKBody{}, err
	}
	return container.ContainerUpdateOKBody{}, nil
}

// mergeResources overlays the fields set in update onto existing limits.
func mergeResources(existing, update *specs.LinuxResources) *specs.LinuxResources {
	if existing == nil {
		return update
	}
	if update.Memory != nil {
		existing.Memory = update.Memory
	}
	if update.CPU != nil {
		if existing.CPU == nil {
			existing.CPU = &specs.LinuxCPU{}
		}
		if update.CPU.Shares != nil {
			existing.CPU.Shares = update.CPU.Shares
		}
		if update.CPU.Quota != nil {
			existing.CPU.Quota = update.CPU.Quota
		}
		if update.CPU.Period != nil {
			existing.CPU.Period = update.CPU.Period
		}
		if update.CPU.Cpus != "" {
			existing.CPU.Cpus = update.CPU.Cpus
		}
	}
	if update.Pids != nil {
		existing.Pids = update.Pids
	}
	return existing
}

// linuxResourcesFromConfig maps the Docker resource shape to OCI linux resources.
func linuxResourcesFromConfig(r container.Resources) *specs.LinuxResources {
	out := &specs.LinuxResources{}
	if r.Memory > 0 {
		lim := r.Memory
		out.Memory = &specs.LinuxMemory{Limit: &lim}
		if r.MemorySwap != 0 {
			sw := r.MemorySwap
			out.Memory.Swap = &sw
		}
	}
	if r.CPUShares > 0 || r.CPUQuota != 0 || r.CPUPeriod != 0 || r.CpusetCpus != "" {
		out.CPU = &specs.LinuxCPU{}
		if r.CPUShares > 0 {
			sh := uint64(r.CPUShares)
			out.CPU.Shares = &sh
		}
		if r.CPUQuota != 0 {
			q := r.CPUQuota
			out.CPU.Quota = &q
		}
		if r.CPUPeriod != 0 {
			p := uint64(r.CPUPeriod)
			out.CPU.Period = &p
		}
		out.CPU.Cpus = r.CpusetCpus
	}
	if r.PidsLimit != nil && *r.PidsLimit != 0 {
		p := *r.PidsLimit
		out.Pids = &specs.LinuxPids{Limit: p}
	}
	return out
}

// resourcesFromSpec maps OCI linux resources back to the Docker shape for inspect.
func resourcesFromSpec(r *specs.LinuxResources) container.Resources {
	var out container.Resources
	if r.Memory != nil && r.Memory.Limit != nil {
		out.Memory = *r.Memory.Limit
	}
	if r.Memory != nil && r.Memory.Swap != nil {
		out.MemorySwap = *r.Memory.Swap
	}
	if r.CPU != nil {
		if r.CPU.Shares != nil {
			out.CPUShares = int64(*r.CPU.Shares)
		}
		if r.CPU.Quota != nil {
			out.CPUQuota = *r.CPU.Quota
		}
		if r.CPU.Period != nil {
			out.CPUPeriod = int64(*r.CPU.Period)
		}
		out.CpusetCpus = r.CPU.Cpus
	}
	if r.Pids != nil {
		p := r.Pids.Limit
		out.PidsLimit = &p
	}
	return out
}

// ContainerTop lists the processes of the container's task from the host
// process table. psArgs are ignored: containerd has no ps.
func (c *ContainerdProvider) ContainerTop(ctx context.Context, id string, psArgs []string) (container.ContainerTopOKBody, error) {
	ctr, nctx, _, err := c.resolveCtx(ctx, id)
	if err != nil {
		return container.ContainerTopOKBody{}, err
	}
	task, err := taskOf(nctx, ctr)
	if err != nil {
		return container.ContainerTopOKBody{}, err
	}
	if task == nil {
		return container.ContainerTopOKBody{}, fmt.Errorf("container %s is not running", shortID(id))
	}
	pids, err := task.Pids(nctx)
	if err != nil {
		return container.ContainerTopOKBody{}, err
	}
	body := container.ContainerTopOKBody{Titles: []string{"PID", "CMD"}}
	for _, p := range pids {
		body.Processes = append(body.Processes, []string{strconv.FormatUint(uint64(p.Pid), 10), procCmdline(p.Pid)})
	}
	return body, nil
}

// procCmdline reads /proc/<pid>/cmdline, returning "" when the process is gone.
func procCmdline(pid uint32) string {
	raw, err := os.ReadFile("/proc/" + strconv.FormatUint(uint64(pid), 10) + "/cmdline")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(strings.ReplaceAll(strings.TrimRight(string(raw), "\x00"), "\x00", " "))
}
