package runtime

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestSmokeAddress(t *testing.T) {
	tests := []struct {
		name  string
		goos  string
		probe string
		want  string
	}{
		{
			name:  "windows pipe becomes an npipe URL",
			goos:  "windows",
			probe: `\\.\pipe\containerd-containerd`,
			want:  "npipe:////./pipe/containerd-containerd",
		},
		{
			name:  "windows address already in URL form is left alone",
			goos:  "windows",
			probe: "npipe:////./pipe/containerd-containerd",
			want:  "npipe:////./pipe/containerd-containerd",
		},
		{
			name:  "linux socket is passed through",
			goos:  "linux",
			probe: "/run/containerd/containerd.sock",
			want:  "/run/containerd/containerd.sock",
		},
		{
			name:  "a linux path is never rewritten by the windows rule",
			goos:  "linux",
			probe: `\\.\pipe\containerd-containerd`,
			want:  `\\.\pipe\containerd-containerd`,
		},
		{
			name:  "empty stays empty",
			goos:  "windows",
			probe: "",
			want:  "",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := smokeAddress(tc.goos, tc.probe); got != tc.want {
				t.Errorf("smokeAddress(%q, %q) = %q, want %q", tc.goos, tc.probe, got, tc.want)
			}
		})
	}
}

// TestSmokeAddressMatchesPathsSpelling pins the mapping to the exact spelling the
// rest of the agent dials. A drift here means the probe connects somewhere else
// than the provider does, and then it reports on the wrong daemon.
func TestSmokeAddressMatchesPathsSpelling(t *testing.T) {
	got := smokeAddress("windows", `\\.\pipe\containerd-containerd`)
	want := "npipe:////./pipe/containerd-containerd"
	if got != want {
		t.Fatalf("windows smoke address = %q, want the same form paths.ContainerdSocket returns (%q)", got, want)
	}
	// Four slashes after the scheme: two from npipe:// plus the leading // of
	// //./pipe. Losing one is the classic off-by-one here.
	if !strings.HasPrefix(got, "npipe:////./pipe/") {
		t.Errorf("smoke address %q lost a slash from the npipe prefix", got)
	}
}

func TestSmokeImageSelection(t *testing.T) {
	t.Run("linux defaults to busybox", func(t *testing.T) {
		t.Setenv(SmokeImageEnv, "")
		img, ok := smokeImage("linux")
		if !ok || img != SmokeImage {
			t.Fatalf("smokeImage(linux) = (%q, %v), want (%q, true)", img, ok, SmokeImage)
		}
	})

	// Windows containers must be built for the host's OS build, so there is no
	// image the agent can safely pick. Guessing one produces a failure that looks
	// like a broken containerd on a perfectly healthy host.
	t.Run("windows refuses to guess an image", func(t *testing.T) {
		t.Setenv(SmokeImageEnv, "")
		_, ok := smokeImage("windows")
		if ok {
			t.Fatal("smokeImage(windows) must not invent an image without an override")
		}
	})

	t.Run("the override wins on windows", func(t *testing.T) {
		t.Setenv(SmokeImageEnv, "mcr.microsoft.com/windows/nanoserver:ltsc2022")
		img, ok := smokeImage("windows")
		if !ok || img != "mcr.microsoft.com/windows/nanoserver:ltsc2022" {
			t.Fatalf("smokeImage(windows) with override = (%q, %v)", img, ok)
		}
	})

	t.Run("the override wins on linux too", func(t *testing.T) {
		t.Setenv(SmokeImageEnv, "  registry.internal/alpine:3.20  ")
		img, ok := smokeImage("linux")
		if !ok || img != "registry.internal/alpine:3.20" {
			t.Fatalf("smokeImage(linux) with override = (%q, %v), want trimmed value", img, ok)
		}
	})

	t.Run("a whitespace-only override is no override", func(t *testing.T) {
		t.Setenv(SmokeImageEnv, "   ")
		if _, ok := smokeImage("windows"); ok {
			t.Fatal("blank override must not make windows usable")
		}
	})
}

func TestClassifyTaskError(t *testing.T) {
	// The missing-engine case is the entire reason this probe exists, so it has to
	// be named rather than reported as an opaque task failure.
	for _, msg := range []string{
		`failed to create shim task: OCI runtime create failed: exec: "runc": executable file not found in $PATH`,
		`start container process: exec: "crun": executable file not found in $PATH`,
		`shim process binary not found: no such file or directory`,
	} {
		got := classifyTaskError(errors.New(msg))
		if !strings.Contains(got, errSmokeNoRuntime.Error()) {
			t.Errorf("classifyTaskError(%q) = %q, want it to name the missing runtime", msg, got)
		}
		if !strings.Contains(got, "crun or runc") {
			t.Errorf("classifyTaskError(%q) = %q, want it to name what to install", msg, got)
		}
	}

	// Anything else must stay attributed to the start step, with the original
	// text preserved; mislabelling an unrelated failure as "no engine" would send
	// the operator off to install crun on a host that has one.
	other := classifyTaskError(errors.New("no space left on device"))
	if strings.Contains(other, errSmokeNoRuntime.Error()) {
		t.Errorf("classifyTaskError mislabelled an unrelated failure as a missing engine: %q", other)
	}
	if !strings.Contains(other, "no space left on device") {
		t.Errorf("classifyTaskError dropped the original error: %q", other)
	}
}

