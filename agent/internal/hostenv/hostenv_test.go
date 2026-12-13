package hostenv

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

// fakeWorld describes a synthetic filesystem / environment so both OSes can be
// exercised on one machine without a real container.
type fakeWorld struct {
	files map[string]string // existing paths, with contents
	dirs  map[string]bool   // existing paths with no readable content
	env   map[string]string
	svc   map[string]bool
	pid1  bool
	ino   *uint64 // nil = unavailable
}

func (w *fakeWorld) stat(path string) (os.FileInfo, error) {
	if _, ok := w.files[path]; ok {
		return fakeInfo{path}, nil
	}
	if w.dirs[path] {
		return fakeInfo{path}, nil
	}
	return nil, fmt.Errorf("no such file or directory: %s", path)
}

func (w *fakeWorld) readFile(path string) ([]byte, error) {
	if c, ok := w.files[path]; ok {
		return []byte(c), nil
	}
	return nil, fmt.Errorf("no such file: %s", path)
}

func (w *fakeWorld) getenv(key string) (string, bool) {
	v, ok := w.env[key]
	return v, ok
}

func (w *fakeWorld) serviceExists(name string) bool { return w.svc[name] }

func (w *fakeWorld) deps(goos string) Deps {
	d := Deps{
		GOOS:          goos,
		Stat:          w.stat,
		ReadFile:      w.readFile,
		Getenv:        w.getenv,
		LookPath:      func(string) (string, error) { return "", os.ErrNotExist },
		PID1:          func() bool { return w.pid1 },
		ServiceExists: w.serviceExists,
		PIDNSInode: func() (uint64, bool) {
			if w.ino == nil {
				return 0, false
			}
			return *w.ino, true
		},
	}
	return d
}

type fakeInfo struct{ name string }

func (f fakeInfo) Name() string       { return f.name }
func (f fakeInfo) Size() int64        { return 0 }
func (f fakeInfo) Mode() os.FileMode  { return 0o644 }
func (f fakeInfo) ModTime() time.Time { return time.Time{} }
func (f fakeInfo) IsDir() bool        { return false }
func (f fakeInfo) Sys() any           { return nil }

func u64(v uint64) *uint64 { return &v }

const hostIno = uint64(0xEFFFFFFC)

// emptyLinux is a clean bare-metal Linux: no markers, host PID namespace.
func emptyLinux() *fakeWorld {
	return &fakeWorld{
		files: map[string]string{},
		dirs:  map[string]bool{},
		env:   map[string]string{},
		svc:   map[string]bool{},
		ino:   u64(hostIno),
	}
}

func emptyWindows() *fakeWorld {
	return &fakeWorld{
		files: map[string]string{},
		dirs:  map[string]bool{},
		env:   map[string]string{},
		svc:   map[string]bool{},
	}
}

