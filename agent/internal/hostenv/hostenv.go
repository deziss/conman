// Package hostenv answers one question for the whole agent: "is this process
// running directly on the host, or inside a container?".
//
// It exists because the answer decides whether conman may install containerd on
// the machine, which is an irreversible host-level change. Detection is not
// portable, so every probe is injected through Deps and the decision logic is
// pure and table-testable on any machine for both target operating systems.
//
// Why Windows is different: from user mode there is no supported Windows API
// that reports "I am inside a container". IoGetSiloParameters is the only
// reliable one and it is kernel-mode. The wcifs/bindflt registry keys are
// Start=2 on ordinary bare metal (always a false positive), fltmc needs
// elevation, /.dockerenv is never created on Windows, and Win32_ComputerSystem
// is SMBIOS-derived so containers inherit the host's value. So on Windows the
// verdict is environmental, not ontological: kubernetes evidence says container,
// a reachable containerd/docker endpoint says real host, and anything else is
// reported as unknown rather than guessed. Unknown fails closed.
//
// Linux follows systemd's detect_container() precedence, in order, so the agent
// agrees with `systemd-detect-virt --container`.
package hostenv

import (
	"os"
	"runtime"
	"strings"
)

// OverrideEnv forces the base-metal answer. Essential on Windows, where the
// platform cannot tell.
const OverrideEnv = "CONMAN_BASE_IS_METAL"

// hostPIDNSInode is the inode of the initial (host) PID namespace, as reported
// for /proc/1/ns/pid. Matches systemd's PROC_PID_INIT_INO.
const hostPIDNSInode = uint64(0xEFFFFFFC)

// Verdict is the outcome of detection. Evidence is the ordered list of probes
// that mattered; it is surfaced in the API so an operator can see why conman
// refused to install.
type Verdict struct {
	// BaseMetal is true when the agent believes it runs on the machine itself.
	BaseMetal bool
	// Known is false when the platform could not decide. When false, BaseMetal
	// is meaningless and installation must be refused.
	Known bool
	// Evidence lists each signal that contributed, human readable.
	Evidence []string
	// Reason is a one-line summary for humans and for the API.
	Reason string
}

// AllowsInstall reports whether a host-level install may even be considered.
// It fails closed: an unknown verdict is a refusal.
func (v Verdict) AllowsInstall() bool { return v.Known && v.BaseMetal }

// Deps are the injected probes. A nil field falls back to the real thing, so
// production calls Detect(Deps{}) while tests substitute every field.
type Deps struct {
	// GOOS selects the detection ruleset; defaults to runtime.GOOS.
	GOOS string
	// Stat reports file info; a missing path returns an error.
	Stat func(path string) (os.FileInfo, error)
	// ReadFile returns file contents.
	ReadFile func(path string) ([]byte, error)
	// Getenv returns an environment variable, os.LookupEnv semantics.
	Getenv func(key string) (string, bool)
	// LookPath resolves an executable.
	LookPath func(name string) (string, error)
	// PID1 reports whether this process is PID 1, the only case where the
	// `container` environment variable belongs to init itself and is therefore
	// authoritative.
	PID1 func() bool
	// PIDNSInode returns the inode of this process's PID namespace. ok=false
	// means the platform cannot report it.
	PIDNSInode func() (uint64, bool)
	// ServiceExists reports whether an OS service of that name is installed
	// (Windows service control manager; a no-op elsewhere).
	ServiceExists func(name string) bool
}

func (d Deps) withDefaults() Deps {
	if d.GOOS == "" {
		d.GOOS = runtime.GOOS
	}
	if d.Stat == nil {
		d.Stat = os.Stat
	}
	if d.ReadFile == nil {
		d.ReadFile = os.ReadFile
	}
	if d.Getenv == nil {
		d.Getenv = os.LookupEnv
	}
	if d.LookPath == nil {
		d.LookPath = func(name string) (string, error) { return "", os.ErrNotExist }
	}
	if d.PID1 == nil {
		d.PID1 = func() bool { return os.Getpid() == 1 }
	}
	if d.PIDNSInode == nil {
		d.PIDNSInode = pidNSInode
	}
	if d.ServiceExists == nil {
		d.ServiceExists = serviceExists
	}
	return d
}

// Detect classifies the current environment. It never errors: an undecidable
// environment is Verdict{Known:false}.
func Detect(deps Deps) Verdict {
	deps = deps.withDefaults()
	if v, ok := applyOverride(deps); ok {
		return v
	}
	switch deps.GOOS {
	case "windows":
		return detectWindows(deps)
	case "linux":
		return detectLinux(deps)
	}
	return Verdict{Known: false, Reason: "unsupported platform " + deps.GOOS + ": cannot tell whether this is bare metal"}
}