func TestSmokeTestRefusesEmptyAddress(t *testing.T) {
	// Must not silently dial the default endpoint: that would report on a
	// different daemon from the one that was just installed.
	res := SmokeTest(context.Background(), "")
	if res.Verdict != SmokeUnknown {
		t.Errorf("verdict = %q, want %q", res.Verdict, SmokeUnknown)
	}
	if res.OK() {
		t.Error("an empty address must never report success")
	}
	if !strings.Contains(res.Reason, errSmokeNoEndpoint.Error()) {
		t.Errorf("reason = %q, want %q", res.Reason, errSmokeNoEndpoint.Error())
	}
	if res.ExitCode != -1 {
		t.Errorf("exit code = %d, want -1 for a probe that never ran", res.ExitCode)
	}
}

// TestSmokeTestWindowsWithoutImageDoesNotConnect proves the Windows refusal is
// reported as "no image", never as a connection failure, and that it happens
// before anything is dialled. The pipe name is one that cannot exist here, so a
// "connect" in the reason would mean the guard was skipped.
func TestSmokeTestWindowsWithoutImageDoesNotConnect(t *testing.T) {
	t.Setenv(SmokeImageEnv, "")

	res := smokeTest(context.Background(), "windows", `\\.\pipe\containerd-containerd`)
	if res.Verdict != SmokeUnknown {
		t.Errorf("verdict = %q, want %q", res.Verdict, SmokeUnknown)
	}
	if res.OK() {
		t.Error("windows with no probe image must never report success")
	}
	if !strings.Contains(res.Reason, SmokeImageEnv) {
		t.Errorf("reason = %q, want it to name the setting that fixes it (%s)", res.Reason, SmokeImageEnv)
	}
	if low := strings.ToLower(res.Reason); strings.Contains(low, "connect") || strings.Contains(low, "dial") {
		t.Errorf("probe tried to connect before checking the image: %q", res.Reason)
	}
	if res.Stage != "connect" {
		t.Errorf("stage = %q, want the probe to have stopped before doing work", res.Stage)
	}
}

// TestSmokeTestAddressCheckedBeforeImage pins the order of the two guards. A
// caller that passed no endpoint has an integration bug, not an image problem,
// and must be told so even on Windows.
func TestSmokeTestAddressCheckedBeforeImage(t *testing.T) {
	t.Setenv(SmokeImageEnv, "")
	res := smokeTest(context.Background(), "windows", "")
	if !strings.Contains(res.Reason, errSmokeNoEndpoint.Error()) {
		t.Errorf("reason = %q, want the missing endpoint to be reported first", res.Reason)
	}
}

func TestSmokeResultOK(t *testing.T) {
	// Only a pass counts as proof. In particular, "unknown" (no registry access)
	// must not be treated as verified by anything reading this.
	for _, tc := range []struct {
		verdict string
		want    bool
	}{
		{SmokePass, true},
		{SmokeFail, false},
		{SmokeUnknown, false},
		{"", false},
	} {
		if got := (SmokeResult{Verdict: tc.verdict}).OK(); got != tc.want {
			t.Errorf("SmokeResult{%q}.OK() = %v, want %v", tc.verdict, got, tc.want)
		}
	}
}

// TestSmokeNamespaceIsNotAWorkloadNamespace guards the isolation claim: the probe
// must run somewhere that can never be mistaken for an operator's containers, and
// it must not reuse the namespace the agent watches.
func TestSmokeNamespaceIsNotAWorkloadNamespace(t *testing.T) {
	switch smokeNamespace {
	case "default", "moby", "k8s.io", "k3s.io", "":
		t.Fatalf("smoke namespace %q is a namespace with real workloads in it", smokeNamespace)
	}
	if !strings.HasPrefix(smokeNamespace, "conman-") {
		t.Errorf("smoke namespace %q should be obviously owned by conman", smokeNamespace)
	}
}

// TestMaxSmokeStageBoundsTheProbe keeps the per-phase bound sane: long enough for
// a slow registry, short enough that it cannot pin the install stream open.
func TestMaxSmokeStageBoundsTheProbe(t *testing.T) {
	if maxSmokeStage < 15*time.Second || maxSmokeStage > 5*time.Minute {
		t.Errorf("maxSmokeStage = %s, wants a bound between 15s and 5m", maxSmokeStage)
	}
}

func TestRandSuffixIsUsable(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 200; i++ {
		s := randSuffix()
		if len(s) != 12 {
			t.Fatalf("randSuffix() = %q, want 12 hex characters", s)
		}
		if seen[s] {
			t.Fatalf("randSuffix repeated %q; concurrent probes would collide", s)
		}
		seen[s] = true
	}
}