func TestDetect(t *testing.T) {
	tests := []struct {
		name           string
		goos           string
		world          *fakeWorld
		wantBaseMetal  bool
		wantKnown      bool
		wantEvidenceOf string // substring that must appear in Evidence, "" = any
		wantReasonOf   string
	}{
		{
			name:          "linux bare metal",
			goos:          "linux",
			world:         emptyLinux(),
			wantBaseMetal: true, wantKnown: true,
			wantReasonOf: "bare-metal",
		},
		{
			name:      "wsl counts as a container",
			goos:      "linux",
			world:     &fakeWorld{files: map[string]string{"/proc/version": "Linux version 5.15.153.1-microsoft-standard-WSL2 (oe-user@oe-host)"}, dirs: map[string]bool{}, env: map[string]string{}, svc: map[string]bool{}, ino: u64(hostIno)},
			wantKnown: true, wantBaseMetal: false,
			wantReasonOf: "Windows Subsystem for Linux",
		},
		{
			name:      "os-release WSL marker also counts",
			goos:      "linux",
			world:     &fakeWorld{files: map[string]string{"/usr/lib/os-release": "NAME=\"Ubuntu\"\nWSL_DISTRO_NAME=Ubuntu\n"}, dirs: map[string]bool{}, env: map[string]string{}, svc: map[string]bool{}, ino: u64(hostIno)},
			wantKnown: true, wantBaseMetal: false,
			wantReasonOf: "Windows Subsystem for Linux",
		},
		{
			name:      "dockerenv marks a container",
			goos:      "linux",
			world:     &fakeWorld{dirs: map[string]bool{"/.dockerenv": true}, files: map[string]string{}, env: map[string]string{}, svc: map[string]bool{}, ino: u64(hostIno)},
			wantKnown: true, wantBaseMetal: false,
			wantReasonOf: "docker container marker",
		},
		{
			name: "dockerenv is consulted last: a systemd host answer wins",
			goos: "linux",
			// /.dockerenv baked into an image on a machine systemd still calls host
			// is a false positive; the authoritative probe must win.
			world: &fakeWorld{dirs: map[string]bool{"/.dockerenv": true}, files: map[string]string{
				"/run/systemd/container": "host",
			}, env: map[string]string{}, svc: map[string]bool{}, ino: u64(hostIno)},
			wantKnown: true, wantBaseMetal: true,
			wantReasonOf: "systemd reports this is the host",
		},
		{
			name:      "podman marker beats dockerenv",
			goos:      "linux",
			world:     &fakeWorld{dirs: map[string]bool{"/run/.containerenv": true, "/.dockerenv": true}, files: map[string]string{}, env: map[string]string{}, svc: map[string]bool{}, ino: u64(hostIno)},
			wantKnown: true, wantBaseMetal: false,
			wantEvidenceOf: "/run/.containerenv",
		},
		{
			name:      "openvz",
			goos:      "linux",
			world:     &fakeWorld{dirs: map[string]bool{"/proc/vz": true}, files: map[string]string{}, env: map[string]string{}, svc: map[string]bool{}, ino: u64(hostIno)},
			wantKnown: true, wantBaseMetal: false,
			wantReasonOf: "OpenVZ",
		},
		{
			name:      "systemd host container-manager file",
			goos:      "linux",
			world:     &fakeWorld{dirs: map[string]bool{"/run/host/container-manager": true}, files: map[string]string{}, env: map[string]string{}, svc: map[string]bool{}, ino: u64(hostIno)},
			wantKnown: true, wantBaseMetal: false,
			wantReasonOf: "container-manager file",
		},
		{
			name:      "container env var only decisive for PID 1",
			goos:      "linux",
			world:     &fakeWorld{files: map[string]string{}, dirs: map[string]bool{}, env: map[string]string{"container": "docker"}, svc: map[string]bool{}, pid1: true, ino: u64(hostIno)},
			wantKnown: true, wantBaseMetal: false,
			wantReasonOf: "container manager docker",
		},
		{
			name:      "container env var ignored when not PID 1",
			goos:      "linux",
			world:     &fakeWorld{files: map[string]string{}, dirs: map[string]bool{}, env: map[string]string{"container": "docker"}, svc: map[string]bool{}, pid1: false, ino: u64(hostIno)},
			wantKnown: true, wantBaseMetal: true,
		},
		{
			name:      "container=oci is not decisive on its own",
			goos:      "linux",
			world:     &fakeWorld{files: map[string]string{}, dirs: map[string]bool{}, env: map[string]string{"container": "oci"}, svc: map[string]bool{}, pid1: true, ino: u64(hostIno)},
			wantKnown: true, wantBaseMetal: true,
		},
		{
			name:      "systemd reports docker",
			goos:      "linux",
			world:     &fakeWorld{files: map[string]string{"/run/systemd/container": "docker"}, dirs: map[string]bool{}, env: map[string]string{}, svc: map[string]bool{}, ino: u64(hostIno)},
			wantKnown: true, wantBaseMetal: false,
			wantReasonOf: "docker",
		},
		{
			name:      "pid1 environ names container manager",
			goos:      "linux",
			world:     &fakeWorld{files: map[string]string{"/proc/1/environ": "PATH=/usr/bin\x00container=lxc\x00HOME=/root\x00"}, dirs: map[string]bool{}, env: map[string]string{}, svc: map[string]bool{}, ino: u64(hostIno)},
			wantKnown: true, wantBaseMetal: false,
			wantReasonOf: "lxc",
		},
		{
			name:      "private pid namespace",
			goos:      "linux",
			world:     &fakeWorld{files: map[string]string{}, dirs: map[string]bool{}, env: map[string]string{}, svc: map[string]bool{}, ino: u64(42)},
			wantKnown: true, wantBaseMetal: false,
			wantReasonOf: "non-initial PID namespace",
		},
		{
			name:      "pid namespace unavailable is not evidence of a container",
			goos:      "linux",
			world:     &fakeWorld{files: map[string]string{}, dirs: map[string]bool{}, env: map[string]string{}, svc: map[string]bool{}, ino: nil},
			wantKnown: true, wantBaseMetal: true,
			wantEvidenceOf: "PID namespace inode unavailable",
		},
		{
			name:          "windows unknown fails closed",
			goos:          "windows",
			world:         emptyWindows(),
			wantKnown:     false,
			wantBaseMetal: false,
			wantReasonOf:  "cannot determine",
		},
		{
			name:      "windows k8s sandbox mount point",
			goos:      "windows",
			world:     &fakeWorld{files: map[string]string{}, dirs: map[string]bool{}, env: map[string]string{"CONTAINER_SANDBOX_MOUNT_POINT": "C:\\c"}, svc: map[string]bool{}},
			wantKnown: true, wantBaseMetal: false,
			wantReasonOf: "HostProcess",
		},
		{
			name:      "windows k8s service env",
			goos:      "windows",
			world:     &fakeWorld{files: map[string]string{}, dirs: map[string]bool{}, env: map[string]string{"KUBERNETES_SERVICE_HOST": "10.0.0.1"}, svc: map[string]bool{}},
			wantKnown: true, wantBaseMetal: false,
			wantReasonOf: "kubernetes",
		},
		{
			name:      "windows k8s sa token mounted",
			goos:      "windows",
			world:     &fakeWorld{files: map[string]string{`C:\var\run\secrets\kubernetes.io\serviceaccount\namespace`: "default"}, dirs: map[string]bool{}, env: map[string]string{}, svc: map[string]bool{}},
			wantKnown: true, wantBaseMetal: false,
			wantReasonOf: "service account",
		},
		{
			name:      "windows containerd pipe proves a host",
			goos:      "windows",
			world:     &fakeWorld{files: map[string]string{`\\.\pipe\containerd-containerd`: ""}, dirs: map[string]bool{}, env: map[string]string{}, svc: map[string]bool{}},
			wantKnown: true, wantBaseMetal: true,
			wantReasonOf: "container engine endpoint",
		},
		{
			name:      "windows docker engine pipe proves a host",
			goos:      "windows",
			world:     &fakeWorld{dirs: map[string]bool{`\\.\pipe\docker_engine`: true}, files: map[string]string{}, env: map[string]string{}, svc: map[string]bool{}},
			wantKnown: true, wantBaseMetal: true,
		},
		{
			name:      "windows containerd service proves a host",
			goos:      "windows",
			world:     &fakeWorld{files: map[string]string{}, dirs: map[string]bool{}, env: map[string]string{}, svc: map[string]bool{"containerd": true}},
			wantKnown: true, wantBaseMetal: true,
			wantReasonOf: "containerd service",
		},
		{
			name:      "override forces bare metal over container evidence",
			goos:      "linux",
			world:     &fakeWorld{dirs: map[string]bool{"/.dockerenv": true}, files: map[string]string{}, env: map[string]string{"CONMAN_BASE_IS_METAL": "true"}, svc: map[string]bool{}, ino: u64(42)},
			wantKnown: true, wantBaseMetal: true,
			wantReasonOf: "operator override",
		},
		{
			name:      "override forces container on a clean host",
			goos:      "linux",
			world:     &fakeWorld{files: map[string]string{}, dirs: map[string]bool{}, env: map[string]string{"CONMAN_BASE_IS_METAL": "false"}, svc: map[string]bool{}, ino: u64(hostIno)},
			wantKnown: true, wantBaseMetal: false,
			wantReasonOf: "not a bare-metal host",
		},
		{
			name:      "override forces unknown answer on windows",
			goos:      "windows",
			world:     &fakeWorld{files: map[string]string{}, dirs: map[string]bool{}, env: map[string]string{"CONMAN_BASE_IS_METAL": "true"}, svc: map[string]bool{}},
			wantKnown: true, wantBaseMetal: true,
		},
		{
			name:      "garbage override value fails closed",
			goos:      "windows",
			world:     &fakeWorld{files: map[string]string{}, dirs: map[string]bool{}, env: map[string]string{"CONMAN_BASE_IS_METAL": "maybe"}, svc: map[string]bool{}},
			wantKnown: false, wantBaseMetal: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Detect(tt.world.deps(tt.goos))
			if got.BaseMetal != tt.wantBaseMetal {
				t.Errorf("BaseMetal = %v, want %v (reason %q)", got.BaseMetal, tt.wantBaseMetal, got.Reason)
			}
			if got.Known != tt.wantKnown {
				t.Errorf("Known = %v, want %v (reason %q)", got.Known, tt.wantKnown, got.Reason)
			}
			if tt.wantReasonOf != "" && !strings.Contains(got.Reason, tt.wantReasonOf) {
				t.Errorf("Reason = %q, want it to contain %q", got.Reason, tt.wantReasonOf)
			}
			if tt.wantEvidenceOf != "" {
				joined := strings.Join(got.Evidence, " | ")
				if !strings.Contains(joined, tt.wantEvidenceOf) {
					t.Errorf("Evidence = %q, want it to contain %q", joined, tt.wantEvidenceOf)
				}
			}
			if got.Reason == "" {
				t.Error("Reason must never be empty")
			}
		})
	}
}

