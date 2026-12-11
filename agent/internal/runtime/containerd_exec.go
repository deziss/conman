package runtime

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log"
	"os"
	"strings"
	"sync"
	"syscall"
	"time"

	containerd "github.com/containerd/containerd/v2/client"
	"github.com/containerd/containerd/v2/pkg/cio"
	specs "github.com/opencontainers/runtime-spec/specs-go"
)

// execSession is an interactive TTY exec. Reads come from the process output,
// writes go to its stdin, and Close kills the process.
type execSession struct {
	proc     containerd.Process
	stdinW   *io.PipeWriter
	stdoutR  *io.PipeReader
	stdoutW  *io.PipeWriter
	closeOne sync.Once
}

func (s *execSession) Read(p []byte) (int, error)  { return s.stdoutR.Read(p) }
func (s *execSession) Write(p []byte) (int, error) { return s.stdinW.Write(p) }

// Resize sets the TTY size. rows is the height and cols the width.
func (s *execSession) Resize(rows, cols uint) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return s.proc.Resize(ctx, uint32(cols), uint32(rows))
}

func (s *execSession) Close() error {
	s.closeOne.Do(func() {
		_ = s.stdinW.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = s.proc.Kill(ctx, syscall.SIGKILL)
		_, _ = s.proc.Delete(ctx)
		_ = s.stdoutW.Close()
		_ = s.stdoutR.Close()
	})
	return nil
}

// execProcessSpec clones the container's process spec for an exec: same user,
// environment and working directory, with the requested command.
func execProcessSpec(spec *specs.Spec, cmd []string, terminal bool) (*specs.Process, error) {
	if spec == nil || spec.Process == nil {
		return nil, fmt.Errorf("container has no process spec")
	}
	if len(cmd) == 0 {
		return nil, fmt.Errorf("exec needs a command")
	}
	p := *spec.Process
	p.Args = append([]string(nil), cmd...)
	p.Terminal = terminal
	p.Env = append([]string(nil), spec.Process.Env...)
	return &p, nil
}

// execFIFODir returns the FIFO directory for exec streams, creating it.
func (c *ContainerdProvider) execFIFODir() (string, error) {
	if err := os.MkdirAll(c.opts.FIFODir, 0o700); err != nil {
		return "", fmt.Errorf("create exec FIFO dir %s: %w", c.opts.FIFODir, err)
	}
	return c.opts.FIFODir, nil
}

func execID() string {
	return fmt.Sprintf("conman-exec-%d", time.Now().UnixNano())
}

// ExecInteractive starts cmd in a TTY inside the container.
func (c *ContainerdProvider) ExecInteractive(ctx context.Context, id string, cmd []string) (ExecSession, error) {
	ctr, nctx, _, err := c.resolveCtx(ctx, id)
	if err != nil {
		return nil, err
	}
	info, err := ctr.Info(nctx)
	if err != nil {
		return nil, err
	}
	if err := c.guardOp("exec", info.Labels, ""); err != nil {
		return nil, err
	}
	task, err := taskOf(nctx, ctr)
	if err != nil {
		return nil, err
	}
	if task == nil {
		return nil, fmt.Errorf("container %s is not running", shortID(id))
	}
	spec, err := ctr.Spec(nctx)
	if err != nil {
		return nil, err
	}
	proc, err := execProcessSpec(spec, cmd, true)
	if err != nil {
		return nil, err
	}
	fifoDir, err := c.execFIFODir()
	if err != nil {
		return nil, err
	}

	stdinR, stdinW := io.Pipe()
	stdoutR, stdoutW := io.Pipe()
	creator := cio.NewCreator(
		cio.WithStreams(stdinR, stdoutW, stdoutW),
		cio.WithTerminal,
		cio.WithFIFODir(fifoDir),
	)
	eid := execID()
	p, err := task.Exec(nctx, eid, proc, creator)
	if err != nil {
		_ = stdinW.Close()
		_ = stdoutW.Close()
		return nil, err
	}
	exitCh, err := p.Wait(nctx)
	if err != nil {
		_, _ = p.Delete(nctx)
		return nil, err
	}
	if err := p.Start(nctx); err != nil {
		_, _ = p.Delete(nctx)
		return nil, err
	}
	log.Printf("exec audit: container=%s namespace=%s cmd=%q tty=true", info.ID, nsOf(nctx), strings.Join(cmd, " "))

	go func() {
		<-exitCh
		_ = stdoutW.Close()
	}()
	return &execSession{proc: p, stdinW: stdinW, stdoutR: stdoutR, stdoutW: stdoutW}, nil
}

// ExecOnce runs cmd without a TTY and returns its output and exit code.
func (c *ContainerdProvider) ExecOnce(ctx context.Context, id string, cmd []string) (ExecResult, error) {
	ctr, nctx, _, err := c.resolveCtx(ctx, id)
	if err != nil {
		return ExecResult{}, err
	}
	info, err := ctr.Info(nctx)
	if err != nil {
		return ExecResult{}, err
	}
	if err := c.guardOp("exec", info.Labels, ""); err != nil {
		return ExecResult{}, err
	}
	task, err := taskOf(nctx, ctr)
	if err != nil {
		return ExecResult{}, err
	}
	if task == nil {
		return ExecResult{}, fmt.Errorf("container %s is not running", shortID(id))
	}
	spec, err := ctr.Spec(nctx)
	if err != nil {
		return ExecResult{}, err
	}
	proc, err := execProcessSpec(spec, cmd, false)
	if err != nil {
		return ExecResult{}, err
	}
	fifoDir, err := c.execFIFODir()
	if err != nil {
		return ExecResult{}, err
	}
	var stdout, stderr bytes.Buffer
	creator := cio.NewCreator(
		cio.WithStreams(bytes.NewReader(nil), &stdout, &stderr),
		cio.WithFIFODir(fifoDir),
	)
	p, err := task.Exec(nctx, execID(), proc, creator)
	if err != nil {
		return ExecResult{}, err
	}
	defer func() { _, _ = p.Delete(nctx) }()
	exitCh, err := p.Wait(nctx)
	if err != nil {
		return ExecResult{}, err
	}
	if err := p.Start(nctx); err != nil {
		return ExecResult{}, err
	}
	log.Printf("exec audit: container=%s namespace=%s cmd=%q tty=false", info.ID, nsOf(nctx), strings.Join(cmd, " "))
	var status containerd.ExitStatus
	select {
	case status = <-exitCh:
	case <-ctx.Done():
		_ = p.Kill(context.Background(), syscall.SIGKILL)
		return ExecResult{}, ctx.Err()
	}
	code, _, _ := status.Result()
	return ExecResult{ExitCode: int(code), Stdout: stdout.Bytes(), Stderr: stderr.Bytes()}, nil
}
