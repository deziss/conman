package logdriver

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// DefaultHostBinDir is where a containerized agent stages its own executable
// for containerd. It must be a bind mount of a host directory, because containerd
// executes the log driver in the host mount namespace.
const DefaultHostBinDir = "/var/lib/conman-agent/bin"

// binaryName is the staged file name.
const binaryName = "conman-agent"

// InContainer reports whether the agent runs inside a container: /.dockerenv is
// present, or the operator set CONMAN_AGENT_HOST_BIN_DIR explicitly.
func InContainer() bool {
	if os.Getenv("CONMAN_AGENT_HOST_BIN_DIR") != "" {
		return true
	}
	_, err := os.Stat("/.dockerenv")
	return err == nil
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
