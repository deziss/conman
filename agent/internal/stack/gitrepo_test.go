package stack

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// These tests drive CloneTo and PushDir through go-git's real transport by
// serving a local bare repository over file://. That is the only honest way to
// prove the shallow clone, ref fallback, .git removal and commit-on-push logic
// actually run, rather than only that the argument validators pass.
//
// They skip when git is absent, so a build image without git (the agent's alpine
// image has none) is not broken by them.

func gitAvailable(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed; skipping tests that shell out to it")
	}
	// Commits need an identity, and a developer's global config must not change
	// what these tests seed.
	t.Setenv("GIT_AUTHOR_NAME", "ConMan Test")
	t.Setenv("GIT_AUTHOR_EMAIL", "test@conman.local")
	t.Setenv("GIT_COMMITTER_NAME", "ConMan Test")
	t.Setenv("GIT_COMMITTER_EMAIL", "test@conman.local")

	empty := filepath.Join(t.TempDir(), "empty-config")
	if err := os.WriteFile(empty, nil, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", empty)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
}

// fileURL turns a local path into the file:// URL form git accepts on both POSIX
// and Windows.
func fileURL(path string) string {
	return "file:///" + strings.TrimPrefix(filepath.ToSlash(path), "/")
}

// makeBareRepo seeds one commit with the given files and returns the bare
// repository's path.
func makeBareRepo(t *testing.T, branch string, files map[string]string) string {
	t.Helper()
	tmp := t.TempDir()
	work := filepath.Join(tmp, "seed")
	if err := os.MkdirAll(work, 0755); err != nil {
		t.Fatal(err)
	}
	for name, content := range files {
		writeStackTestFile(t, work, name, content)
	}

	runGit := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}

	runGit(work, "init", "--initial-branch="+branch)
	runGit(work, "add", "-A")
	runGit(work, "commit", "-m", "seed")

	bare := filepath.Join(tmp, "remote.git")
	runGit(tmp, "clone", "--bare", work, bare)
	return bare
}

func TestCloneToFetchesAndDropsGitMetadata(t *testing.T) {
	gitAvailable(t)
	bare := makeBareRepo(t, "main", map[string]string{
		"docker-compose.yml": demoCompose,
		"app/conf.txt":       "hello\n",
	})

	dir := filepath.Join(t.TempDir(), "clone")
	src, err := CloneTo(dir, GitCloneOptions{URL: fileURL(bare), LocalRoots: []string{filepath.Dir(bare)}})
	if err != nil {
		t.Fatalf("CloneTo: %v", err)
	}
	if src.Commit == "" {
		t.Error("no commit recorded")
	}
	if src.Ref != "main" {
		t.Errorf("ref = %q, want main", src.Ref)
	}
	if _, err := os.Stat(filepath.Join(src.Dir, "docker-compose.yml")); err != nil {
		t.Errorf("compose file missing: %v", err)
	}
	// Repository metadata must not travel into the managed tree: it would end up
	// in the build context and in every backup.
	if _, err := os.Stat(filepath.Join(src.Dir, ".git")); !os.IsNotExist(err) {
		t.Error(".git survived the clone")
	}
}

func TestCloneToHonoursRefAndSubdir(t *testing.T) {
	gitAvailable(t)
	bare := makeBareRepo(t, "main", map[string]string{
		"deploy/docker-compose.yml": demoCompose,
		"README.md":                 "top level\n",
	})
	url := fileURL(bare)

	dir := filepath.Join(t.TempDir(), "clone")
	src, err := CloneTo(dir, GitCloneOptions{URL: url, Ref: "main", Subdir: "deploy", LocalRoots: []string{filepath.Dir(bare)}})
	if err != nil {
		t.Fatalf("CloneTo with subdir: %v", err)
	}
	if _, err := os.Stat(filepath.Join(src.Dir, "docker-compose.yml")); err != nil {
		t.Errorf("subdirectory root is wrong: %v", err)
	}

	// A missing ref must fail by name. Silently importing the default branch when
	// the operator asked for a tag is how the wrong stack reaches production.
	bad, err := CloneTo(filepath.Join(t.TempDir(), "c2"), GitCloneOptions{URL: url, Ref: "no-such-branch", LocalRoots: []string{filepath.Dir(bare)}})
	if err == nil {
		t.Fatalf("expected an error for a missing ref, got %+v", bad)
	}
	if !strings.Contains(err.Error(), "no-such-branch") {
		t.Errorf("error should name the ref: %v", err)
	}
}

func TestCloneToRejectsUnusableURL(t *testing.T) {
	if _, err := CloneTo(filepath.Join(t.TempDir(), "x"), GitCloneOptions{URL: "/etc"}); err == nil {
		t.Error("a local path was accepted as a repository URL")
	}
}