// applyOverride honours CONMAN_BASE_IS_METAL. Anything other than a clear
// true/false leaves the verdict unknown rather than falling back to guessing.
func applyOverride(deps Deps) (Verdict, bool) {
	raw, ok := deps.Getenv(OverrideEnv)
	if !ok {
		return Verdict{}, false
	}
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "true", "1", "yes":
		return Verdict{
			BaseMetal: true,
			Known:     true,
			Evidence:  []string{OverrideEnv + "=true"},
			Reason:    "operator override: " + OverrideEnv + " declares this a bare-metal host",
		}, true
	case "false", "0", "no":
		return Verdict{
			BaseMetal: false,
			Known:     true,
			Evidence:  []string{OverrideEnv + "=false"},
			Reason:    "operator override: " + OverrideEnv + " declares this is not a bare-metal host",
		}, true
	default:
		return Verdict{
			Known:    false,
			Evidence: []string{OverrideEnv + "=" + raw + " (not true/false, ignored)"},
			Reason:   "could not determine whether this host is bare metal",
		}, true
	}
}

// windowsK8sNamespaceFile is where a kubernetes container with a mounted
// service account (including HostProcess containers) keeps its namespace.
const windowsK8sNamespaceFile = `C:\var\run\secrets\kubernetes.io\serviceaccount\namespace`

func detectWindows(deps Deps) Verdict {
	var ev []string

	// Container evidence first: kubernetes signals are unambiguous.
	if v, ok := deps.Getenv("CONTAINER_SANDBOX_MOUNT_POINT"); ok && v != "" {
		ev = append(ev, "CONTAINER_SANDBOX_MOUNT_POINT is set (kubernetes HostProcess container)")
		return Verdict{BaseMetal: false, Known: true, Evidence: ev,
			Reason: "running inside a kubernetes HostProcess container"}
	}
	var k8sVars []string
	for _, k := range []string{"KUBERNETES_SERVICE_HOST", "KUBERNETES_SERVICE_PORT"} {
		if v, ok := deps.Getenv(k); ok && v != "" {
			k8sVars = append(k8sVars, k)
		}
	}
	if len(k8sVars) > 0 {
		ev = append(ev, "kubernetes service environment: "+strings.Join(k8sVars, ", "))
		return Verdict{BaseMetal: false, Known: true, Evidence: ev,
			Reason: "kubernetes service environment variables are present, so this is a container"}
	}
	if exists(deps, windowsK8sNamespaceFile) {
		ev = append(ev, windowsK8sNamespaceFile+" exists")
		return Verdict{BaseMetal: false, Known: true, Evidence: ev,
			Reason: "a kubernetes service account token is mounted, so this is a container"}
	}

	// Positive host evidence: a containerd or docker engine endpoint served in
	// this session means we are on a machine that hosts containers, i.e. the
	// host itself.
	for _, pipe := range []string{`\\.\pipe\containerd-containerd`, `\\.\pipe\docker_engine`} {
		if exists(deps, pipe) {
			ev = append(ev, "endpoint "+pipe+" is present")
			return Verdict{BaseMetal: true, Known: true, Evidence: ev,
				Reason: "container engine endpoint is served by this host"}
		}
	}
	if deps.ServiceExists("containerd") {
		ev = append(ev, `windows service "containerd" is installed`)
		return Verdict{BaseMetal: true, Known: true, Evidence: ev,
			Reason: "a containerd service is installed on this host"}
	}

	return Verdict{
		Known:    false,
		Evidence: append(ev, "no container or host evidence available on Windows"),
		Reason: "cannot determine whether this Windows host is bare metal; set " +
			OverrideEnv + "=true on a real host to allow the install",
	}
}

// wslMarkers identify a WSL kernel/build string. WSL counts as a container:
// containerd must not be offered there, because the Linux userspace is not the
// machine's init and systemd may not even run.
var wslMarkers = []string{"Microsoft", "WSL"}

// isContainerManagerName rejects the placeholder values several tools set.
// "oci" is deliberately rejected: tools set container=oci without running
// inside an OCI runtime, so it is not decisive on its own.
func isContainerManagerName(v string) bool {
	v = strings.ToLower(strings.TrimSpace(v))
	switch v {
	case "", "host", "oci", "none":
		return false
	}
	return true
}

