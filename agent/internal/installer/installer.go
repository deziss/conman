// Package installer plans and runs the host-level containerd bootstrap.
//
// Two rules shape it. First, the command sequence is a pure function that
// returns argv, so the exact install plan is unit-tested without ever touching a
// machine; a thin executor runs the result. Second, every gate is explicit and
// returns its own human-readable reason, because a refused install has to be
// explainable from the UI.
//
// Nothing here reboots. Where a reboot is needed the plan reports it and stops.
package installer

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"

	"conman-agent/internal/engine"
	"conman-agent/internal/hostenv"
)

// Version is the containerd release this build installs. It is pinned because
// an unreviewed "latest" would let an upstream release silently change what
// gets written to a production host.
const Version = "v2.4.3"

// Checksums are the SHA-256 of the release archives for Version, taken from the
// .sha256sum assets containerd publishes next to each tarball. They are required,
// not advisory: without one the download path is refused, because an unverified
// archive fetched over HTTPS and then executed as root is a supply-chain
// vulnerability on the host. Re-read these from the release page whenever
// Version changes.
const (
	SHA256Linux   = "6dd3ba14eaf09019fc38e75a37943f1465d042044587919e3423214775c46f3c"
	SHA256Windows = "5bfd01a0f19604b6d8e06cdeeed5bb9add98eb72c3dc1a13533d0f35ce673966"
)

// BootstrapEnv is the operator opt-in. Default OFF: nothing in this package
// runs unless it is set to true.
const BootstrapEnv = "CONMAN_CONTAINERD_BOOTSTRAP"

// LinuxSockets are the containerd endpoints conman recognises, including the
// k3s location, which is not the default one.
var LinuxSockets = []string{"/run/containerd/containerd.sock", "/run/k3s/containerd/containerd.sock"}

// WindowsNamedPipe is the containerd endpoint on Windows. It is a named pipe,
// not a unix socket; the Go form used by clients is npipe:////./pipe/containerd-containerd.
const WindowsNamedPipe = `\\.\pipe\containerd-containerd`

// GoWindowsAddress is the containerd client address form of WindowsNamedPipe.
const GoWindowsAddress = "npipe:////./pipe/containerd-containerd"

// Step is one command in an install plan.
type Step struct {
	// Stage groups progress events; it is what the UI keys on.
	Stage string `json:"stage"`
	// Message is the human-readable description shown as the step starts.
	Message string `json:"message"`
	// Args is the exact argv: Args[0] is the program, the rest its arguments.
	// Never a shell string, so nothing the caller supplied can be re-parsed.
	Args []string `json:"-"`
	// PowerShell marks Args as a single script passed to an elevated
	// powershell.exe rather than a direct argv invocation.
	PowerShell bool `json:"-"`
	// VerifyPath/VerifySHA256, when set, make this step a native Go checksum
	// check instead of an argv invocation. The digest is kept off argv because
	// argv is echoed into the progress stream.
	VerifyPath   string `json:"-"`
	VerifySHA256 string `json:"-"`
	// ProbeEngine makes this step the native "can containerd exec an engine?"
	// check. It is native rather than argv because the answer comes from looking
	// in several places, which argv cannot express without inventing a shell.
	ProbeEngine bool `json:"-"`
	// ProbeBinDir is the directory EngineProbe checks first.
	ProbeBinDir string `json:"-"`
	// NonFatal keeps a failing step from aborting the plan. Used by checks whose
	// failure is worth reporting loudly but which must not discard a completed
	// install: the operator needs the reason more than they need a rollback.
	NonFatal bool `json:"-"`
}

// Options parameterises a plan.
type Options struct {
	GOOS   string
	GOARCH string
	// Version overrides the pinned release. Empty means Version. Test hook.
	Version string
	// PackageManager is a distro package command name; empty means use the
	// tarball. Chosen by SelectPackageManager from what exists on PATH.
	PackageManager string
	// TempDir is where the archive is downloaded. Empty means os.TempDir.
	TempDir string
	// InstallPrefix is where the tarball's bin/ and bin/containerd.service go.
	InstallPrefix string
	// EngineBinDir is where the OCI engine binary is installed. Empty means
	// InstallPrefix/bin, which is where containerd's own binaries land and is
	// therefore already on the shim's PATH.
	EngineBinDir string
	// LookPath probes PATH for an already-installed engine. nil means
	// exec.LookPath. Test hook.
	LookPath func(string) (string, error)
}

