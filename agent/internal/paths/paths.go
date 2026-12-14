// Package paths is the single table of on-host directories the agent writes to.
//
// Every default used to be a hard-coded POSIX path. On Windows those resolve to
// a relative path under the current working directory, and one root-vs-rootless
// branch keyed on os.Geteuid() silently took the *unprivileged* path there
// because Geteuid returns -1. Each default is now derived from one of two roots:
//
//	unix:    /var/lib/conman-agent  (agent state)   /var/lib/conman  (shared)
//	windows: %ProgramData%\conman-agent             %ProgramData%\conman
//
// %ProgramData% rather than %LOCALAPPDATA% because the agent is expected to run
// as a service, possibly as an account whose profile is not the installing user's.
package paths

import (
	"os"
	"path/filepath"
	"runtime"
)

// stateRoot is the agent's own state directory: agent ID, report buffer, logs.
func stateRoot() string {
	if runtime.GOOS == "windows" {
		return filepath.Join(programData(), "conman-agent")
	}
	return "/var/lib/conman-agent"
}

// sharedRoot is the conman data root shared with the server.
func sharedRoot() string {
	if runtime.GOOS == "windows" {
		return filepath.Join(programData(), "conman")
	}
	return "/var/lib/conman"
}

func programData() string {
	if pd := os.Getenv("ProgramData"); pd != "" {
		return pd
	}
	return `C:\ProgramData`
}

// AgentIDDir is where the persisted agent identifier lives.
func AgentIDDir() string { return stateRoot() }

// BufferDir is where the offline report buffer is written.
func BufferDir() string { return stateRoot() }

// LogDir is where conman's own log-driver json-file logs are written.
func LogDir() string { return filepath.Join(stateRoot(), "logs") }

// HostBinDir is where a containerised agent stages its own executable for
// containerd's binary:// log driver.
func HostBinDir() string { return filepath.Join(stateRoot(), "bin") }

// StacksDir is the stack storage root. Privileged and rootless installs share it:
// the old Geteuid()==0 split meant a stack created by a service was invisible to
// the same agent running as a user, and on Windows Geteuid is -1, which silently
// chose the user branch even for a service install.
func StacksDir() string { return filepath.Join(sharedRoot(), "stacks") }

// ContainerdSocket is the endpoint containerd serves by default. On Linux it is
// a unix socket; on Windows containerd's default configuration is the named pipe
// \\.\pipe\containerd-containerd, and containerd's own dialer expects the
// npipe:// URL form (it strips the scheme and hands the rest to DialPipe).
func ContainerdSocket() string {
	if runtime.GOOS == "windows" {
		return "npipe:////./pipe/containerd-containerd"
	}
	return "/run/containerd/containerd.sock"
}

// ContainerdSocketProbePath is ContainerdSocket spelled the way the filesystem
// wants it. Detection has to stat the endpoint before dialling it, and on Windows
// os.Stat only understands the raw \\.\pipe\ name — the npipe:// URL form is a
// client address, and stat'ing it fails with "syntax is incorrect".
func ContainerdSocketProbePath() string {
	if runtime.GOOS == "windows" {
		return `\\.\pipe\containerd-containerd`
	}
	return ContainerdSocket()
}

// FIFODir is the directory for containerd exec FIFOs, or "" where the mechanism
// does not exist. containerd's cio uses named pipes on Windows and ignores the
// directory entirely, so "" is the honest value: creating a directory for FIFOs
// on a filesystem that has none would just be litter.
func FIFODir() string {
	if runtime.GOOS == "windows" {
		return ""
	}
	return "/run/containerd/fifo"
}

// EngineRecordPath is the file recording the engine conman installed, or "".
// It lives in the agent's own state directory rather than the bin directory:
// the agent owns this directory on every privilege level it runs at, and
// dropping bookkeeping files into /usr/local/bin would litter a directory the
// operator also maintains.
func EngineRecordPath() string {
	if runtime.GOOS == "windows" {
		return ""
	}
	return filepath.Join(stateRoot(), "oci-engine.json")
}