// TestUnsupportedGOOSFailsClosed guards the third-OS path: an unknown platform
// must never be treated as bare metal.
func TestUnsupportedGOOSFailsClosed(t *testing.T) {
	v := Detect(Deps{GOOS: "plan9", Stat: emptyLinux().stat, ReadFile: emptyLinux().readFile, Getenv: emptyLinux().getenv})
	if v.Known || v.AllowsInstall() {
		t.Fatalf("plan9 verdict = %+v, want unknown and not installable", v)
	}
}

// TestAllowsInstallFailsClosed pins the rule the install gate depends on:
// Known=false must never allow an install, whatever BaseMetal says.
func TestAllowsInstallFailsClosed(t *testing.T) {
	if (Verdict{BaseMetal: true, Known: false}).AllowsInstall() {
		t.Error("unknown verdict must not allow install")
	}
	if !(Verdict{BaseMetal: true, Known: true}).AllowsInstall() {
		t.Error("known bare metal must allow install")
	}
	if (Verdict{BaseMetal: false, Known: true}).AllowsInstall() {
		t.Error("known container must not allow install")
	}
}

// TestRealProbesDoNotPanic exercises the production defaults on whatever machine
// runs the tests. The verdict itself is environment-dependent, so only the
// invariants are asserted.
func TestRealProbesDoNotPanic(t *testing.T) {
	v := Detect(Deps{})
	if v.Reason == "" {
		t.Error("real detection produced no reason")
	}
	if v.Known && v.BaseMetal == InContainer() {
		t.Error("InContainer and a known verdict disagree")
	}
	if CanInstall() && !(v.Known && v.BaseMetal) {
		t.Error("CanInstall disagrees with Detect")
	}
}

// TestPidNSInodeReal checks the /proc parser only where /proc exists.
func TestPidNSInodeReal(t *testing.T) {
	if _, err := os.Stat("/proc/self/ns/pid"); err != nil {
		t.Skip("no /proc on this platform")
	}
	ino, ok := pidNSInode()
	if !ok || ino == 0 {
		t.Fatalf("pidNSInode() = (%d, %v), want a real inode", ino, ok)
	}
}