func (o Options) lookPath() func(string) (string, error) { return o.LookPath }

func (o Options) withDefaults() Options {
	if o.GOOS == "" {
		o.GOOS = runtime.GOOS
	}
	if o.GOARCH == "" {
		o.GOARCH = runtime.GOARCH
	}
	if o.Version == "" {
		o.Version = Version
	}
	if o.TempDir == "" {
		o.TempDir = os.TempDir()
	}
	if o.InstallPrefix == "" {
		o.InstallPrefix = "/usr/local"
	}
	return o
}

// ArchiveName is the release asset name for this platform. containerd's release
// *tag* carries the leading "v" but its *assets* do not
// (tag v2.4.3 ships containerd-2.4.3-linux-amd64.tar.gz), so the prefix is
// stripped here. Getting this wrong is a silent 404 on every install.
func (o Options) ArchiveName() string {
	o = o.withDefaults()
	return fmt.Sprintf("containerd-%s-%s-%s.tar.gz",
		strings.TrimPrefix(o.Version, "v"), o.GOOS, o.GOARCH)
}

// ArchiveURL is the GitHub release download for this platform.
func (o Options) ArchiveURL() string {
	o = o.withDefaults()
	return fmt.Sprintf("https://github.com/containerd/containerd/releases/download/%s/%s", o.Version, o.ArchiveName())
}

// joinPath joins a path for the *target* OS, not the machine that built the
// plan. filepath.Join on a linux plan built on Windows would emit backslashes
// into argv and break the command, so forward slashes are used everywhere:
// tar, curl and PowerShell all accept them on Windows.
func joinPath(elem ...string) string {
	return strings.Join(elem, "/")
}

// Supported reports whether a plan exists for this GOOS/GOARCH pair, based on
// what the pinned release actually publishes rather than what the platform could
// in principle run: v2.4.3 ships linux for amd64/arm64/ppc64le/riscv64/s390x but
// Windows only for amd64. There is no windows-arm64 containerd archive, so that
// combination is refused up front instead of 404ing halfway through an install.
func Supported(goos, goarch string) bool {
	switch goos {
	case "linux":
		return goarch == "amd64" || goarch == "arm64"
	case "windows":
		return goarch == "amd64"
	}
	return false
}

// PackageManagerCandidates are probed in this order; the first on PATH wins.
var PackageManagerCandidates = []string{"apt-get", "dnf", "yum", "zypper", "apk"}

// SelectPackageManager returns the first candidate present via lookPath, or "".
func SelectPackageManager(lookPath func(string) (string, error)) string {
	for _, name := range PackageManagerCandidates {
		if _, err := lookPath(name); err == nil {
			return name
		}
	}
	return ""
}

// PlanLinux returns the linux install sequence. With a package manager it is a
// two-step distro install; otherwise the pinned tarball is downloaded, verified
// and unpacked into InstallPrefix, then wired into systemd.
func PlanLinux(o Options) ([]Step, error) {
	o = o.withDefaults()
	if o.GOOS != "linux" {
		return nil, fmt.Errorf("linux plan requested for GOOS %s", o.GOOS)
	}
	if o.PackageManager != "" {
		if !knownPackageManager(o.PackageManager) {
			return nil, fmt.Errorf("unsupported package manager %q", o.PackageManager)
		}
		// The distro package is expected to pull its own OCI engine, which is
		// why this branch installs no engine of its own — but "expected" is the
		// same word the tarball branch used before it shipped a daemon that
		// could not run a single container. The probe makes the assumption
		// checkable: engine discovery happens here, and an engine conman did
		// not place is recorded by WriteEngineRecord afterwards.
		binDir := engineBinDir(o)
		return []Step{
			{Stage: "package", Message: "Installing containerd with " + o.PackageManager,
				Args: packageArgs(o.PackageManager)},
			// Non-fatal here on purpose: the distro owns this packaging decision,
			// and containerd packages normally declare runc as a dependency. A
			// probe that cannot see the file (a restricted agent PATH, an engine
			// under /usr/lib/…) should warn, not abort a package install that
			// would have worked. In the tarball branch we chose the contents, so
			// there the engine steps are fatal by construction.
			{Stage: "engine", Message: "Checking for the OCI runtime engine the package should provide",
				ProbeEngine: true, ProbeBinDir: binDir, NonFatal: true},
			{Stage: "service", Message: "Starting the containerd service",
				Args: []string{"systemctl", "enable", "--now", "containerd"}},
		}, nil
	}

	digest := o.SHA256()
	if digest == "" {
		return nil, fmt.Errorf("no pinned SHA-256 for %s: refusing to install an unverified archive", o.ArchiveName())
	}
	return planLinuxTarball(o, digest)
}

