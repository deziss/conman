package installer

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"conman-agent/internal/engine"
)

// withConfigs points the config-file probes at test files. ContainerdConfigPaths
// is a package variable precisely so these paths can be redirected: the real ones
// are root-owned and unreadable in CI.
func withConfigs(t *testing.T, paths ...string) {
	t.Helper()
	old := ContainerdConfigPaths
	ContainerdConfigPaths = paths
	t.Cleanup(func() { ContainerdConfigPaths = old })
}

func writeConfig(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestNamesRuntimeSeparatesOperatorChoiceFromGeneratedDefault is the balance the
// whole feature depends on. Treat a stock generated config as an operator
// decision and this feature switches itself off on exactly the fresh hosts it
// exists for. Treat an operator's runtime as noise and conman silently overrides
// a deliberate choice on a production node.
func TestNamesRuntime(t *testing.T) {
	tests := []struct {
		name   string
		config string
		want   bool
	}{
		{"empty", "", false},
		{"generated default", "default_runtime_name = \"runc\"\n", false},
		{"generated default single quotes", "default_runtime_name = 'runc'\n", false},
		{"commented out", "# default_runtime_name = \"crun\"\n", false},
		{"named runtimes table", "[plugins.\"io.containerd.cri.v1.runtime\".containerd.runtimes.nvidia]\n", true},
		{"operator chose crun", "default_runtime_name = \"crun\"\n", true},
		{"operator chose nvidia", "  default_runtime_name  =  \"nvidia\"  \n", true},
		{"SystemdCgroup alone is not a runtime choice", "SystemdCgroup = true\n", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := namesRuntime(tc.config); got != tc.want {
				t.Errorf("namesRuntime(%q) = %v, want %v", tc.config, got, tc.want)
			}
		})
	}
}

// TestHostWantsSystemdCgroupMirrorsConfig pins the rule that the value is read
// from the host, never inferred. Guessing "systemd is init, so use the systemd
// driver" would override a working host's containerd setting for every container
// conman creates and produce the exact "containers will not start" failure this
// code is trying to avoid.
func TestHostWantsSystemdCgroupMirrorsConfig(t *testing.T) {
	tests := []struct {
		name   string
		config string
		want   bool
	}{
		{"explicit true", "SystemdCgroup = true\n", true},
		{"explicit false", "SystemdCgroup = false\n", false},
		{"absent", "default_runtime_name = \"runc\"\n", false},
		{"commented true", "# SystemdCgroup = true\n", false},
		{"cri style path", "[plugins.\"io.containerd.cri.v1.runtime\".containerd.runtimes.runc.options]\n  SystemdCgroup = true\n", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			withConfigs(t, writeConfig(t, tc.config))
			if got := hostWantsSystemdCgroup(); got != tc.want {
				t.Errorf("hostWantsSystemdCgroup = %v, want %v for %q", got, tc.want, tc.config)
			}
		})
	}
	// No readable config at all must be false (what `containerd config default`
	// generates), not a guess.
	withConfigs(t, filepath.Join(t.TempDir(), "absent.toml"))
	if hostWantsSystemdCgroup() {
		t.Error("no config must mean false, never a guess")
	}
}

func TestOperatorConfiguredRuntime(t *testing.T) {
	withConfigs(t, filepath.Join(t.TempDir(), "absent.toml"))
	if p := operatorConfiguredRuntime(); p != "" {
		t.Errorf("no config files = %q, want empty", p)
	}
	generated := writeConfig(t, "version = 3\ndefault_runtime_name = \"runc\"\n")
	withConfigs(t, generated)
	if p := operatorConfiguredRuntime(); p != "" {
		t.Errorf("a generated default must not count as an operator choice, got %q", p)
	}
	chosen := writeConfig(t, "[plugins.\"io.containerd.cri.v1.runtime\".containerd.runtimes.runc]\n")
	withConfigs(t, generated, chosen)
	if p := operatorConfiguredRuntime(); p != chosen {
		t.Errorf("operatorConfiguredRuntime = %q, want %q", p, chosen)
	}
}

// TestWriteEngineRecordSkipsOperatorConfig is the safety contract: never name an
// engine over somebody's configured runtime.
func TestWriteEngineRecordSkipsOperatorConfig(t *testing.T) {
	chosen := writeConfig(t, "default_runtime_name = \"nvidia\"\n")
	withConfigs(t, chosen)
	rec := filepath.Join(t.TempDir(), "oci-engine.json")

	out, err := WriteEngineRecord(Options{GOOS: "linux", GOARCH: "amd64"}, rec)
	if err != nil {
		t.Fatal(err)
	}
	if out.Action != "skipped-operator-config" {
		t.Errorf("action = %q, want skipped-operator-config", out.Action)
	}
	if !strings.Contains(out.Reason, chosen) {
		t.Errorf("reason %q should name the config file it found", out.Reason)
	}
	if _, err := os.Stat(rec); !errors.Is(err, os.ErrNotExist) {
		t.Error("must write no record when the operator configured a runtime")
	}
}

func TestWriteEngineRecordWindows(t *testing.T) {
	withConfigs(t)
	out, err := WriteEngineRecord(Options{GOOS: "windows", GOARCH: "amd64"}, filepath.Join(t.TempDir(), "r.json"))
	if err != nil {
		t.Fatal(err)
	}
	// Windows has no engine to install; the reason has to say why rather than
	// leaving "none" as a mystery.
	if out.Action != "none" || !strings.Contains(out.Reason, "windows") {
		t.Errorf("out = %+v, want action=none with a windows-specific reason", out)
	}
}

