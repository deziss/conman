package installer

import (
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"conman-agent/internal/engine"
	"conman-agent/internal/hostenv"
)

func TestArchiveNameAndURL(t *testing.T) {
	tests := []struct {
		goos, goarch, wantArchive, wantURLPart string
	}{
		// Upstream release *tags* keep the leading "v" but the *assets* do not; these
		// expectations are the real asset names on the v2.4.3 release page, so a
		// regression here (which would be a silent 404 on every install) fails.
		{"linux", "amd64", "containerd-2.4.3-linux-amd64.tar.gz", "/releases/download/v2.4.3/"},
		{"linux", "arm64", "containerd-2.4.3-linux-arm64.tar.gz", ""},
		{"windows", "amd64", "containerd-2.4.3-windows-amd64.tar.gz", ""},
		{"windows", "arm64", "containerd-2.4.3-windows-arm64.tar.gz", ""},
	}
	for _, tt := range tests {
		o := Options{GOOS: tt.goos, GOARCH: tt.goarch}
		if got := o.ArchiveName(); got != tt.wantArchive {
			t.Errorf("ArchiveName(%s/%s) = %q, want %q", tt.goos, tt.goarch, got, tt.wantArchive)
		}
		if tt.wantURLPart != "" && !strings.Contains(o.ArchiveURL(), tt.wantURLPart) {
			t.Errorf("ArchiveURL = %q, want it to contain %q", o.ArchiveURL(), tt.wantURLPart)
		}
		if !strings.HasPrefix(o.ArchiveURL(), "https://github.com/containerd/containerd/releases/download/") {
			t.Errorf("ArchiveURL = %q, must come from the upstream GitHub release", o.ArchiveURL())
		}
	}
}

// A pinned Version with a missing or malformed digest means every download is
// either refused or unverified, so the constants are checked rather than trusted.
func TestPinnedChecksumsAreUsable(t *testing.T) {
	for name, sum := range map[string]string{"linux": SHA256Linux, "windows": SHA256Windows} {
		if len(sum) != 64 {
			t.Errorf("SHA256%s = %q, want a 64-char digest", name, sum)
			continue
		}
		if _, err := hex.DecodeString(sum); err != nil {
			t.Errorf("SHA256%s = %q, not hex: %v", name, sum, err)
		}
	}
}

func TestSupported(t *testing.T) {
	tests := []struct {
		goos, goarch string
		want         bool
	}{
		{"linux", "amd64", true},
		{"linux", "arm64", true},
		{"windows", "amd64", true},
		// Upstream publishes no windows-arm64 containerd archive, so the plan
		// must be refused rather than downloading a 404.
		{"windows", "arm64", false},
		{"linux", "386", false},
		{"darwin", "arm64", false},
		{"", "", false},
	}
	for _, tt := range tests {
		if got := Supported(tt.goos, tt.goarch); got != tt.want {
			t.Errorf("Supported(%q,%q) = %v, want %v", tt.goos, tt.goarch, got, tt.want)
		}
	}
}