// planLinuxTarball builds the tarball sequence. The digest is a parameter so the
// exact plan is testable regardless of whether a digest is pinned in this build.
func planLinuxTarball(o Options, digest string) ([]Step, error) {
	o = o.withDefaults()
	archive := joinPath(o.TempDir, o.ArchiveName())
	svcSrc := joinPath(o.InstallPrefix, "lib", "systemd", "system", "containerd.service")
	steps := []Step{
		{Stage: "download", Message: "Downloading " + o.ArchiveURL(),
			Args: []string{"curl", "-fsSL", "-o", archive, o.ArchiveURL()}},
		{Stage: "verify", Message: "Verifying the archive checksum against the pinned digest",
			VerifyPath: archive, VerifySHA256: digest},
		{Stage: "extract", Message: "Extracting into " + o.InstallPrefix,
			Args: []string{"tar", "-xzf", archive, "-C", o.InstallPrefix}},
	}

	// The containerd tarball ships the runc *shim* but no OCI engine, so without
	// this the install produces a daemon that cannot start a container. Engine
	// steps go before the service start so the daemon's first task creation can
	// already find it. The package-manager branch above needs none of this: a
	// distro containerd package brings its own engine.
	engineSteps, err := EnginePlan(o)
	if err != nil {
		return nil, err
	}
	steps = append(steps, engineSteps...)

	steps = append(steps, []Step{
		{Stage: "service", Message: "Installing the containerd systemd unit",
			Args: []string{"install", "-m", "0644", "-D", svcSrc, "/etc/systemd/system/containerd.service"}},
		{Stage: "service", Message: "Reloading systemd",
			Args: []string{"systemctl", "daemon-reload"}},
		{Stage: "service", Message: "Enabling and starting containerd",
			Args: []string{"systemctl", "enable", "--now", "containerd"}},
	}...)
	return steps, nil
}

// SHA256 returns the pinned digest for this platform and version.
func (o Options) SHA256() string {
	o = o.withDefaults()
	if o.Version != Version {
		// Only the pinned release has a pinned digest; anything else is refused
		// rather than trusted.
		return ""
	}
	if o.GOOS == "windows" {
		return SHA256Windows
	}
	return SHA256Linux
}

func knownPackageManager(name string) bool {
	for _, c := range PackageManagerCandidates {
		if c == name {
			return true
		}
	}
	return false
}

// packageArgs maps a package manager to the argv that installs containerd
// non-interactively.
func packageArgs(name string) []string {
	switch name {
	case "apt-get":
		return []string{"apt-get", "install", "-y", "containerd"}
	case "dnf", "yum":
		return []string{name, "install", "-y", "containerd"}
	case "zypper":
		return []string{"zypper", "--non-interactive", "install", "containerd"}
	case "apk":
		return []string{"apk", "add", "--no-cache", "containerd"}
	}
	return nil
}

// PlanWindows returns the elevated PowerShell sequence that mirrors the
// documented manual install. It runs as one script per stage so that PowerShell
// constructs (pipe, Out-File, $Env:) are ours, never interpolated user input.
func PlanWindows(o Options) ([]Step, error) {
	o = o.withDefaults()
	if o.GOOS != "windows" {
		return nil, fmt.Errorf("windows plan requested for GOOS %s", o.GOOS)
	}
	digest := o.SHA256()
	if digest == "" {
		return nil, fmt.Errorf("no pinned SHA-256 for %s: refusing to install an unverified archive", o.ArchiveName())
	}
	return planWindowsWith(o, digest)
}

