package stack

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ResolveContained must hand back the spelling the caller used. Compose argv is
// assembled from paths the caller built with filepath.Join plus paths this
// function returned, and one command line naming the same directory two ways
// makes compose resolve build contexts and its project name inconsistently.
func TestResolveContainedKeepsCallerSpelling(t *testing.T) {
	base := t.TempDir()
	realRoot := filepath.Join(base, "real")
	if err := os.MkdirAll(realRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	linkRoot := filepath.Join(base, "link")
	if err := os.Symlink(realRoot, linkRoot); err != nil {
		t.Skipf("cannot create symlink here: %v", err)
	}
	if err := os.WriteFile(filepath.Join(realRoot, "prod.override.yml"), []byte("services: {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	got, err := ResolveContained(linkRoot, "prod.override.yml")
	if err != nil {
		t.Fatalf("ResolveContained: %v", err)
	}
	if !strings.EqualFold(filepath.Dir(got), filepath.Clean(linkRoot)) {
		t.Errorf("ResolveContained returned %q, want it spelled under the root it was given (%q)", got, linkRoot)
	}
	// It must still be readable through the returned path.
	if _, err := os.Stat(got); err != nil {
		t.Errorf("returned path is not usable: %v", err)
	}
}

// A root reached through a symlink is still contained: what matters is where it
// really sits, not how the caller spelled it.
func TestEnsureContainedAcceptsEquivalentSpelling(t *testing.T) {
	base := t.TempDir()
	target := filepath.Join(base, "target", "stacks")
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(filepath.Join(base, "target"), link); err != nil {
		t.Skipf("cannot create symlink here: %v", err)
	}

	inside := filepath.Join(link, "demo", "docker-compose.yml")
	if _, err := EnsureContained(link, inside); err != nil {
		t.Errorf("EnsureContained refused its own root: %v", err)
	}
	// Same file, spelled through the real directory: still inside the linked root.
	viaReal := filepath.Join(target, "demo", "docker-compose.yml")
	if _, err := EnsureContained(link, viaReal); err != nil {
		t.Errorf("EnsureContained refused %q, which is inside %q: %v", viaReal, link, err)
	}
}

// ResolveContained is not where a symlink *below* the root gets policed. A stack
// file that happens to be a link is replaced rather than refused, and the code
// about to write validates its own parent chain (ExtraTxn.containedTarget).
// Pinning the contract stops a future "hardening" of this helper from rejecting
// stack files that used to work.
func TestResolveContainedLeavesSymlinkedLeafToTheCaller(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "stack")
	outside := filepath.Join(base, "outside")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(outside, "etc-passwd")
	if err := os.WriteFile(target, []byte("root:x:0:0"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "passwd")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("cannot create symlink here: %v", err)
	}

	got, err := ResolveContained(root, "passwd")
	if err != nil {
		t.Fatalf("ResolveContained: %v", err)
	}
	if want := filepath.Join(root, "passwd"); got != want {
		t.Errorf("ResolveContained = %q, want the caller's spelling %q", got, want)
	}
	// The escape that matters is refused one layer up, where a write would
	// actually land.
	if _, err := EnsureContained(root, target); err == nil {
		t.Error("EnsureContained accepted a path outside the root")
	}
}

// A directory whose name merely begins with the root's name is not inside it.
func TestEnsureContainedRefusesSiblingWithSharedPrefix(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "stacks")
	elsewhere := filepath.Join(base, "stacks-evil")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(elsewhere, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := EnsureContained(root, filepath.Join(elsewhere, "override.yaml")); err == nil {
		t.Fatal("a sibling sharing the root's prefix was accepted as contained")
	}
	// And the genuine child still has to pass, or the check is useless.
	if _, err := EnsureContained(root, filepath.Join(root, "override.yaml")); err != nil {
		t.Errorf("a contained path was refused: %v", err)
	}
}

// canonicalContainer resolves the directory and hands the leaf back untouched.
// That split is the whole contract: resolving the leaf as well would let a
// symlinked stack file decide where it lives, and the callers here replace such
// a link rather than follow it.
func TestCanonicalContainerKeepsTheLeaf(t *testing.T) {
	base := t.TempDir()
	stack := filepath.Join(base, "stack")
	if err := os.MkdirAll(stack, 0o755); err != nil {
		t.Fatal(err)
	}
	// The directory part *is* canonicalized, so the expectation has to be built
	// from the resolved parent. On a Windows runner the input can arrive with an
	// 8.3 component that legitimately comes back expanded, and asserting the
	// caller's spelling here would be asserting the opposite of what this
	// function is for.
	stackReal, err := canonicalPath(stack)
	if err != nil {
		t.Fatalf("canonicalPath(%q): %v", stack, err)
	}

	got, err := canonicalContainer(filepath.Join(stack, "app.env"))
	if err != nil {
		t.Fatalf("canonicalContainer: %v", err)
	}
	if want := filepath.Join(stackReal, "app.env"); got != want {
		t.Errorf("canonicalContainer = %q, want %q", got, want)
	}
	// A missing leaf is as much a part of the directory's contents as one that
	// exists yet, so the name still has to survive.
	got, err = canonicalContainer(filepath.Join(stack, "not", "there.yaml"))
	if err != nil {
		t.Fatalf("canonicalContainer on a missing path: %v", err)
	}
	if want := filepath.Join(stackReal, "not", "there.yaml"); got != want {
		t.Errorf("canonicalContainer = %q, want %q", got, want)
	}
	// The volume root has no directory to resolve, and must not lose its name.
	root := filepath.VolumeName(filepath.Clean(base)) + string(filepath.Separator)
	if got, err := canonicalContainer(root); err != nil || got != filepath.Clean(root) {
		t.Errorf("canonicalContainer(%q) = %q, %v", root, got, err)
	}
}

// Stacks are created before their directory exists and pushes target
// repositories that are not there yet, so a missing leaf must resolve through
// its nearest existing ancestor rather than erroring.
func TestCanonicalPathResolvesMissingLeaf(t *testing.T) {
	base := t.TempDir()
	missing := filepath.Join(base, "a", "b", "c.git")

	got, err := canonicalPath(missing)
	if err != nil {
		t.Fatalf("canonicalPath on a missing path: %v", err)
	}
	if !strings.HasSuffix(got, filepath.Join("a", "b", "c.git")) {
		t.Errorf("canonicalPath(%q) = %q, want the missing tail preserved", missing, got)
	}
	// Containment has to be judged in canonical space. When base itself arrived
	// shortened, the long spelling of an existing ancestor is not lexically
	// inside base even though it is the same directory.
	baseReal, err := canonicalPath(filepath.Clean(base))
	if err != nil {
		t.Fatalf("canonicalPath(%q): %v", base, err)
	}
	if !pathInside(baseReal, got) {
		t.Errorf("canonicalPath(%q) = %q, which left %q", missing, got, baseReal)
	}
	// And it must still be the same directory, which is the property callers
	// actually rely on when they compare against a path they built themselves.
	parentReal, err := canonicalPath(filepath.Join(base, "a", "b"))
	if err != nil {
		t.Fatalf("canonicalPath on the ancestor: %v", err)
	}
	if filepath.Dir(got) != parentReal {
		t.Errorf("canonicalPath(%q) = %q, want it under the resolved ancestor %q", missing, got, parentReal)
	}
}
