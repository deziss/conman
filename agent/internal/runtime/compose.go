package runtime

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

// composeBaseFileName is the manifest a stack directory always holds.
const composeBaseFileName = "docker-compose.yml"

// dockerCompose runs compose through a CLI: `docker compose` for Docker and
// Podman, `nerdctl compose` for containerd (with the socket and namespace pinned
// as global flags).
type dockerCompose struct {
	bin    string
	prefix []string
	// missing, when set, is the ErrNotSupported reason reported if bin is not on
	// the host PATH. Used for nerdctl, which is optional.
	missing string
}

// NewDockerComposeRunner returns the ComposeRunner backed by `docker compose`.
// Podman uses the same runner through the docker CLI.
func NewDockerComposeRunner() ComposeRunner {
	return &dockerCompose{bin: "docker", prefix: []string{}}
}

// NewNerdctlComposeRunner returns the ComposeRunner backed by the host
// `nerdctl compose`, pinned to the containerd socket and one namespace.
func NewNerdctlComposeRunner(socket, namespace string) ComposeRunner {
	return &dockerCompose{bin: "nerdctl", prefix: []string{"--address", socket, "--namespace", namespace}, missing: "nerdctl is not installed on the agent host"}
}

var _ ComposeRunner = (*dockerCompose)(nil)

func (c *dockerCompose) run(ctx context.Context, p ComposeProject, subcommand ...string) ([]byte, error) {
	if c.missing != "" {
		if _, err := exec.LookPath(c.bin); err != nil {
			return nil, fmt.Errorf("%w: compose needs %s", ErrNotSupported, c.missing)
		}
	}
	args := append([]string{}, c.prefix...)
	args = append(args, "compose")
	if p.Name != "" {
		args = append(args, "-p", p.Name)
	}
	args = append(args, p.Global...)
	args = append(args, subcommand...)

	cmd := exec.CommandContext(ctx, c.bin, args...)
	cmd.Dir = p.Dir
	return cmd.CombinedOutput()
}

func (c *dockerCompose) Up(ctx context.Context, p ComposeProject, opts ComposeUpOptions) ([]byte, error) {
	sub := []string{"up", "-d"}
	if opts.RemoveOrphans {
		sub = append(sub, "--remove-orphans")
	}
	if opts.NoBuild {
		sub = append(sub, "--no-build")
	}
	if opts.Service != "" {
		sub = append(sub, opts.Service)
	}
	return c.run(ctx, p, sub...)
}

func (c *dockerCompose) Down(ctx context.Context, p ComposeProject) ([]byte, error) {
	return c.run(ctx, p, "down")
}

func (c *dockerCompose) Restart(ctx context.Context, p ComposeProject) ([]byte, error) {
	return c.run(ctx, p, "restart")
}

func (c *dockerCompose) Ps(ctx context.Context, p ComposeProject) ([]byte, error) {
	return c.run(ctx, p, "ps", "-a", "--format", "json")
}

// Scale persists the replica count in the stack's override file and converges
// the one service. The manifest must be valid for scaling (see
// ValidateScaleTarget). If compose fails, the override is restored.
func (c *dockerCompose) Scale(ctx context.Context, p ComposeProject, service string, replicas int) ([]byte, error) {
	if err := ValidateCLIPositional("service", service); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrScaleInvalid, err)
	}
	base := filepath.Join(p.Dir, composeBaseFileName)
	if f := firstComposeFile(p.Global); f != "" {
		base = f
	}
	raw, err := os.ReadFile(base)
	if err != nil {
		return nil, fmt.Errorf("read compose file: %w", err)
	}
	if err := ValidateScaleTarget(raw, service); err != nil {
		return nil, err
	}

	restore, err := WriteScaleOverride(p.Dir, service, replicas)
	if err != nil {
		return nil, err
	}
	overridePath := filepath.Join(p.Dir, ScaleOverrideFileName)
	if !hasComposeFile(p.Global, overridePath) {
		global := p.Global
		if len(global) == 0 {
			global = []string{"-f", base}
		}
		p.Global = append(append([]string{}, global...), "-f", overridePath)
	}
	out, err := c.Up(ctx, p, ComposeUpOptions{RemoveOrphans: true, NoBuild: true, Service: service})
	if err != nil {
		_ = restore()
		return out, err
	}
	return out, nil
}

// firstComposeFile returns the value of the first -f argument, if any.
func firstComposeFile(global []string) string {
	for i := 0; i+1 < len(global); i++ {
		if global[i] == "-f" {
			return global[i+1]
		}
	}
	return ""
}

func hasComposeFile(global []string, file string) bool {
	for i := 0; i+1 < len(global); i++ {
		if global[i] == "-f" && global[i+1] == file {
			return true
		}
	}
	return false
}

// unsupportedCompose is the ComposeRunner for runtimes with no compose path.
type unsupportedCompose struct {
	runtime string
	reason  string
}

var _ ComposeRunner = (*unsupportedCompose)(nil)

func (u *unsupportedCompose) err(op string) error {
	return fmt.Errorf("%w: compose %s is not available on %s: %s", ErrNotSupported, op, u.runtime, u.reason)
}

func (u *unsupportedCompose) Up(context.Context, ComposeProject, ComposeUpOptions) ([]byte, error) {
	return nil, u.err("up")
}

func (u *unsupportedCompose) Down(context.Context, ComposeProject) ([]byte, error) {
	return nil, u.err("down")
}

func (u *unsupportedCompose) Restart(context.Context, ComposeProject) ([]byte, error) {
	return nil, u.err("restart")
}

func (u *unsupportedCompose) Ps(context.Context, ComposeProject) ([]byte, error) {
	return nil, u.err("ps")
}

func (u *unsupportedCompose) Scale(context.Context, ComposeProject, string, int) ([]byte, error) {
	return nil, u.err("scale")
}

// NewComposeRunner picks the compose implementation for a runtime type. The
// containerd runner needs the host nerdctl and is chosen by the agent, which
// knows the socket and namespace; without it containerd has no compose path.
func NewComposeRunner(t RuntimeType) ComposeRunner {
	if t == RuntimeContainerd {
		return &unsupportedCompose{runtime: "containerd", reason: "it needs nerdctl on the agent host (not found)"}
	}
	return NewDockerComposeRunner()
}