// planWindowsWith builds the PowerShell sequence. The digest is a parameter so
// the plan is testable regardless of whether one is pinned in this build.
func planWindowsWith(o Options, digest string) ([]Step, error) {
	o = o.withDefaults()
	archive := joinPath(o.TempDir, o.ArchiveName())
	dir := joinPath(o.TempDir, "containerd-"+o.Version)
	// The install dir is resolved inside PowerShell rather than interpolated as
	// %ProgramFiles%: cmd-style expansion does not happen in a -Command string,
	// and a single-quoted PowerShell string would not expand $Env: either.
	const preamble = "$ErrorActionPreference='Stop'; $cdir=(Join-Path $Env:ProgramFiles 'containerd'); "
	ps := func(body string) []string {
		return []string{"powershell.exe", "-NoProfile", "-ExecutionPolicy", "Bypass", "-Command", preamble + body}
	}

	return []Step{
		{Stage: "download", Message: "Downloading " + o.ArchiveURL(), PowerShell: true,
			Args: ps(fmt.Sprintf("$ProgressPreference='SilentlyContinue'; Invoke-WebRequest -Uri '%s' -OutFile '%s'", o.ArchiveURL(), archive))},
		{Stage: "verify", Message: "Verifying the archive checksum against the pinned digest",
			VerifyPath: archive, VerifySHA256: digest},
		{Stage: "extract", Message: "Extracting the archive", PowerShell: true,
			Args: ps(fmt.Sprintf("New-Item -ItemType Directory -Force -Path '%s' | Out-Null; tar -xzf '%s' -C '%s'", dir, archive, dir))},
		{Stage: "install", Message: "Copying binaries into %ProgramFiles%\\containerd", PowerShell: true,
			Args: ps(fmt.Sprintf("New-Item -ItemType Directory -Force -Path $cdir | Out-Null; Copy-Item -Path '%s\\bin' -Destination $cdir -Recurse -Force", dir))},
		{Stage: "path", Message: "Adding containerd to the machine PATH", PowerShell: true,
			Args: ps(`$p=[Environment]::GetEnvironmentVariable('Path','Machine'); if($p -notlike "*$cdir*"){[Environment]::SetEnvironmentVariable('Path', $p + ';' + $cdir, 'Machine')}`)},
		{Stage: "config", Message: "Writing the default configuration", PowerShell: true,
			Args: ps(`& (Join-Path $cdir 'containerd.exe') config default | Out-File (Join-Path $cdir 'config.toml') -Encoding ascii`)},
		{Stage: "service", Message: "Registering the containerd Windows service", PowerShell: true,
			Args: ps(`& (Join-Path $cdir 'containerd.exe') --register-service`)},
		{Stage: "service", Message: "Starting the containerd service", PowerShell: true,
			Args: ps("Start-Service containerd")},
	}, nil
}

// Plan returns the plan for the current platform.
func Plan(o Options) ([]Step, error) {
	switch o.withDefaults().GOOS {
	case "linux":
		return PlanLinux(o)
	case "windows":
		return PlanWindows(o)
	}
	return nil, fmt.Errorf("containerd cannot be installed on %s/%s", o.GOOS, o.GOARCH)
}

// FileExists reports whether p is a regular file (not a directory, not missing).
type FileExists func(p string) bool

// DefaultFileExists is the real filesystem check used in production.
func DefaultFileExists(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && !fi.IsDir()
}

// EngineProbe looks for an OCI engine binary in the places a working host has
// one, using injectable probes so the check is testable from any OS.
//
// Order matters: conman's own install dir first, then PATH. It reports what it
// found rather than what it installed, because a host may legitimately have an
// engine from a distro package, Docker, Podman or k3s.
//
// The seam is a plain FileExists rather than an os.Stat-shaped function: all
// this check can answer is yes/no, and taking an (FileInfo, error) pair invites
// a caller to hand back a nil FileInfo that then gets dereferenced.
func EngineProbe(binDir string, exists FileExists, lookPath func(string) (string, error)) (path string, found bool, missing string) {
	if exists == nil {
		exists = DefaultFileExists
	}
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	var tried []string
	for _, e := range engine.Candidates("linux", runtime.GOARCH) {
		if binDir != "" {
			p := joinPath(binDir, e.Binary)
			tried = append(tried, p)
			if exists(p) {
				return p, true, ""
			}
		}
		if p, err := lookPath(e.Binary); err == nil {
			return p, true, ""
		}
		tried = append(tried, e.Binary+" (PATH)")
	}
	return "", false, "looked for: " + strings.Join(tried, ", ")
}