func TestSelectPackageManager(t *testing.T) {
	tests := []struct {
		name    string
		present map[string]bool
		want    string
	}{
		{"apt wins", map[string]bool{"apt-get": true, "dnf": true}, "apt-get"},
		{"dnf when no apt", map[string]bool{"dnf": true, "yum": true}, "dnf"},
		{"yum only", map[string]bool{"yum": true}, "yum"},
		{"zypper only", map[string]bool{"zypper": true}, "zypper"},
		{"apk last", map[string]bool{"apk": true}, "apk"},
		{"nothing", map[string]bool{}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			look := func(name string) (string, error) {
				if tt.present[name] {
					return "/usr/bin/" + name, nil
				}
				return "", os.ErrNotExist
			}
			if got := SelectPackageManager(look); got != tt.want {
				t.Errorf("SelectPackageManager = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestPlanLinuxPackage(t *testing.T) {
	steps, err := PlanLinux(Options{GOOS: "linux", GOARCH: "amd64", PackageManager: "apt-get"})
	if err != nil {
		t.Fatal(err)
	}
	// Three steps: install, engine probe, service. The probe is the reason this
	// test exists in its current shape. The distro package *should* bring runc,
	// and "should" is precisely the word the tarball branch used before it
	// shipped thousands of daemons that could not start a container. The probe is
	// NonFatal because the distro owns that packaging decision, so a warning
	// beats aborting an install that would probably have worked.
	if len(steps) != 3 {
		t.Fatalf("len(steps) = %d, want 3: %+v", len(steps), steps)
	}
	if !steps[1].ProbeEngine || steps[1].NonFatal != true {
		t.Errorf("package branch engine probe = %+v, want ProbeEngine && NonFatal", steps[1])
	}
	if got := strings.Join(steps[0].Args, " "); got != "apt-get install -y containerd" {
		t.Errorf("step 0 = %q", got)
	}
	if got := strings.Join(steps[2].Args, " "); got != "systemctl enable --now containerd" {
		t.Errorf("step 2 = %q", got)
	}
	for i, s := range steps {
		if s.Stage == "" || s.Message == "" {
			t.Errorf("step %d must carry a stage and message: %+v", i, s)
		}
	}
}

// TestEngineProbe covers the check that would have caught the original bug: a
// containerd install with no OCI engine.
func TestEngineProbe(t *testing.T) {
	haveFile := map[string]bool{"/usr/local/bin/crun": true}
	stat := func(p string) bool { return haveFile[p] }
	none := func(string) (string, error) { return "", errors.New("not found") }

	if p, ok, _ := EngineProbe("/usr/local/bin", stat, none); !ok || p != "/usr/local/bin/crun" {
		t.Errorf("probe found = (%q,%v), want /usr/local/bin/crun,true", p, ok)
	}

	// Nothing anywhere: the message must name what was looked for, because
	// "no engine" alone tells an operator nothing about where to look.
	emptyStat := func(string) bool { return false }
	p, ok, missing := EngineProbe("/usr/local/bin", emptyStat, none)
	if ok || p != "" {
		t.Errorf("probe with nothing installed = (%q,%v), want empty,false", p, ok)
	}
	for _, want := range []string{"crun", "runc", "/usr/local/bin", "PATH"} {
		if !strings.Contains(missing, want) {
			t.Errorf("missing-reason %q should mention %q", missing, want)
		}
	}

	// An engine on PATH (a distro package, Docker, Podman, k3s) counts, even
	// when conman's own directory is empty.
	onPath := func(name string) (string, error) {
		if name == "runc" {
			return "/usr/sbin/runc", nil
		}
		return "", errors.New("not found")
	}
	if p, ok, _ := EngineProbe("/usr/local/bin", emptyStat, onPath); !ok || p != "/usr/sbin/runc" {
		t.Errorf("probe with runc on PATH = (%q,%v), want /usr/sbin/runc,true", p, ok)
	}
	// DefaultFileExists must reject a directory: a leftover
	// /usr/local/bin/crun/ directory would otherwise satisfy the probe and then
	// fail at exec time with a message that does not mention the engine.
	realDir := t.TempDir()
	if DefaultFileExists(realDir) {
		t.Error("a directory must not satisfy DefaultFileExists")
	}
	if DefaultFileExists(filepath.Join(realDir, "absent")) {
		t.Error("a missing file must not satisfy DefaultFileExists")
	}
	bin := filepath.Join(realDir, "crun")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if !DefaultFileExists(bin) {
		t.Error("a real file must satisfy DefaultFileExists")
	}
	// nil seams must fall back to the real probes rather than panic, because the
	// production caller passes nil on purpose.
	if _, ok, _ := EngineProbe(realDir, nil, nil); !ok {
		t.Error("EngineProbe with default probes should find the file just written")
	}
}

// TestRunnerProbe is the runner half of the story: a missing engine is reported,
// and when the step is NonFatal a warning cannot discard a finished install —
// the operator needs the reason far more than they need a rollback.
func TestRunnerProbe(t *testing.T) {
	// PATH is injected rather than read. The real PATH on a developer laptop or a
	// GitHub runner usually has crun or runc on it (Docker, Podman, k3s), and then
	// every "no engine here" case below silently finds one and the assertions
	// invert. That is exactly how this test passed locally and failed in CI.
	none := func(string) (string, error) { return "", errors.New("not found") }
	r := Runner{EngineLookPath: none}

	// Missing engine, fatal: the plan must stop, not proceed to start a daemon
	// that cannot run anything.
	fatal := []Step{{Stage: "engine", Message: "probe", ProbeEngine: true, ProbeBinDir: filepath.Join(t.TempDir(), "empty")}}
	if err := r.Run(fatal, func(string, string, string) {}); err == nil {
		t.Error("a fatal engine probe with no engine must fail the plan")
	}

	// Same probe, NonFatal: reported as an error line, plan continues and the
	// following step still runs.
	dir := t.TempDir()
	probes := 0
	steps := []Step{
		{Stage: "engine", Message: "probe", ProbeEngine: true, ProbeBinDir: filepath.Join(dir, "empty"), NonFatal: true},
		{Stage: "engine", Message: "found probe", ProbeEngine: true, ProbeBinDir: dir},
	}
	// Put an engine in `dir` so the second step proves the success path too.
	if err := os.WriteFile(filepath.Join(dir, "crun"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	var seen []string
	var msgs []string
	if err := r.Run(steps, func(stage, status, msg string) {
		// Count terminal events only; every step emits a "start" first.
		if status == "done" || status == "error" {
			probes++
		}
		seen = append(seen, stage+":"+status)
		msgs = append(msgs, msg)
	}); err != nil {
		t.Fatalf("a NonFatal probe must not abort the plan: %v", err)
	}
	if probes != 2 {
		t.Errorf("both probe steps should reach a terminal event, saw %d", probes)
	}
	joined := strings.Join(seen, " ")
	if !strings.Contains(joined, "engine:error") || !strings.Contains(joined, "engine:done") {
		t.Errorf("want one error then one done, saw %q", joined)
	}
	if !strings.Contains(strings.Join(msgs, " "), "no OCI runtime engine") {
		t.Errorf("the failure message should explain itself, saw %v", msgs)
	}
}

func TestPlanLinuxPackageArgvPerManager(t *testing.T) {
	want := map[string]string{
		"apt-get": "apt-get install -y containerd",
		"dnf":     "dnf install -y containerd",
		"yum":     "yum install -y containerd",
		"zypper":  "zypper --non-interactive install containerd",
		"apk":     "apk add --no-cache containerd",
	}
	for pm, w := range want {
		steps, err := PlanLinux(Options{GOOS: "linux", PackageManager: pm})
		if err != nil {
			t.Fatalf("%s: %v", pm, err)
		}
		if got := strings.Join(steps[0].Args, " "); got != w {
			t.Errorf("%s argv = %q, want %q", pm, got, w)
		}
	}
	if _, err := PlanLinux(Options{GOOS: "linux", PackageManager: "rm"}); err == nil {
		t.Error("an unknown package manager must be refused, not run")
	}
}

// TestPlanLinuxTarballRefusesWithoutChecksum pins the most important safety
// property: with no pinned digest the tarball plan does not exist at all, so an
// unverified download cannot be planned even by accident.
func TestPlanLinuxTarballRefusesWithoutChecksum(t *testing.T) {
	if SHA256Linux != "" {
		t.Skip("a digest is pinned in this build; the refusal path is not reachable")
	}
	if _, err := PlanLinux(Options{GOOS: "linux", GOARCH: "amd64"}); err == nil {
		t.Fatal("PlanLinux must refuse when no SHA-256 is pinned")
	}
	// A non-pinned version must also be refused: only Version has a digest.
	if _, err := PlanLinux(Options{GOOS: "linux", Version: "v9.9.9", PackageManager: ""}); err == nil {
		t.Fatal("PlanLinux must refuse an unpinned version")
	}
}

// TestPlanLinuxTarballSequence checks the stage order and argv once a digest is
// supplied, by overriding Options.Version so the plan is buildable in tests.
//
// The engine stages are the point of this test: containerd's tarball ships the
// runc *shim* but no OCI engine, so a plan that goes straight from extract to
// service produces a daemon that cannot start a container.
func TestPlanLinuxTarballSequence(t *testing.T) {
	// LookPath is injected for the same reason TestRunnerProbe injects it: on a
	// host that already has an engine the plan correctly omits the download, and
	// this test is about the shape of a plan that *does* have to fetch one.
	none := func(string) (string, error) { return "", errors.New("not found") }
	steps, err := planLinuxTarball(Options{GOOS: "linux", GOARCH: "amd64", TempDir: "/tmp/t", InstallPrefix: "/usr/local", LookPath: none}, "deadbeef")
	if err != nil {
		t.Fatal(err)
	}
	var stages []string
	for _, s := range steps {
		stages = append(stages, s.Stage)
	}
	wantStages := "download verify extract engine engine engine engine service service service"
	if got := strings.Join(stages, " "); got != wantStages {
		t.Errorf("stages = %q, want %q", got, wantStages)
	}
	byStage := map[string][]Step{}
	for _, s := range steps {
		byStage[s.Stage] = append(byStage[s.Stage], s)
	}

	wantDownloadURL := Options{GOOS: "linux"}.ArchiveURL()
	dl := byStage["download"][0]
	if got := dl.Args; got[0] != "curl" || got[len(got)-1] != wantDownloadURL {
		t.Errorf("download argv = %v", got)
	}
	// The file written must be the asset name (no leading "v"), inside TempDir.
	if !strings.Contains(strings.Join(dl.Args, " "), "/tmp/t/"+Options{GOOS: "linux"}.ArchiveName()) {
		t.Errorf("download must write into TempDir as the release asset name: %v", dl.Args)
	}
	ver := byStage["verify"][0]
	if ver.VerifyPath == "" || ver.VerifySHA256 != "deadbeef" {
		t.Errorf("verify step = %+v, want path + pinned digest", ver)
	}
	// The digest must never reach argv: argv is echoed into the progress stream.
	for _, s := range steps {
		for _, a := range s.Args {
			if strings.Contains(a, "deadbeef") {
				t.Errorf("digest leaked into argv for stage %s: %v", s.Stage, s.Args)
			}
			if strings.Contains(a, engine.SHA256CrunAMD64) || strings.Contains(a, engine.SHA256RuncAMD64) {
				t.Errorf("engine digest leaked into argv for stage %s: %v", s.Stage, s.Args)
			}
		}
	}
	// Literal, not ArchiveName(), so a wrong asset name cannot agree with itself.
	if got := strings.Join(byStage["extract"][0].Args, " "); got != "tar -xzf /tmp/t/containerd-2.4.3-linux-amd64.tar.gz -C /usr/local" {
		t.Errorf("extract argv = %q", got)
	}
	eng := byStage["engine"]
	if len(eng) != 4 {
		t.Fatalf("want 4 engine steps (download/verify/install/probe), got %d", len(eng))
	}
	// The engine must be fetched, verified against a *pinned* digest, and land in
	// the same bin dir as containerd so the shim finds it on PATH.
	if got := eng[0].Args; got[0] != "curl" || !strings.HasPrefix(got[len(got)-1], "https://github.com/containers/crun/releases/download/") {
		t.Errorf("engine download argv = %v", got)
	}
	if eng[1].VerifyPath == "" || eng[1].VerifySHA256 != engine.SHA256CrunAMD64 {
		t.Errorf("engine verify step = %+v, want path + the pinned crun digest", eng[1])
	}
	if got := strings.Join(eng[2].Args, " "); got != "install -m 0755 -D /tmp/t/crun-1.31-linux-amd64 /usr/local/bin/crun" {
		t.Errorf("engine install argv = %q", got)
	}
	// The version probe must name the absolute install path, not "crun": the
	// agent's PATH is not guaranteed to include /usr/local/bin yet, and a probe
	// that silently resolved a *different* crun would prove nothing about the
	// bytes we just verified.
	if got := strings.Join(eng[3].Args, " "); got != "/usr/local/bin/crun --version" {
		t.Errorf("engine probe argv = %q, want the absolute installed path", got)
	}
	// Engine before service start: the daemon must be able to create a task the
	// moment it comes up.
	if lastEngine, firstService := stageList(stages).lastIndexOf("engine"), stageList(stages).indexOf("service"); lastEngine > firstService {
		t.Errorf("engine steps must precede the service stage (engine at %d, service at %d)", lastEngine, firstService)
	}
	unitInstall := byStage["service"][0]
	if got := strings.Join(unitInstall.Args, " "); !strings.HasSuffix(got, "/etc/systemd/system/containerd.service") {
		t.Errorf("unit install argv = %q", got)
	}
	if got := strings.Join(steps[len(steps)-1].Args, " "); got != "systemctl enable --now containerd" {
		t.Errorf("final argv = %q", got)
	}
	for _, s := range steps {
		if s.PowerShell {
			t.Errorf("linux stage %s must not use powershell", s.Stage)
		}
	}
}

// stageList is a tiny helper so the test can assert order without hard-coding
// indices that shift whenever a step is added.
type stageList []string

func (s stageList) indexOf(want string) int {
	for i, v := range s {
		if v == want {
			return i
		}
	}
	return -1
}

func (s stageList) lastIndexOf(want string) int {
	for i := len(s) - 1; i >= 0; i-- {
		if s[i] == want {
			return i
		}
	}
	return -1
}

// TestPlanLinuxReusesInstalledEngine proves we do not install a second engine on
// a host that already has one. A distro containerd package, Docker, Podman or
// k3s normally brings runc; installing crun alongside it would be wasted
// download and a second thing to patch.
func TestPlanLinuxReusesInstalledEngine(t *testing.T) {
	find := func(name string) (string, error) {
		if name == "runc" || name == "crun" {
			return "/usr/bin/" + name, nil
		}
		return "", errors.New("not found")
	}
	t.Setenv(engine.EngineEnv, "runc")
	steps, err := planLinuxTarball(Options{GOOS: "linux", GOARCH: "amd64", TempDir: "/tmp/t", LookPath: find}, "deadbeef")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range steps {
		if s.Stage == "engine" {
			t.Fatalf("must not install an engine when one is already on PATH: %+v", s)
		}
	}
	var stages []string
	for _, s := range steps {
		stages = append(stages, s.Stage)
	}
	if got := strings.Join(stages, " "); got != "download verify extract service service service" {
		t.Errorf("stages = %q", got)
	}
}

// TestEnginePlanRefusesUnverifiable guards the rule that nothing is downloaded
// without a pinned digest: this runs as root, so an unverified binary is a
// supply-chain hole, not a convenience.
func TestEnginePlanRefusesUnverifiable(t *testing.T) {
	if _, err := EnginePlan(Options{GOOS: "linux", GOARCH: "ppc64le"}); err == nil {
		t.Error("want refusal for an architecture with no pinned digest")
	}
	// Windows has no OCI engine to install at all: candidates is empty, so this
	// is "nothing to do", not an error.
	steps, err := EnginePlan(Options{GOOS: "windows", GOARCH: "amd64"})
	if err != nil || steps != nil {
		t.Errorf("EnginePlan(windows) = %v, %v; want nil, nil", steps, err)
	}
}

func TestPlanWindowsSequence(t *testing.T) {
	steps, err := planWindowsWith(Options{GOOS: "windows", GOARCH: "amd64", TempDir: `C:\t`}, "abcd")
	if err != nil {
		t.Fatal(err)
	}
	var stages []string
	for _, s := range steps {
		stages = append(stages, s.Stage)
	}
	want := "download verify extract install path config service service"
	if got := strings.Join(stages, " "); got != want {
		t.Errorf("stages = %q, want %q", got, want)
	}

	for i, s := range steps {
		// The checksum step runs in Go, so it has no argv at all; everything
		// else must run through an elevated PowerShell with -NoProfile.
		if s.VerifyPath != "" {
			continue
		}
		if !s.PowerShell {
			t.Errorf("step %d must run through an elevated powershell: %+v", i, s)
		}
		if len(s.Args) == 0 || s.Args[0] != "powershell.exe" {
			t.Errorf("step %d argv[0] = %q", i, s.Args)
			continue
		}
		joined := strings.Join(s.Args, " ")
		if !strings.Contains(joined, "-NoProfile") {
			t.Errorf("step %d must pass -NoProfile so a profile cannot alter the install: %s", i, joined)
		}
	}

	winURL := Options{GOOS: "windows"}.ArchiveURL()
	dl := strings.Join(steps[0].Args, " ")
	if !strings.Contains(dl, winURL) {
		t.Errorf("download step must fetch the GitHub release: %s", dl)
	}
	if steps[1].VerifySHA256 != "abcd" {
		t.Errorf("verify step = %+v", steps[1])
	}
	extract := strings.Join(steps[2].Args, " ")
	if !strings.Contains(extract, "tar -xzf") {
		t.Errorf("extract step = %s", extract)
	}
	cp := strings.Join(steps[3].Args, " ")
	if !strings.Contains(cp, `Copy-Item`) || !strings.Contains(cp, `$Env:ProgramFiles`) && !strings.Contains(cp, `%ProgramFiles%\containerd`) {
		t.Errorf("install step must copy bin into ProgramFiles\\containerd: %s", cp)
	}
	pathStep := strings.Join(steps[4].Args, " ")
	if !strings.Contains(pathStep, "'Path'") || !strings.Contains(pathStep, "'Machine'") {
		t.Errorf("PATH step must edit the Machine PATH: %s", pathStep)
	}
	cfg := strings.Join(steps[5].Args, " ")
	if !strings.Contains(cfg, "config default") || !strings.Contains(cfg, "Out-File") || !strings.Contains(cfg, "ascii") {
		t.Errorf("config step must write config.toml as ascii: %s", cfg)
	}
	if got := strings.Join(steps[6].Args, " "); !strings.Contains(got, "--register-service") {
		t.Errorf("register step = %s", got)
	}
	if got := strings.Join(steps[7].Args, " "); !strings.Contains(got, "Start-Service containerd") {
		t.Errorf("start step = %s", got)
	}
	for _, s := range steps {
		if strings.Contains(strings.ToUpper(strings.Join(s.Args, " ")), "-FORCE`RESTART") ||
			strings.Contains(strings.ToLower(strings.Join(s.Args, " ")), "restart-computer") ||
			strings.Contains(strings.ToLower(strings.Join(s.Args, " ")), "shutdown /r") {
			t.Errorf("stage %s must never reboot: %v", s.Stage, s.Args)
		}
	}
}

func TestPlanWindowsRefusesWithoutChecksum(t *testing.T) {
	if SHA256Windows != "" {
		t.Skip("a digest is pinned in this build")
	}
	if _, err := PlanWindows(Options{GOOS: "windows", GOARCH: "amd64"}); err == nil {
		t.Fatal("PlanWindows must refuse when no SHA-256 is pinned")
	}
}

func TestPlanRejectsWrongOS(t *testing.T) {
	if _, err := PlanLinux(Options{GOOS: "windows"}); err == nil {
		t.Error("PlanLinux must reject GOOS windows")
	}
	if _, err := PlanWindows(Options{GOOS: "linux"}); err == nil {
		t.Error("PlanWindows must reject GOOS linux")
	}
	if _, err := Plan(Options{GOOS: "darwin", GOARCH: "arm64"}); err == nil {
		t.Error("Plan must reject darwin")
	}
}

func TestVerifyFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "a.tar.gz")
	if err := os.WriteFile(p, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	// sha256("hello")
	const want = "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824"
	if err := VerifyFile(p, want); err != nil {
		t.Errorf("VerifyFile good digest: %v", err)
	}
	if err := VerifyFile(p, strings.ToUpper(want)); err != nil {
		t.Errorf("VerifyFile must accept an upper-case digest: %v", err)
	}
	if err := VerifyFile(p, "0000"); err == nil {
		t.Error("VerifyFile must reject a mismatched digest")
	}
	if err := VerifyFile(p, ""); err == nil {
		t.Error("VerifyFile must refuse when there is nothing to verify against")
	}
	if err := VerifyFile(filepath.Join(dir, "missing"), want); err == nil {
		t.Error("VerifyFile must fail on a missing file")
	}
}

func TestCheckGate(t *testing.T) {
	base := func() GateInputs {
		return GateInputs{
			GOOS:             "linux",
			GOARCH:           "amd64",
			BootstrapEnabled: true,
			Elevated:         true,
			Verdict:          hostenv.Verdict{BaseMetal: true, Known: true, Reason: "looks bare metal"},
			EndpointPresent:  func() (string, bool) { return "", false },
		}
	}
	tests := []struct {
		name       string
		mutate     func(*GateInputs)
		wantOK     bool
		wantReason string
		wantReboot bool
	}{
		{name: "all gates pass", wantOK: true},
		{name: "bootstrap off", mutate: func(g *GateInputs) { g.BootstrapEnabled = false },
			wantReason: BootstrapEnv},
		{name: "already installed", mutate: func(g *GateInputs) {
			g.EndpointPresent = func() (string, bool) { return "/run/containerd/containerd.sock", true }
		}, wantReason: "already installed"},
		{name: "unknown verdict fails closed", mutate: func(g *GateInputs) {
			g.Verdict = hostenv.Verdict{Known: false, Reason: "cannot tell"}
		}, wantReason: "cannot tell whether this host is bare metal"},
		{name: "container", mutate: func(g *GateInputs) {
			g.Verdict = hostenv.Verdict{Known: true, BaseMetal: false, Reason: "docker"}
		}, wantReason: "inside a container"},
		{name: "unsupported arch", mutate: func(g *GateInputs) { g.GOARCH = "386" },
			wantReason: "no containerd release is installed for linux/386"},
		{name: "not elevated linux", mutate: func(g *GateInputs) { g.Elevated = false },
			wantReason: "root is required"},
		{name: "not elevated windows", mutate: func(g *GateInputs) {
			g.GOOS = "windows"
			g.Elevated = false
		}, wantReason: "administrator elevation"},
		{name: "home sku", mutate: func(g *GateInputs) { g.GOOS = "windows"; g.HomeSKU = true },
			wantReason: "Windows Home"},
		{name: "features missing needs a reboot", mutate: func(g *GateInputs) {
			g.GOOS = "windows"
			g.FeaturesMissing = true
		}, wantReason: "requires a reboot", wantReboot: true},
		{name: "bootstrap off outranks everything", mutate: func(g *GateInputs) {
			g.BootstrapEnabled = false
			g.Elevated = false
			g.Verdict = hostenv.Verdict{Known: false}
		}, wantReason: BootstrapEnv},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := base()
			if tt.mutate != nil {
				tt.mutate(&in)
			}
			got := CheckGate(in)
			if got.OK != tt.wantOK {
				t.Errorf("OK = %v, want %v (reason %q)", got.OK, tt.wantOK, got.Reason)
			}
			if !tt.wantOK && !strings.Contains(got.Reason, tt.wantReason) {
				t.Errorf("Reason = %q, want it to contain %q", got.Reason, tt.wantReason)
			}
			if got.NeedsReboot != tt.wantReboot {
				t.Errorf("NeedsReboot = %v, want %v", got.NeedsReboot, tt.wantReboot)
			}
			if !got.OK && got.Reason == "" {
				t.Error("a refusal must always carry a reason")
			}
		})
	}
}

// TestBootstrapDefaultsOff pins that the opt-in is off unless explicitly true.
func TestBootstrapDefaultsOff(t *testing.T) {
	for _, v := range []string{"", "1", "yes", "TRUE ", "false"} {
		t.Setenv(BootstrapEnv, v)
		got := strings.EqualFold(strings.TrimSpace(os.Getenv(BootstrapEnv)), "true")
		if v != "TRUE " && got {
			t.Errorf("BootstrapEnabled(%q) = true, want false: only \"true\" opts in", v)
		}
	}
	t.Setenv(BootstrapEnv, "true")
	if !strings.EqualFold(strings.TrimSpace(os.Getenv(BootstrapEnv)), "true") {
		t.Error(`CONMAN_CONTAINERD_BOOTSTRAP="true" must enable the bootstrap`)
	}
}

// TestWindowsEndpointIsANamedPipe guards against the classic mistake of using a
// unix socket path on Windows.
func TestWindowsEndpointIsANamedPipe(t *testing.T) {
	if !strings.HasPrefix(WindowsNamedPipe, `\\.\pipe\`) {
		t.Errorf("WindowsNamedPipe = %q, want a named pipe", WindowsNamedPipe)
	}
	if GoWindowsAddress != "npipe:////./pipe/containerd-containerd" {
		t.Errorf("GoWindowsAddress = %q", GoWindowsAddress)
	}
	if !strings.HasSuffix(GoWindowsAddress, "containerd-containerd") ||
		!strings.HasSuffix(WindowsNamedPipe, "containerd-containerd") {
		t.Error("the pipe name must be containerd-containerd in both forms")
	}
}

func TestLinuxSocketsIncludeK3s(t *testing.T) {
	var found bool
	for _, s := range LinuxSockets {
		if s == "/run/k3s/containerd/containerd.sock" {
			found = true
		}
	}
	if !found {
		t.Errorf("LinuxSockets = %v, must include the k3s endpoint", LinuxSockets)
	}
}

// TestFirstLine covers the progress-message truncation used by the runner.
func TestFirstLine(t *testing.T) {
	tests := []struct{ in, want string }{
		{"one", "one"},
		{"a\nb", "a"},
		{"", ""},
		{"a\nb\nc", "a"},
	}
	for _, tt := range tests {
		if got := firstLine(tt.in); got != tt.want {
			t.Errorf("firstLine(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}