func TestPushDirPublishesStack(t *testing.T) {
	gitAvailable(t)
	bare := makeBareRepo(t, "main", map[string]string{"README.md": "existing\n"})
	url := fileURL(bare)

	src := t.TempDir()
	writeStackTestFile(t, src, "docker-compose.yml", demoCompose)
	writeStackTestFile(t, src, "app/conf.txt", "value\n")

	commit, err := PushDir(src, GitPushOptions{URL: url, Ref: "main", Message: "publish stack", LocalRoots: []string{filepath.Dir(bare)}})
	if err != nil {
		t.Fatalf("PushDir: %v", err)
	}
	if len(commit) != 40 {
		t.Errorf("commit = %q", commit)
	}

	// Read it back rather than trusting the return value.
	verify := filepath.Join(t.TempDir(), "verify")
	out, err := exec.Command("git", "clone", bare, verify).CombinedOutput()
	if err != nil {
		t.Fatalf("verify clone: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(verify, "docker-compose.yml")); err != nil {
		t.Errorf("pushed tree is missing the compose file: %v", err)
	}
	if _, err := os.Stat(filepath.Join(verify, "app", "conf.txt")); err != nil {
		t.Errorf("nested file was not pushed: %v", err)
	}
	// The tree pushed is exactly the stack, so the seeded README - which is not
	// part of it - must be gone.
	if _, err := os.Stat(filepath.Join(verify, "README.md")); !os.IsNotExist(err) {
		t.Error("files outside the stack survived the push")
	}
}

func TestPushDirInitialCommitOnEmptyRemote(t *testing.T) {
	gitAvailable(t)
	tmp := t.TempDir()
	bare := filepath.Join(tmp, "empty.git")
	if out, err := exec.Command("git", "init", "--bare", "--initial-branch=main", bare).CombinedOutput(); err != nil {
		t.Fatalf("init bare: %v\n%s", err, out)
	}

	src := t.TempDir()
	writeStackTestFile(t, src, "docker-compose.yml", demoCompose)

	if _, err := PushDir(src, GitPushOptions{URL: fileURL(bare), Ref: "main", LocalRoots: []string{tmp}}); err != nil {
		t.Fatalf("push to an empty remote should create the first commit: %v", err)
	}
	verify := filepath.Join(tmp, "verify")
	if out, err := exec.Command("git", "clone", bare, verify).CombinedOutput(); err != nil {
		t.Fatalf("verify clone: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(verify, "docker-compose.yml")); err != nil {
		t.Error("first commit did not land on the requested branch")
	}
}

func TestPushDirIsIdempotent(t *testing.T) {
	gitAvailable(t)
	bare := makeBareRepo(t, "main", map[string]string{"README.md": "existing\n"})
	url := fileURL(bare)

	src := t.TempDir()
	writeStackTestFile(t, src, "docker-compose.yml", demoCompose)

	roots := []string{filepath.Dir(bare)}
	if _, err := PushDir(src, GitPushOptions{URL: url, Ref: "main", LocalRoots: roots}); err != nil {
		t.Fatalf("first PushDir: %v", err)
	}
	// The second identical push must say "nothing to do" instead of adding an
	// empty commit every time somebody opens the export dialog.
	if _, err := PushDir(src, GitPushOptions{URL: url, Ref: "main", LocalRoots: roots}); err != ErrNothingToPush {
		t.Errorf("second PushDir = %v, want ErrNothingToPush", err)
	}
}

// PushDir commits on top of the remote branch rather than replacing it, so work
// somebody else pushed keeps its history even though the tree is taken from the
// stack. If this ever starts force-pushing, an operator's commits disappear with no
// warning.
func TestPushDirKeepsRemoteHistory(t *testing.T) {
	gitAvailable(t)
	bare := makeBareRepo(t, "main", map[string]string{"README.md": "existing\n"})
	url := fileURL(bare)

	src := t.TempDir()
	writeStackTestFile(t, src, "docker-compose.yml", demoCompose)
	roots := []string{filepath.Dir(bare)}
	if _, err := PushDir(src, GitPushOptions{URL: url, Ref: "main", LocalRoots: roots}); err != nil {
		t.Fatalf("first PushDir: %v", err)
	}

	// Advance the branch from somewhere else.
	other := filepath.Join(t.TempDir(), "other")
	run := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return string(out)
	}
	run(t.TempDir(), "clone", bare, other)
	if err := os.WriteFile(filepath.Join(other, "OTHER.md"), []byte("someone else's work\n"), 0644); err != nil {
		t.Fatal(err)
	}
	run(other, "add", "-A")
	run(other, "commit", "-m", "third-party commit")
	run(other, "push", "origin", "main")

	if _, err := PushDir(src, GitPushOptions{URL: url, Ref: "main", LocalRoots: roots}); err != nil {
		t.Fatalf("PushDir on top of a moved branch: %v", err)
	}

	verify := filepath.Join(t.TempDir(), "verify")
	run(t.TempDir(), "clone", bare, verify)
	log := run(verify, "log", "--format=%s")
	if !strings.Contains(log, "third-party commit") {
		t.Errorf("the third-party commit was not kept; log was:\n%s", log)
	}
}

func TestPushDirRejectsBadInput(t *testing.T) {
	if _, err := PushDir(t.TempDir(), GitPushOptions{URL: "/local/path"}); err == nil {
		t.Error("a local path was accepted as a push target")
	}
	if _, err := PushDir(filepath.Join(t.TempDir(), "missing"), GitPushOptions{URL: "https://example.invalid/x.git"}); err == nil {
		t.Error("a missing stack directory was accepted")
	}
	if _, err := PushDir(t.TempDir(), GitPushOptions{URL: "https://example.invalid/x.git", Ref: "bad ref"}); err == nil {
		t.Error("an invalid ref was accepted")
	}
	// A file:// target with no allow-list must be refused before anything is
	// written. Pushing to an arbitrary host path would otherwise be a way to
	// overwrite any repository the agent's user can read.
	if _, err := PushDir(t.TempDir(), GitPushOptions{URL: fileURL(t.TempDir())}); err == nil {
		t.Error("an unrestricted file:// push target was accepted")
	}
	if err := validateLocalGitURL(fileURL(t.TempDir()), nil); err == nil {
		t.Error("an unrestricted file:// URL was accepted by the allow-list check")
	}
}

func TestValidatePrivateKeyRejectsUnusableKeys(t *testing.T) {
	if err := ValidatePrivateKey("not a key", ""); err == nil {
		t.Error("garbage was accepted as a private key")
	}
	if err := ValidatePrivateKey("not a key", "passphrase"); err == nil {
		t.Error("an undecryptable key was accepted")
	}
	if err := ValidatePrivateKey("-----BEGIN OPENSSH PRIVATE KEY-----\nnope\n-----END OPENSSH PRIVATE KEY-----", ""); err == nil {
		t.Error("a malformed key was accepted")
	}
}

func TestGitAuthFormattingHidesSecrets(t *testing.T) {
	a := &GitAuth{Username: "octocat", Password: "super-secret-token", PrivateKeyPEM: "PEMDATA"}
	s := a.String()
	if strings.Contains(s, "super-secret-token") || strings.Contains(s, "PEMDATA") {
		t.Errorf("String() leaked a secret: %s", s)
	}
	if !strings.Contains(s, "octocat") || !strings.Contains(s, "present") {
		t.Errorf("String() is not useful: %s", s)
	}
	if r := a.Redact(); r.Password != "" || r.PrivateKeyPEM != "" || r.Username != "octocat" {
		t.Errorf("Redact = %+v", r)
	}
}

func TestGitAuthSelection(t *testing.T) {
	// Falling through to an anonymous ssh attempt produces go-git's opaque
	// "auth unsupported"; refusing early with a reason is actionable.
	if _, err := (&GitAuth{Username: "git", Password: "x"}).sshAuth(); err == nil {
		t.Error("ssh auth without a private key should be refused")
	}
	if (&GitAuth{}).UsesSSH() {
		t.Error("empty auth should not select ssh")
	}
	basic := (&GitAuth{Password: "tok"}).httpAuth()
	if basic == nil || basic.Username != "git" {
		t.Errorf("token-only http auth = %+v, want username \"git\"", basic)
	}
	if (&GitAuth{}).httpAuth() != nil {
		t.Error("empty auth should not produce a basic-auth header")
	}
}

func TestReplaceWorkingTreeMirrorsSource(t *testing.T) {
	dest := t.TempDir()
	writeStackTestFile(t, dest, ".git/HEAD", "ref: refs/heads/main\n")
	writeStackTestFile(t, dest, "stale.txt", "old\n")

	src := t.TempDir()
	writeStackTestFile(t, src, "docker-compose.yml", demoCompose)
	writeStackTestFile(t, src, "sub/a.txt", "a\n")
	writeStackTestFile(t, src, "node_modules/x/index.js", "junk\n")

	if err := replaceWorkingTree(dest, src); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dest, "docker-compose.yml")); err != nil {
		t.Error("compose file was not copied")
	}
	if _, err := os.Stat(filepath.Join(dest, "sub", "a.txt")); err != nil {
		t.Error("nested file was not copied")
	}
	if _, err := os.Stat(filepath.Join(dest, "stale.txt")); !os.IsNotExist(err) {
		t.Error("a file absent from the source survived in the destination")
	}
	// The scratch clone's own metadata is what git needs to push; destroying it
	// would turn every export into a fresh-repository push.
	if _, err := os.Stat(filepath.Join(dest, ".git", "HEAD")); err != nil {
		t.Error("the scratch clone's .git metadata was destroyed")
	}
	if _, err := os.Stat(filepath.Join(dest, "node_modules")); !os.IsNotExist(err) {
		t.Error("junk directories were pushed")
	}
}
