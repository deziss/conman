package installer

import (
	"fmt"

	"conman-agent/internal/engine"
)

// EnginePlan builds the steps that put an OCI runtime engine on a Linux host.
//
// It exists because containerd's release archive does not contain one. The
// archive ships bin/containerd, bin/ctr and bin/containerd-shim-runc-v2, and
// that last file is a ttrpc listener which fork/execs an engine binary that
// nothing installed. A containerd-only install therefore serves its socket and
// fails every container with "exec: runc: executable file not found in $PATH".
// The endpoint check that used to end the install passes happily while this is
// true, so the failure was invisible.
//
// Returns nil (not an error) when there is nothing to do: Windows, where every
// OCI engine is a Linux binary and the real engine is the OS-provided Host
// Compute Service reached through containerd-shim-runhcs-v1; or a host that
// already has the selected engine, where reusing it is smaller and matches what
// the operator's other tooling uses.
// engineDecision reports the engine this host needs and whether we must install
// it. Shared by the plan and the recorder so "did we install it?" can never
// drift from what the plan actually did — a recorder that claimed "installed"
// for a binary already on the host would record a version we did not place.
//
// needed is false on Windows (no OCI engine has a Windows build), when the
// selected engine is already on PATH (reuse what Docker, Podman, k3s or a distro
// package installed), and when a previous conman install put it in binDir.
func engineDecision(o Options) (e engine.Engine, needed bool, err error) {
	o = o.withDefaults()
	if o.GOOS != "linux" {
		return engine.Engine{}, false, nil
	}
	e, err = engine.Selected(o.GOOS, o.GOARCH)
	if err != nil {
		return engine.Engine{}, false, err
	}
	if engine.OnPath(e.Binary, o.LookPath) != "" {
		return e, false, nil
	}
	if _, err := statFile(engineBinPath(o, e)); err == nil {
		return e, false, nil
	}
	return e, true, nil
}

// engineBinDir is where conman's downloaded engine lands. Defaulting to the same
// bin directory as containerd itself keeps the shim's PATH lookup working
// without every call site having to pass an explicit path.
func engineBinDir(o Options) string {
	o = o.withDefaults()
	if o.EngineBinDir != "" {
		return o.EngineBinDir
	}
	return joinPath(o.InstallPrefix, "bin")
}

// engineBinPath mirrors the joinPath rule the plan uses: forward slashes always,
// because the path is for a Linux host even when the plan is built on Windows.
func engineBinPath(o Options, e engine.Engine) string {
	return joinPath(engineBinDir(o), e.Binary)
}

func EnginePlan(o Options) ([]Step, error) {
	o = o.withDefaults()
	e, needed, err := engineDecision(o)
	if err != nil || !needed {
		return nil, err
	}

	digest := e.SHA256(o.GOARCH)
	if digest == "" {
		return nil, fmt.Errorf("no pinned SHA-256 for %s %s: refusing to install an unverified engine binary", e.Name, o.GOARCH)
	}
	url, err := e.URL(o.GOARCH)
	if err != nil {
		return nil, err
	}
	asset, err := e.AssetName(o.GOARCH)
	if err != nil {
		return nil, err
	}

	dl := joinPath(o.TempDir, asset)
	// Into the same bin directory as containerd itself, which is already on the
	// shim's PATH. Installing it anywhere else would need every task creation to
	// pass an explicit binary path.
	binDir := o.EngineBinDir
	if binDir == "" {
		binDir = joinPath(o.InstallPrefix, "bin")
	}

	return []Step{
		{Stage: "engine", Message: fmt.Sprintf("Downloading %s %s", e.Name, e.Version),
			Args: []string{"curl", "-fsSL", "-o", dl, url}},
		{Stage: "engine", Message: "Verifying the engine binary against the pinned digest",
			VerifyPath: dl, VerifySHA256: digest},
		// install(1) rather than cp + chmod: it sets the mode atomically, so
		// there is no window where a multi-megabyte binary sits on a shared
		// host world-executable.
		{Stage: "engine", Message: "Installing " + e.Name + " into " + binDir,
			Args: []string{"install", "-m", "0755", "-D", dl, joinPath(binDir, e.Binary)}},
		// --version, not a container: it proves the bytes we verified are a real
		// executable for this CPU with its loader satisfied, which is what a
		// truncated download, a wrong-arch asset or a missing shared library all
		// look like. It deliberately does not claim a container can start, so the
		// message says exactly what was checked. Absolute paths, because the
		// agent's PATH is not guaranteed to include the install prefix yet.
		{Stage: "engine", Message: e.Name + " is executable on this host (version probe)",
			Args: []string{joinPath(binDir, e.Binary), "--version"}},
	}, nil
}
