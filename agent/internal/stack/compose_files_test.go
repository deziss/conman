package stack

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	conmanruntime "conman-agent/internal/runtime"
)

// fakeDocker puts a stand-in "docker" on PATH that appends each argv element it
// is given, one per line, to a file. Recording argv is the only way to pin the
// `-f` list: the assertions are about what the deploy is actually handed, not
// about what the resolver returned.
//
// The recorder must exist under the platform's executable name (Go's LookPath
// consults PATHEXT on Windows), and the test asserts the recorder really ran, so
// a stand-in that is never picked up fails loudly instead of passing vacuously.
func fakeDocker(t *testing.T) (recordPath string) {
	t.Helper()
	dir := t.TempDir()
	recordPath = filepath.Join(dir, "argv.txt")

	var name, body string
	if runtime.GOOS == "windows" {
		// The redirect goes first: `echo %~1>>file` would be misparsed whenever an
		// argument ends in a digit.
		name = "docker.bat"
		body = "@echo off\r\n:loop\r\nif \"%~1\"==\"\" goto end\r\n>>\"" + recordPath + "\" echo %~1\r\nshift\r\ngoto loop\r\n:end\r\n"
	} else {
		name = "docker"
		body = "#!/bin/sh\nprintf '%s\\n' \"$@\" >> '" + recordPath + "'\n"
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return recordPath
}

// recordedArgs returns the argv lines the stand-in captured, and fails if it
// never ran at all.
func recordedArgs(t *testing.T, recordPath string) []string {
	t.Helper()
	b, err := os.ReadFile(recordPath)
	if err != nil {
		t.Fatalf("stand-in docker was never invoked (the test would pass for the wrong reason): %v", err)
	}
	var out []string
	for _, line := range strings.Split(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n") {
		if line != "" {
			out = append(out, strings.TrimRight(line, " "))
		}
	}
	return out
}

// importMetaStack writes a stack directory with the given recorded overrides
// present on disk (unless a name is listed in absent).
func importMetaStack(t *testing.T, storage *Storage, name string, extras, absent []string) string {
	t.Helper()
	dir := storage.GetStackDir(name)
	if _, err := storage.WriteStackFiles(name, "services:\n  app:\n    image: alpine\n", "FOO=bar\n", "imported"); err != nil {
		t.Fatal(err)
	}
	for _, rel := range extras {
		if contains(absent, rel) {
			continue
		}
		writeStackTestFile(t, dir, rel, "services:\n  app:\n    restart: always\n")
	}
	if err := WriteImportMeta(dir, ImportMeta{ExtraComposeFiles: extras}); err != nil {
		t.Fatal(err)
	}
	return dir
}

func contains(haystack []string, needle string) bool {
	for _, s := range haystack {
		if s == needle {
			return true
		}
	}
	return false
}

func TestResolveComposeFilesKeepsRecordedOrder(t *testing.T) {
	storage := NewStorageWithBaseDir(filepath.Join(t.TempDir(), "stacks"))
	dir := importMetaStack(t, storage, "multi", []string{"z-override.yml", "a-override.yml", "nested/deep.yml"}, nil)

	got := ResolveComposeFiles(dir)
	want := []string{
		filepath.Join(dir, "docker-compose.yml"),
		filepath.Join(dir, "z-override.yml"),
		filepath.Join(dir, "a-override.yml"),
		filepath.Join(dir, "nested", "deep.yml"),
	}
	if len(got.Files) != len(want) {
		t.Fatalf("files = %v, want %v", got.Files, want)
	}
	for i := range want {
		if got.Files[i] != want[i] {
			t.Errorf("file %d = %q, want %q (compose merges left-to-right, so order is semantics)", i, got.Files[i], want[i])
		}
	}
	if len(got.Warnings) != 0 {
		t.Errorf("unexpected warnings: %v", got.Warnings)
	}

	// -f pairs, in the same order, ready for argv.
	args := got.Args()
	if len(args) != 2*len(want) || args[0] != "-f" || args[2] != "-f" {
		t.Fatalf("Args() = %v", args)
	}
}

func TestResolveComposeFilesSingleFileUnchanged(t *testing.T) {
	storage := NewStorageWithBaseDir(filepath.Join(t.TempDir(), "stacks"))
	dir := storage.GetStackDir("plain")
	if _, err := storage.WriteStackFiles("plain", "services:\n  app:\n    image: alpine\n", "", "managed"); err != nil {
		t.Fatal(err)
	}

	got := ResolveComposeFiles(dir)
	want := []string{filepath.Join(dir, "docker-compose.yml")}
	if len(got.Files) != 1 || got.Files[0] != want[0] {
		t.Errorf("files = %v, want %v", got.Files, want)
	}
	// A stack with no overrides must not gain any argv at all.
	if args := got.ArgsWithOverrides(); args != nil {
		t.Errorf("ArgsWithOverrides() = %v, want none", args)
	}
}

func TestResolveComposeFilesSkipsMissingOverride(t *testing.T) {
	storage := NewStorageWithBaseDir(filepath.Join(t.TempDir(), "stacks"))
	dir := importMetaStack(t, storage, "stale", []string{"present.yml", "deleted.yml", "also-present.yml"}, []string{"deleted.yml"})

	got := ResolveComposeFiles(dir)
	want := []string{
		filepath.Join(dir, "docker-compose.yml"),
		filepath.Join(dir, "present.yml"),
		filepath.Join(dir, "also-present.yml"),
	}
	if len(got.Files) != len(want) {
		t.Fatalf("a missing override broke the file set: %v, want %v", got.Files, want)
	}
	for i := range want {
		if got.Files[i] != want[i] {
			t.Errorf("file %d = %q, want %q", i, got.Files[i], want[i])
		}
	}
	if len(got.Warnings) != 1 || !strings.Contains(got.Warnings[0], "deleted.yml") {
		t.Errorf("the skipped override was not surfaced: %v", got.Warnings)
	}
}

func TestResolveComposeFilesRejectsUntrustedSidecarPaths(t *testing.T) {
	storage := NewStorageWithBaseDir(filepath.Join(t.TempDir(), "stacks"))
	dir := storage.GetStackDir("hostile")
	if _, err := storage.WriteStackFiles("hostile", "services:\n  app:\n    image: alpine\n", "", "imported"); err != nil {
		t.Fatal(err)
	}
	writeStackTestFile(t, dir, "good.yml", "services:\n  app:\n    restart: always\n")

	// Everything here escapes the stack directory in some way, or is a duplicate
	// of the base file; "good.yml" is the only legitimate entry and must be the
	// only one that survives.
	hostile := []string{
		"../../etc/passwd.yml",
		filepath.Join("..", "sibling.yml"),
		"/etc/passwd",
		`C:\Windows\win.ini`,
		"docker-compose.yml",
		"./docker-compose.yml",
		"",
		"subdir",
	}
	writeStackTestFile(t, filepath.Dir(dir), "sibling.yml", "services: {}\n")
	if err := os.MkdirAll(filepath.Join(dir, "subdir"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := WriteImportMeta(dir, ImportMeta{ExtraComposeFiles: append([]string{"good.yml"}, hostile...)}); err != nil {
		t.Fatal(err)
	}

	got := ResolveComposeFiles(dir)
	if len(got.Files) != 2 {
		t.Fatalf("untrusted sidecar entries reached the command: %v", got.Files)
	}
	if got.Files[1] != filepath.Join(dir, "good.yml") {
		t.Errorf("files[1] = %q, want %q", got.Files[1], filepath.Join(dir, "good.yml"))
	}
	for _, f := range got.Files {
		if _, err := EnsureContained(dir, f); err != nil {
			t.Errorf("resolved path escaped the stack directory: %v", err)
		}
	}
	if len(got.Warnings) != len(hostile) {
		t.Errorf("rejected entries = %d, want %d: %v", len(got.Warnings), len(hostile), got.Warnings)
	}
}

func TestResolveComposeFilesNoSidecarIsNotAnError(t *testing.T) {
	dir := t.TempDir()
	got := ResolveComposeFiles(dir)
	if len(got.Files) != 1 || len(got.Warnings) != 0 {
		t.Errorf("empty directory gave %v / %v", got.Files, got.Warnings)
	}
}

func TestReconcileStackPassesEveryOverrideInOrder(t *testing.T) {
	record := fakeDocker(t)
	storage := NewStorageWithBaseDir(filepath.Join(t.TempDir(), "stacks"))
	dir := importMetaStack(t, storage, "deploy-multi", []string{"bbb.override.yml", "aaa.override.yml"}, nil)

	result, err := ReconcileStack(context.Background(), storage, ReconcileRequest{
		Name:           "deploy-multi",
		ComposeContent: "services:\n  app:\n    image: alpine\n",
		EnvContent:     "FOO=bar\n",
	}, conmanruntime.NewDockerComposeRunner())
	if err != nil {
		out := ""
		if result != nil {
			out = result.Output
		}
		t.Fatalf("reconcile failed: %v\n%s", err, out)
	}

	argv := recordedArgs(t, record)
	base := filepath.Join(dir, "docker-compose.yml")
	second := filepath.Join(dir, "bbb.override.yml")
	third := filepath.Join(dir, "aaa.override.yml")

	assertSubsequence(t, argv, []string{"-f", base, "-f", second, "-f", third})
	if i := indexOf(argv, third); i < indexOf(argv, second) {
		t.Errorf("overrides were reordered: %v", argv)
	}
	if len(result.ComposeFiles) != 3 {
		t.Errorf("result.ComposeFiles = %v", result.ComposeFiles)
	}
}

func TestReconcileStackSingleFileArgvUnchanged(t *testing.T) {
	record := fakeDocker(t)
	storage := NewStorageWithBaseDir(filepath.Join(t.TempDir(), "stacks"))
	dir := storage.GetStackDir("solo")

	if _, err := ReconcileStack(context.Background(), storage, ReconcileRequest{
		Name:           "solo",
		ComposeContent: "services:\n  app:\n    image: alpine\n",
		EnvContent:     "FOO=bar\n",
	}, conmanruntime.NewDockerComposeRunner()); err != nil {
		t.Fatal(err)
	}

	argv := recordedArgs(t, record)
	want := []string{
		"compose", "-f", filepath.Join(dir, "docker-compose.yml"),
		"--env-file", filepath.Join(dir, ".env"),
		"up", "-d", "--remove-orphans", "--no-build",
	}
	if len(argv) != len(want) {
		t.Fatalf("argv changed shape for a single-file stack:\n got %v\nwant %v", argv, want)
	}
	for i := range want {
		if argv[i] != want[i] {
			t.Fatalf("argv[%d] = %q, want %q", i, argv[i], want[i])
		}
	}
}

func TestReconcileStackSurvivesMissingAndHostileOverrides(t *testing.T) {
	record := fakeDocker(t)
	storage := NewStorageWithBaseDir(filepath.Join(t.TempDir(), "stacks"))
	dir := storage.GetStackDir("mixed")
	if _, err := storage.WriteStackFiles("mixed", "services:\n  app:\n    image: alpine\n", "FOO=bar\n", "imported"); err != nil {
		t.Fatal(err)
	}
	writeStackTestFile(t, dir, "real.yml", "services:\n  app:\n    restart: always\n")
	writeStackTestFile(t, filepath.Dir(dir), "escape.yml", "services: {}\n")
	if err := WriteImportMeta(dir, ImportMeta{ExtraComposeFiles: []string{"gone.yml", "real.yml", "../escape.yml"}}); err != nil {
		t.Fatal(err)
	}

	result, err := ReconcileStack(context.Background(), storage, ReconcileRequest{
		Name:           "mixed",
		ComposeContent: "services:\n  app:\n    image: alpine\n",
		EnvContent:     "FOO=bar\n",
	}, conmanruntime.NewDockerComposeRunner())
	if err != nil {
		t.Fatalf("a stale or hostile sidecar must not fail the deploy: %v", err)
	}

	argv := recordedArgs(t, record)
	assertSubsequence(t, argv, []string{"-f", filepath.Join(dir, "docker-compose.yml"), "-f", filepath.Join(dir, "real.yml")})
	for _, a := range argv {
		if a == "escape.yml" || strings.Contains(a, "escape.yml") {
			t.Errorf("a traversal path reached argv: %v", argv)
		}
		if strings.Contains(strings.ToLower(a), "..\\") || strings.Contains(a, "../") {
			t.Errorf("a traversal path reached argv: %v", argv)
		}
	}
	if strings.Contains(strings.Join(argv, " "), "gone.yml") {
		t.Errorf("a missing override reached argv: %v", argv)
	}
	if len(result.Warnings) != 2 {
		t.Errorf("warnings = %v, want one for the missing file and one for the traversal", result.Warnings)
	}
}

func assertSubsequence(t *testing.T, argv, want []string) {
	t.Helper()
	needle := strings.Join(want, "\x00")
	hay := strings.Join(argv, "\x00")
	if !strings.Contains(hay, needle) {
		t.Fatalf("argv does not contain %v in order:\n%v", want, argv)
	}
}

func indexOf(haystack []string, needle string) int {
	for i, s := range haystack {
		if s == needle {
			return i
		}
	}
	return -1
}

// TestResolveComposeFilesAddsScaleOverrideLast checks that a conman scale override
// in the stack directory is part of every compose run, after the base file, so a
// replica count survives `up -d --remove-orphans`.
func TestResolveComposeFilesAddsScaleOverrideLast(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "docker-compose.yml"), []byte("services: {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if set := ResolveComposeFiles(dir); len(set.Files) != 1 || len(set.ArgsWithOverrides()) != 0 {
		t.Fatalf("single file stack without override changed: %+v", set.Files)
	}

	override := filepath.Join(dir, conmanruntime.ScaleOverrideFileName)
	if err := os.WriteFile(override, []byte("services: {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	set := ResolveComposeFiles(dir)
	if len(set.Files) != 2 {
		t.Fatalf("files = %v, want base then scale override", set.Files)
	}
	if set.Files[0] != filepath.Join(dir, "docker-compose.yml") || set.Files[1] != override {
		t.Fatalf("merge order wrong: %v", set.Files)
	}
	if args := set.ArgsWithOverrides(); len(args) != 4 {
		t.Fatalf("args = %v, want both -f pairs", args)
	}
}