func detectLinux(deps Deps) Verdict {
	var ev []string

	// 1. OpenVZ / Virtuozzo.
	for _, p := range []string{"/proc/vz", "/proc/bc"} {
		if exists(deps, p) {
			ev = append(ev, p+" exists")
			return Verdict{BaseMetal: false, Known: true, Evidence: ev,
				Reason: "OpenVZ/Virtuozzo container environment detected"}
		}
	}

	// 2. WSL counts as a container.
	for _, p := range []string{"/proc/version", "/usr/lib/os-release"} {
		b, err := deps.ReadFile(p)
		if err != nil {
			continue
		}
		s := string(b)
		for _, m := range wslMarkers {
			if strings.Contains(s, m) {
				ev = append(ev, p+" mentions "+m)
				return Verdict{BaseMetal: false, Known: true, Evidence: ev,
					Reason: "Windows Subsystem for Linux is not a bare-metal host"}
			}
		}
	}

	// 3. systemd's host-provided container manager file.
	if exists(deps, "/run/host/container-manager") {
		ev = append(ev, "/run/host/container-manager exists")
		return Verdict{BaseMetal: false, Known: true, Evidence: ev,
			Reason: "the container manager exposed a container-manager file"}
	}

	// 4. The `container` env var, but only when this process IS init: outside
	// PID 1 the variable belongs to whoever launched us, not to the environment.
	if deps.PID1() {
		if v, ok := deps.Getenv("container"); ok && v != "" {
			ev = append(ev, "container="+v+" (PID 1 environment)")
			if isContainerManagerName(v) {
				return Verdict{BaseMetal: false, Known: true, Evidence: ev,
					Reason: "init reports it runs under container manager " + v}
			}
		}
	}

	// 5. /run/systemd/container, written by systemd itself.
	if b, err := deps.ReadFile("/run/systemd/container"); err == nil {
		v := strings.TrimSpace(string(b))
		ev = append(ev, "/run/systemd/container="+v)
		if v == "host" {
			return Verdict{BaseMetal: true, Known: true, Evidence: ev,
				Reason: "systemd reports this is the host"}
		}
		if isContainerManagerName(v) {
			return Verdict{BaseMetal: false, Known: true, Evidence: ev,
				Reason: "systemd reports container environment " + v}
		}
	}

	// 6. PID 1's environment, the same signal systemd reads for a nested init.
	if b, err := deps.ReadFile("/proc/1/environ"); err == nil {
		if v, ok := environValue(string(b), "container"); ok {
			ev = append(ev, "/proc/1/environ container="+v)
			if isContainerManagerName(v) {
				return Verdict{BaseMetal: false, Known: true, Evidence: ev,
					Reason: "PID 1 environment names container manager " + v}
			}
		}
	}

	// 7. podman marker.
	if exists(deps, "/run/.containerenv") {
		ev = append(ev, "/run/.containerenv exists")
		return Verdict{BaseMetal: false, Known: true, Evidence: ev,
			Reason: "podman container marker is present"}
	}

	// 8. /.dockerenv LAST on purpose: the file can be baked into an image, so
	// trusting it first would mis-classify a host that happens to ship one.
	if exists(deps, "/.dockerenv") {
		ev = append(ev, "/.dockerenv exists")
		return Verdict{BaseMetal: false, Known: true, Evidence: ev,
			Reason: "docker container marker is present"}
	}

	// 9. PID namespace inode. Any namespace other than the kernel's initial one
	// means we are not in the host's PID namespace.
	if ino, ok := deps.PIDNSInode(); ok {
		if ino != hostPIDNSInode {
			ev = append(ev, "PID namespace inode is not the initial one")
			return Verdict{BaseMetal: false, Known: true, Evidence: ev,
				Reason: "running in a non-initial PID namespace"}
		}
		ev = append(ev, "PID namespace is the initial one")
	} else {
		ev = append(ev, "PID namespace inode unavailable")
	}

	return Verdict{BaseMetal: true, Known: true, Evidence: ev,
		Reason: "no container signals found; this looks like a bare-metal host"}
}

// environValue pulls key=value out of an NUL-separated environment blob.
func environValue(blob, key string) (string, bool) {
	for _, kv := range strings.Split(blob, "\x00") {
		if k, v, found := strings.Cut(kv, "="); found && k == key {
			return v, true
		}
	}
	return "", false
}

func exists(deps Deps, path string) bool {
	_, err := deps.Stat(path)
	return err == nil
}

// InContainer reports whether the environment is *known* to be a container.
// Unknown is reported as false here; anything gating a host-level change must
// use CanInstall, which fails closed on unknown.
func InContainer() bool {
	v := Detect(Deps{})
	return v.Known && !v.BaseMetal
}

// CanInstall reports whether conman may consider a host-level install. Fails
// closed on an unknown verdict.
func CanInstall() bool {
	return Detect(Deps{}).AllowsInstall()
}
