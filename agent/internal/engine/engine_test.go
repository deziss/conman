package engine

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestAssetNamesAreTheRealOnes locks the exact upstream asset names. A wrong
// name is a silent 404 partway through a root-level install, and the failure
// looks like a network problem, so these are written as literals rather than
// compared against the code that builds them.
func TestAssetNamesAreTheRealOnes(t *testing.T) {
	tests := []struct {
		e      Engine
		goarch string
		want   string
	}{
		{Crun, "amd64", "crun-1.31-linux-amd64"},
		{Crun, "arm64", "crun-1.31-linux-arm64"},
		{Runc, "amd64", "runc.amd64"},
		{Runc, "arm64", "runc.arm64"},
	}
	for _, tc := range tests {
		got, err := tc.e.AssetName(tc.goarch)
		if err != nil {
			t.Errorf("%s/%s: %v", tc.e.Name, tc.goarch, err)
			continue
		}
		if got != tc.want {
			t.Errorf("%s/%s asset = %q, want %q", tc.e.Name, tc.goarch, got, tc.want)
		}
		if d := tc.e.SHA256(tc.goarch); len(d) != 64 {
			t.Errorf("%s/%s digest = %q, want 64 hex chars", tc.e.Name, tc.goarch, d)
		}
	}
	if _, err := Runc.AssetName("riscv64"); err == nil {
		t.Error("runc has no riscv64 asset pinned; want an error rather than a 404")
	}
}

func TestURLs(t *testing.T) {
	crunURL, err := Crun.URL("amd64")
	if err != nil {
		t.Fatal(err)
	}
	// crun's release tag has no leading "v"; runc's does. Getting either wrong
	// is a 404.
	if want := "https://github.com/containers/crun/releases/download/1.31/crun-1.31-linux-amd64"; crunURL != want {
		t.Errorf("crun URL = %q, want %q", crunURL, want)
	}
	runcURL, err := Runc.URL("amd64")
	if err != nil {
		t.Fatal(err)
	}
	if want := "https://github.com/opencontainers/runc/releases/download/v1.6.0/runc.amd64"; runcURL != want {
		t.Errorf("runc URL = %q, want %q", runcURL, want)
	}
}

// TestNoEngineOnWindows is the load-bearing negative: every OCI engine in
// existence is a Linux binary, so the bootstrap must never offer to install one
// on Windows. If this ever starts failing it means someone "found" a Windows
// crun build, and the whole Linux-container-on-Windows story needs revisiting.
func TestNoEngineOnWindows(t *testing.T) {
	for _, pair := range [][2]string{{"windows", "amd64"}, {"windows", "arm64"}, {"linux", "ppc64le"}, {"darwin", "arm64"}} {
		if SupportedGoArch(pair[0], pair[1]) {
			t.Errorf("SupportedGoArch(%s/%s) = true, want false", pair[0], pair[1])
		}
		if got := Candidates(pair[0], pair[1]); got != nil {
			t.Errorf("Candidates(%s/%s) = %v, want none", pair[0], pair[1], got)
		}
	}
	for _, pair := range [][2]string{{"linux", "amd64"}, {"linux", "arm64"}} {
		c := Candidates(pair[0], pair[1])
		if len(c) != 2 {
			t.Fatalf("Candidates(%s/%s) = %v, want crun + runc", pair[0], pair[1], c)
		}
		// crun first: the point of this feature is the smallest workable engine.
		if c[0].Name != "crun" {
			t.Errorf("default engine on %s/%s = %s, want crun", pair[0], pair[1], c[0].Name)
		}
	}
}

func TestSelected(t *testing.T) {
	if got, err := Selected("linux", "amd64"); err != nil || got.Name != "crun" {
		t.Errorf("default Selected = %v, %v; want crun", got.Name, err)
	}
	t.Setenv(EngineEnv, "runc")
	if got, err := Selected("linux", "arm64"); err != nil || got.Name != "runc" {
		t.Errorf("Selected with %s=runc = %v, %v; want runc", EngineEnv, got.Name, err)
	}
	// Whitespace and case are operator typos, not refusals.
	t.Setenv(EngineEnv, "  CRUN ")
	if got, err := Selected("linux", "amd64"); err != nil || got.Name != "crun" {
		t.Errorf("Selected with padded value = %v, %v", got.Name, err)
	}
	// An unknown value must be an error. Silently falling back to crun would
	// leave an operator debugging a config they believe took effect.
	t.Setenv(EngineEnv, "rnuc")
	if _, err := Selected("linux", "amd64"); err == nil {
		t.Error("Selected must reject an unknown engine rather than silently defaulting")
	} else if !strings.Contains(err.Error(), EngineEnv) {
		t.Errorf("error should name the env var the operator set: %v", err)
	}
	// Selecting an engine that does not exist for the platform is refused even
	// when the name is valid.
	t.Setenv(EngineEnv, "crun")
	if _, err := Selected("windows", "amd64"); err == nil {
		t.Error("Selected(crun, windows) must fail: no Windows engine binary exists")
	}
}

func TestOnPath(t *testing.T) {
	find := func(name string) (string, error) {
		if name == "runc" {
			return "/usr/sbin/runc", nil
		}
		return "", errors.New("not found")
	}
	if got := OnPath("runc", find); got != "/usr/sbin/runc" {
		t.Errorf("OnPath(runc) = %q", got)
	}
	if got := OnPath("crun", find); got != "" {
		t.Errorf("OnPath(crun) = %q, want empty", got)
	}
}

// TestExistingIn covers the "already sitting in the install dir" lookup. A
// directory must not satisfy it: a leftover /usr/local/bin/crun/ directory would
// otherwise be treated as an installed engine and then fail at exec.
func TestExistingIn(t *testing.T) {
	dir := t.TempDir()
	if got := ExistingIn(dir, "crun"); got != "" {
		t.Errorf("ExistingIn on an empty dir = %q, want empty", got)
	}
	if got := ExistingIn("", "crun"); got != "" {
		t.Errorf("ExistingIn(\"\", …) = %q, want empty", got)
	}
	// The temp dir itself is a directory; asking for it by its own name must not
	// match.
	if got := ExistingIn(filepath.Dir(dir), filepath.Base(dir)); got != "" {
		t.Errorf("a directory must not satisfy ExistingIn, got %q", got)
	}
	bin := filepath.Join(dir, "crun")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := ExistingIn(dir, "crun"); got != bin {
		t.Errorf("ExistingIn = %q, want %q", got, bin)
	}
}

// TestDigestsAreDistinctAndFull is a cheap guard against copy-paste damage in
// the constants: two engines sharing a digest would mean verifying one binary
// and running another.
func TestDigestsAreDistinctAndFull(t *testing.T) {
	all := []string{SHA256CrunAMD64, SHA256CrunARM64, SHA256RuncAMD64, SHA256RuncARM64}
	seen := map[string]string{}
	names := []string{"crun/amd64", "crun/arm64", "runc/amd64", "runc/arm64"}
	for i, d := range all {
		if len(d) != 64 || strings.ToLower(d) != d {
			t.Errorf("%s digest %q is not 64 lowercase hex chars", names[i], d)
		}
		if prev, dup := seen[d]; dup {
			t.Errorf("%s and %s share a digest %s", prev, names[i], d)
		}
		seen[d] = names[i]
	}
}
