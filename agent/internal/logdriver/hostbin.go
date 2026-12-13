package logdriver

import (
	"fmt"
	"io"
	"os"
	"path/filepath"

	"conman-agent/internal/hostenv"
	"conman-agent/internal/paths"
)

// DefaultHostBinDir is where a containerized agent stages its own executable
// for containerd. It must be a bind mount of a host directory, because containerd
// executes the log driver in the host mount namespace.
var DefaultHostBinDir = paths.HostBinDir()

// binaryName is the staged file name.
const binaryName = "conman-agent"

// InContainer reports whether the agent's binary has to be staged into a host
// directory before containerd can execute it.
//
// CONMAN_AGENT_HOST_BIN_DIR is an explicit instruction ("stage into this host
// dir") and always wins. Otherwise this defers to internal/hostenv, which is the
// single source of truth for "am I in a container": it follows systemd's
// detect_container() precedence on Linux and, on Windows, only reports a
// container on real kubernetes evidence. The old /.dockerenv-only check was
// both too eager (the file can be baked into an image) and too blind (it never
// exists on Windows).
func InContainer() bool {
	if os.Getenv("CONMAN_AGENT_HOST_BIN_DIR") != "" {
		return true
	}
	return hostenv.InContainer()
}

// StageLogDriver returns the path containerd should execute for conman's log
// driver. Outside a container that is this executable. Inside one, the
// executable is copied to hostDir (default DefaultHostBinDir), which must be a
// host bind mount, and the copy's path is returned.
func StageLogDriver(hostDir string) (string, error) {
	self, err := os.Executable()
	if err != nil {
		return "", err
	}
	if !InContainer() {
		return self, nil
	}
	if hostDir == "" {
		hostDir = DefaultHostBinDir
	}
	if err := os.MkdirAll(hostDir, 0o755); err != nil {
		return "", fmt.Errorf("create host bin dir %s: %w", hostDir, err)
	}
	dst := filepath.Join(hostDir, binaryName)
	if err := copyExecutable(self, dst); err != nil {
		return "", fmt.Errorf("stage log driver into %s (is it a host bind mount?): %w", hostDir, err)
	}
	return dst, nil
}

// copyExecutable writes src to dst atomically with mode 0755. The temp file is
// created beside dst so the rename never crosses a filesystem.
func copyExecutable(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".conman-agent-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := io.Copy(tmp, in); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpName, 0o755); err != nil {
		return err
	}
	return os.Rename(tmpName, dst)
}
