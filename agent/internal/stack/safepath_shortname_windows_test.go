//go:build windows

package stack

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/windows"
)

// shortPathOf asks the filesystem for the 8.3 form of p. It returns "" when the
// volume does not hand out short names, which is a configuration, not a bug.
func shortPathOf(t *testing.T, p string) string {
	t.Helper()
	p0, err := syscall.UTF16PtrFromString(p)
	if err != nil {
		t.Fatal(err)
	}
	n, err := windows.GetShortPathName(p0, nil, 0)
	if err != nil {
		return ""
	}
	buf := make([]uint16, n)
	if _, err := windows.GetShortPathName(p0, &buf[0], n); err != nil {
		return ""
	}
	return syscall.UTF16ToString(buf)
}

// longPathOf is the inverse: the spelling the directory entry itself uses.
func longPathOf(t *testing.T, p string) string {
	t.Helper()
	p0, err := syscall.UTF16PtrFromString(p)
	if err != nil {
		t.Fatal(err)
	}
	n, err := windows.GetLongPathName(p0, nil, 0)
	if err != nil || n == 0 {
		return ""
	}
	buf := make([]uint16, n)
	if _, err := windows.GetLongPathName(p0, &buf[0], n); err != nil {
		return ""
	}
	return syscall.UTF16ToString(buf)
}

// sameLocation asks the filesystem whether two spellings open one directory,
// which is the only honest way to compare them here.
func sameLocation(t *testing.T, a, b string) bool {
	t.Helper()
	if a == "" || b == "" {
		return false
	}
	fa, err := os.Stat(a)
	if err != nil {
		return false
	}
	fb, err := os.Stat(b)
	if err != nil {
		return false
	}
	return os.SameFile(fa, fb)
}

// Windows gives one directory two spellings. The shell, %TEMP% and Go's own
// t.TempDir() hand out the 8.3 form while filepath.EvalSymlinks reports the
// long one, so a purely lexical containment check concludes that a directory is
// not inside itself. GitHub's Windows runners hit this for real because their
// profile path (C:\Users\runneradmin) is long enough to be shortened: the CI log
// showed one compose argv holding both C:\Users\RUNNER~1\... and
// C:\Users\runneradmin\... for the same file.
func TestContainmentAcrossShortAndLongSpellings(t *testing.T) {
	long := filepath.Join(t.TempDir(), "SomeVeryLongDirectoryNameForShortName")
	if err := os.MkdirAll(long, 0o755); err != nil {
		t.Fatal(err)
	}
	short := shortPathOf(t, long)
	if short == "" || strings.EqualFold(short, long) {
		t.Skip("this volume does not hand out distinct 8.3 names")
	}
	// Expanding the short leaf must land on the same directory the long spelling
	// names. Comparing canonical forms rather than strings, because an *ancestor*
	// handed to the test already arrives shortened (%TEMP% on a CI runner is
	// C:\Users\RUNNER~1) and expanding the leaf exposes that ancestor's long
	// spelling too - a true fact about the filesystem, not a disagreement.
	if got, want := longPathOf(t, short), long; !sameLocation(t, got, want) {
		t.Fatalf("short name %q does not name the same directory as %q (got %q)", short, want, got)
	}

	override := filepath.Join(short, "prod.override.yml")
	if err := os.WriteFile(override, []byte("services: {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// The caller holds the short spelling; the file resolves to the long one.
	if _, err := EnsureContained(short, override); err != nil {
		t.Errorf("EnsureContained refused a file inside its own root: %v", err)
	}
	viaLong := filepath.Join(long, "prod.override.yml")
	if _, err := EnsureContained(short, viaLong); err != nil {
		t.Errorf("EnsureContained refused %q, which is inside %q: %v", viaLong, short, err)
	}

	got, err := ResolveContained(short, "prod.override.yml")
	if err != nil {
		t.Fatalf("ResolveContained: %v", err)
	}
	if !pathEqual(filepath.Dir(got), filepath.Clean(short)) {
		t.Errorf("ResolveContained changed the caller's spelling: %q, want it under %q", got, short)
	}
	if _, err := os.Stat(got); err != nil {
		t.Errorf("returned path does not open: %v", err)
	}

	// A sibling override resolved the same way must share the argv prefix, or
	// compose sees two project directories for one stack.
	other := filepath.Join(short, "a.override.yml")
	if err := os.WriteFile(other, []byte("services: {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got2, err := ResolveContained(short, "a.override.yml")
	if err != nil {
		t.Fatalf("ResolveContained: %v", err)
	}
	if filepath.Dir(got) != filepath.Dir(got2) {
		t.Errorf("resolved siblings disagree: %q vs %q", filepath.Dir(got), filepath.Dir(got2))
	}
}

// The two spellings must be judged by the same rule: whichever way the root
// arrives, a path in it is contained and a path outside it is not. A symlinked
// stack file is the interesting case and TestResolveContainedLeavesSymlinkedLeafToTheCaller
// covers it, but os.Symlink needs privileges, so on a runner without them the
// guard for that is the extra_files suite, which does exercise it.
func TestBothSpellingsAgreeOnContainment(t *testing.T) {
	root := filepath.Join(t.TempDir(), "SomeLongStackDirectoryName")
	other := filepath.Join(t.TempDir(), "SomeLongOtherDirectoryName")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	inside := filepath.Join(root, "app.env")
	outside := filepath.Join(other, "app.env")
	for _, r := range []string{root, shortPathOf(t, root)} {
		if r == "" {
			continue
		}
		if _, err := EnsureContained(r, inside); err != nil {
			t.Errorf("EnsureContained(%q, %q): %v", r, inside, err)
		}
		if _, err := EnsureContained(r, outside); err == nil {
			t.Errorf("EnsureContained(%q, %q) accepted a path outside the root", r, outside)
		}
	}
}

// The short form must not become a way out: a directory genuinely outside the
// root is refused whichever spelling it arrives in.
func TestShortNamesCannotEscapeTheRoot(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "stack")
	outside := filepath.Join(base, "SomeOtherLongDirectoryNameHere")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	short := shortPathOf(t, outside)
	if short == "" || strings.EqualFold(short, outside) {
		t.Skip("this volume does not hand out distinct 8.3 names")
	}

	target := filepath.Join(short, "stolen.env")
	if _, err := EnsureContained(root, target); err == nil {
		t.Errorf("EnsureContained accepted %q as inside %q", target, root)
	}
	if _, err := ResolveContained(root, filepath.Join("..", filepath.Base(outside), "stolen.env")); err == nil {
		t.Error("ResolveContained accepted a parent traversal")
	}
}