// TestWriteEngineRecordOnlyClaimsInstalledForItsOwnDownload guards a small but
// real lie: recording our pinned Version against a crun someone else installed
// would put a version we never verified into every future support conversation.
func TestWriteEngineRecordVersionHonesty(t *testing.T) {
	withConfigs(t)
	prefix := t.TempDir()
	// Everything stays inside the temp tree so the test cannot touch a real host.
	o := Options{GOOS: "linux", GOARCH: "amd64", InstallPrefix: prefix, TempDir: prefix}
	rec := filepath.Join(prefix, "oci-engine.json")
	binDir := filepath.Join(prefix, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Pretend crun was already sitting there, placed by someone else: the plan
	// would not have downloaded it, so engineDecision reports needed=false.
	if err := os.WriteFile(filepath.Join(binDir, "crun"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	none := func(string) (string, error) { return "", errors.New("not found") }
	o.LookPath = none
	// GOARCH must be amd64 and GOOS linux for the linux branch.
	o.GOOS, o.GOARCH = "linux", "amd64"

	out, err := WriteEngineRecord(o, rec)
	if err != nil {
		t.Fatal(err)
	}
	if out.Action != "reused" {
		t.Errorf("action = %q, want reused for a pre-existing binary", out.Action)
	}
	saved, ok := engine.ReadRecord(rec)
	if !ok {
		t.Fatal("expected a record to be written")
	}
	if saved.Version != "" {
		t.Errorf("recorded version = %q, want empty: we did not install that binary", saved.Version)
	}
	if saved.Name != "crun" || saved.Path == "" {
		t.Errorf("record = %+v", saved)
	}
	// The recorded path must be the plan's path (forward slashes, under bin/),
	// because that is what the install step wrote to.
	if !strings.HasSuffix(saved.Path, "/bin/crun") {
		t.Errorf("recorded path = %q, want it to end in /bin/crun", saved.Path)
	}
}

// TestWriteEngineRecordNothingInstalled refuses to record a fiction.
func TestWriteEngineRecordNothingInstalled(t *testing.T) {
	withConfigs(t)
	prefix := t.TempDir()
	none := func(string) (string, error) { return "", errors.New("not found") }
	out, err := WriteEngineRecord(Options{
		GOOS: "linux", GOARCH: "amd64", InstallPrefix: prefix, LookPath: none,
	}, filepath.Join(prefix, "oci-engine.json"))
	if err != nil {
		t.Fatal(err)
	}
	if out.Action != "none" {
		t.Errorf("action = %q, want none", out.Action)
	}
	if _, err := os.Stat(filepath.Join(prefix, "oci-engine.json")); !errors.Is(err, os.ErrNotExist) {
		t.Error("must not record an engine that is not on disk")
	}
}

// TestWriteEngineRecordReusesPathEngine records nothing extra when the selected
// engine already exists on PATH: conman should not claim credit for Docker's runc.
func TestWriteEngineRecordReusesPathEngine(t *testing.T) {
	withConfigs(t)
	prefix := t.TempDir()
	find := func(name string) (string, error) {
		if name == "crun" {
			return "/usr/bin/crun", nil
		}
		return "", errors.New("not found")
	}
	out, err := WriteEngineRecord(Options{
		GOOS: "linux", GOARCH: "amd64", InstallPrefix: prefix, LookPath: find,
	}, filepath.Join(prefix, "oci-engine.json"))
	if err != nil {
		t.Fatal(err)
	}
	if out.Action != "reused" || out.Path != "/usr/bin/crun" {
		t.Errorf("out = %+v, want reused /usr/bin/crun", out)
	}
}

// TestEngineBinDirIsSharedByPlanAndRecord is the anti-drift test: the plan and
// the record must agree on where the engine lives, or the record names a file
// that was never written.
func TestEngineBinDirIsSharedByPlanAndRecord(t *testing.T) {
	o := Options{GOOS: "linux", GOARCH: "amd64", InstallPrefix: "/opt/c", TempDir: "/tmp/x"}
	if got := engineBinDir(o); got != "/opt/c/bin" {
		t.Errorf("engineBinDir = %q", got)
	}
	o.EngineBinDir = "/srv/bin"
	if got := engineBinDir(o); got != "/srv/bin" {
		t.Errorf("explicit engineBinDir = %q", got)
	}
	if got := engineBinPath(o, engine.Crun); got != "/srv/bin/crun" {
		t.Errorf("engineBinPath = %q", got)
	}
	// The plan's install argv and the record's path must be the same string.
	// LookPath is injected to find nothing: without it the plan would reuse a
	// crun/runc on this machine's PATH and emit no install step at all, so the
	// test would pass or fail depending on what the dev box happens to have.
	none := func(string) (string, error) { return "", errors.New("not found") }
	steps, err := EnginePlan(Options{GOOS: "linux", GOARCH: "amd64", InstallPrefix: "/srv", TempDir: "/tmp/x", LookPath: none})
	if err != nil {
		t.Fatal(err)
	}
	var installed string
	for _, s := range steps {
		// install -m 0755 -D <src> <dst> => 6 argv entries.
		if len(s.Args) == 6 && s.Args[0] == "install" {
			installed = s.Args[5]
		}
	}
	if want := engineBinPath(Options{GOOS: "linux", GOARCH: "amd64", InstallPrefix: "/srv"}, engine.Crun); installed != want {
		t.Errorf("plan installs to %q but the record would use %q", installed, want)
	}
}