// VerifyFile reports whether path's SHA-256 matches the pinned digest.
func VerifyFile(path, want string) error {
	if want == "" {
		return fmt.Errorf("no pinned checksum to verify against")
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	got := hex.EncodeToString(h.Sum(nil))
	if !strings.EqualFold(got, want) {
		return fmt.Errorf("checksum mismatch: got %s, want %s", got, want)
	}
	return nil
}

// EndpointPresent reports whether a containerd endpoint is answering on this
// machine, which is how "already installed" is decided.
func EndpointPresent() (string, bool) {
	switch runtime.GOOS {
	case "windows":
		// The pipe path is returned only when it actually exists; a caller must
		// never mistake "the path we looked at" for "the endpoint is serving".
		if _, err := os.Stat(WindowsNamedPipe); err == nil {
			return WindowsNamedPipe, true
		}
		return "", false
	case "linux":
		for _, s := range LinuxSockets {
			if fi, err := os.Stat(s); err == nil && fi.Mode()&os.ModeSocket != 0 {
				return s, true
			}
		}
		return "", false
	}
	return "", false
}

// WaitEndpoint polls until an endpoint appears or the deadline passes. Used
// after the service start, because systemd reports "active" before the socket
// is necessarily listening.
func WaitEndpoint(timeout time.Duration) (string, bool) {
	deadline := time.Now().Add(timeout)
	for {
		if where, ok := EndpointPresent(); ok {
			return where, true
		}
		if time.Now().After(deadline) {
			return "", false
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// Gate is the reason a setup request was refused, or empty when it may run.
type Gate struct {
	OK     bool
	Reason string
	// NeedsReboot marks the case where the plan cannot complete without one. A
	// gate never triggers a reboot.
	NeedsReboot bool
}

// CheckGate evaluates every precondition, in order of specificity, so each
// refusal has its own message.
func CheckGate(gate GateInputs) Gate {
	if !gate.BootstrapEnabled {
		return Gate{Reason: BootstrapEnv + " is not enabled on this host; the agent refuses to install software by default"}
	}
	if where, ok := gate.EndpointPresent(); ok {
		return Gate{Reason: "containerd is already installed and serving " + where}
	}
	v := gate.Verdict
	if !v.Known {
		return Gate{Reason: "cannot tell whether this host is bare metal: " + v.Reason}
	}
	if !v.BaseMetal {
		return Gate{Reason: "this agent is running inside a container: " + v.Reason}
	}
	if !Supported(gate.GOOS, gate.GOARCH) {
		return Gate{Reason: fmt.Sprintf("no containerd release is installed for %s/%s", gate.GOOS, gate.GOARCH)}
	}
	if !gate.Elevated {
		if gate.GOOS == "windows" {
			return Gate{Reason: "administrator elevation is required to register a service; run the agent elevated"}
		}
		return Gate{Reason: "root is required (euid 0 or passwordless sudo) to install system software"}
	}
	if gate.HomeSKU {
		return Gate{Reason: "Windows Home cannot host containers; a Pro/Enterprise SKU is required"}
	}
	if gate.FeaturesMissing {
		return Gate{Reason: "the Windows Containers / Hyper-V feature is not enabled; enabling it requires a reboot, which conman will not perform", NeedsReboot: true}
	}
	return Gate{OK: true}
}

// GateInputs are the facts CheckGate needs, injected so the gate is testable.
type GateInputs struct {
	GOOS             string
	GOARCH           string
	BootstrapEnabled bool
	Elevated         bool
	HomeSKU          bool
	FeaturesMissing  bool
	Verdict          hostenv.Verdict
	// EndpointPresent reports the currently serving containerd endpoint.
	EndpointPresent func() (string, bool)
}

// CollectGateInputs builds GateInputs from the real machine.
func CollectGateInputs() GateInputs {
	where, ok := EndpointPresent()
	in := GateInputs{
		GOOS:             runtime.GOOS,
		GOARCH:           runtime.GOARCH,
		HomeSKU:          HomeSKU(),
		FeaturesMissing:  FeaturesMissing(),
		BootstrapEnabled: strings.EqualFold(strings.TrimSpace(os.Getenv(BootstrapEnv)), "true"),
		Elevated:         hostenv.Elevated() || sudoAvailable(),
		Verdict:          hostenv.Detect(hostenv.Deps{}),
		EndpointPresent: func() (string, bool) {
			if !ok {
				return "", false
			}
			return where, true
		},
	}
	return in
}

// sudoAvailable reports whether passwordless sudo works, the non-root linux
// path. It runs a command that changes nothing.
//
// The answer is cached for sudoProbeTTL: CollectGateInputs runs on every report
// cycle, and re-spawning sudo each time to learn something that does not change
// would be a needless process every few seconds, forever.
func sudoAvailable() bool {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		return false
	}
	sudoProbeMu.Lock()
	defer sudoProbeMu.Unlock()
	if time.Now().Before(sudoProbeAt) {
		return sudoProbeOK
	}
	sudoProbeAt = time.Now().Add(sudoProbeTTL)
	sudoProbeOK = false
	if _, err := exec.LookPath("sudo"); err != nil {
		return false
	}
	sudoProbeOK = exec.Command("sudo", "-n", "true").Run() == nil
	return sudoProbeOK
}

const sudoProbeTTL = time.Minute

var (
	sudoProbeMu sync.Mutex
	sudoProbeAt time.Time
	sudoProbeOK bool
)

// SudoPrefix returns the argv prefix that gives a command root, or nil when the
// agent is already root. The gate accepts passwordless sudo as elevation, so the
// runner must actually use it or every step would die on EPERM.
func SudoPrefix() []string {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		return nil
	}
	if sudoAvailable() {
		return []string{"sudo", "-n"}
	}
	return nil
}

// Runner executes a plan. Commands are started with exec.Command using the
// plan's argv verbatim; there is no shell in the direct path.
type Runner struct {
	// Prefix is prepended to argv on linux when not root, so the plan runs
	// through sudo -n instead of failing.
	Prefix []string
	// EngineExists and EngineLookPath are the probes an engine step consults.
	// nil means the real filesystem and the real PATH, which is what production
	// wants. They are fields rather than hardcoded calls because the answer a
	// probe gives depends on the machine running the code: a test that wants to
	// assert "no engine here" cannot do so on a host that has one, and GitHub's
	// runners ship crun, runc and containerd. Tests were failing there for
	// exactly that reason.
	EngineExists   FileExists
	EngineLookPath func(string) (string, error)
}

// Run executes every step, emitting progress through emit. It stops at the
// first failure and returns it.
func (r Runner) Run(steps []Step, emit func(stage, status, message string)) error {
	for _, s := range steps {
		emit(s.Stage, "start", s.Message)
		if s.ProbeEngine {
			path, found, missing := EngineProbe(s.ProbeBinDir, r.EngineExists, r.EngineLookPath)
			if found {
				emit(s.Stage, "done", "found OCI engine "+path)
				continue
			}
			msg := "no OCI runtime engine found; containerd cannot start a container. " + missing
			emit(s.Stage, "error", msg)
			if s.NonFatal {
				continue
			}
			return fmt.Errorf("step %q: %s", s.Stage, msg)
		}
		if s.VerifyPath != "" {
			if err := VerifyFile(s.VerifyPath, s.VerifySHA256); err != nil {
				emit(s.Stage, "error", firstLine(err.Error()))
				return fmt.Errorf("step %q: %w", s.Stage, err)
			}
			emit(s.Stage, "done", s.Message)
			continue
		}
		args := s.Args
		if !s.PowerShell && len(r.Prefix) > 0 {
			args = append(append([]string{}, r.Prefix...), args...)
		}
		if len(args) == 0 {
			return fmt.Errorf("step %q has no command", s.Stage)
		}
		cmd := exec.Command(args[0], args[1:]...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			msg := strings.TrimSpace(string(out))
			if msg == "" {
				msg = err.Error()
			}
			emit(s.Stage, "error", firstLine(msg))
			return fmt.Errorf("step %q: %w: %s", s.Stage, err, firstLine(msg))
		}
		if line := firstLine(strings.TrimSpace(string(out))); line != "" {
			emit(s.Stage, "progress", line)
		}
		emit(s.Stage, "done", s.Message)
	}
	return nil
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}
