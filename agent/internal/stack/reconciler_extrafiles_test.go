package stack

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	conmanruntime "conman-agent/internal/runtime"
)

// reconcileWithDocker runs ReconcileStack with the docker compose runner, which
// is what the stand-in docker on PATH (stubDockerOnPath) intercepts.
func reconcileWithDocker(ctx context.Context, storage *Storage, req ReconcileRequest) (*ReconcileResult, error) {
	return ReconcileStack(ctx, storage, req, conmanruntime.NewDockerComposeRunner())
}

// stubDockerOnPath puts a stand-in "docker" at the front of PATH that appends
// each argv element to a record file and exits with the given code. Deploy
// failures are otherwise untestable without a daemon, and "docker happens to be
// missing (or present!) on this machine" is not a test - an explicit exit code
// is. The stand-in must carry the platform's executable suffix or LookPath on
// Windows never finds it.
func stubDockerOnPath(t *testing.T, exitCode int) string {
	t.Helper()
	dir := t.TempDir()
	record := filepath.Join(dir, "argv.txt")

	var name, body string
	if runtime.GOOS == "windows" {
		// Redirect before the value: `echo %~1>>file` breaks on arguments ending
		// in a digit, and stack paths routinely do.
		name = "docker.bat"
		body = "@echo off\r\n:loop\r\nif \"%~1\"==\"\" goto end\r\n>>\"" + record + "\" echo %~1\r\nshift\r\ngoto loop\r\n:end\r\n"
		if exitCode != 0 {
			body += "exit /b " + strconv.Itoa(exitCode) + "\r\n"
		}
	} else {
		name = "docker"
		body = "#!/bin/sh\nprintf '%s\\n' \"$@\" >> '" + record + "'\nexit " + strconv.Itoa(exitCode) + "\n"
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return record
}

// seedStack lays down a stack the way a previous successful deploy would have
// left it: engine-owned files plus the custom tree a real project carries (an
// nginx config, a certificate dir, a SQL seed dir, a stale file).
func seedStack(t *testing.T, storage *Storage, name string) string {
	t.Helper()
	if _, err := storage.WriteStackFiles(name, "services:\n  app:\n    image: alpine:1\n", "TAG=1\n", "managed"); err != nil {
		t.Fatal(err)
	}
	dir := storage.GetStackDir(name)
	files := map[string]string{
		"nginx/nginx.conf": "worker_processes 1;\n",
		"certs/ca.pem":     "OLD-CA\n",
		"seed/old.sql":     "-- old\n",
		"stale/notes.txt":  "OLD-NOTES\n",
	}
	for rel, content := range files {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// treeSnapshot records the whole stack directory so "the deploy left the
// directory exactly as it started" is a single diff rather than a wish.
//
// "*.bak" is excluded deliberately: CreateStackBackup snapshots compose/.env and
// only RemoveStackBackup on the *success* path deletes them, so a failed deploy
// legitimately leaves the backups behind. Everything else - custom files,
// directories, empty dirs, engine files - must round-trip.
func treeSnapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.Walk(dir, func(path string, fi os.FileInfo, werr error) error {
		if werr != nil {
			return werr
		}
		if path == dir {
			return nil
		}
		rel := filepath.ToSlash(strings.TrimPrefix(path, dir+string(filepath.Separator)))
		if strings.HasSuffix(rel, ".bak") {
			return nil
		}
		if fi.IsDir() {
			out[rel] = "<dir>"
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		out[rel] = string(b)
		return nil
	})
	if err != nil {
		t.Fatalf("snapshot %s: %v", dir, err)
	}
	return out
}

func diffTree(before, after map[string]string) []string {
	var diffs []string
	for rel, want := range before {
		got, ok := after[rel]
		if !ok {
			diffs = append(diffs, "missing after: "+rel)
			continue
		}
		if got != want {
			diffs = append(diffs, "changed after: "+rel)
		}
	}
	for rel := range after {
		if _, ok := before[rel]; !ok {
			diffs = append(diffs, "unexpected after: "+rel)
		}
	}
	return diffs
}

// txnLeftovers lists the transaction staging directories an aborted run failed
// to clean up. Staging sits beside the stack directory, so a leak here is a
// directory Compose and the file inventory can both see.
func txnLeftovers(t *testing.T, baseDir string) []string {
	t.Helper()
	entries, err := os.ReadDir(baseDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatalf("read %s: %v", baseDir, err)
	}
	var out []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".conman-txn-") {
			out = append(out, e.Name())
		}
	}
	return out
}

func xfExists(t *testing.T, path string) bool {
	t.Helper()
	_, err := os.Lstat(path)
	if err == nil {
		return true
	}
	if os.IsNotExist(err) {
		return false
	}
	t.Fatalf("lstat %s: %v", path, err)
	return false
}

func xfRead(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(b)
}

// A rejected request must be rejected before anything is written. Every case
// runs against a *succeeding* stand-in docker, so if the validation were skipped
// the deploy would run, commit, and the "nothing on disk" assertions below would
// fail instead of quietly passing.
func TestReconcileStackRejectsBadRequestsBeforeTouchingDisk(t *testing.T) {
	stubDockerOnPath(t, 0)
	root := t.TempDir()
	base := filepath.Join(root, "stacks")

	const validCompose = "services:\n  app:\n    image: alpine\n"

	tests := []struct {
		name string
		req  ReconcileRequest
		// absent lists absolute paths that must not exist afterwards.
		absent []string
	}{
		{
			name: "empty stack name",
			req:  ReconcileRequest{ComposeContent: validCompose},
		},
		{
			name: "unsafe target service",
			req:  ReconcileRequest{Name: "svc", ComposeContent: validCompose, TargetService: "--privileged"},
		},
		{
			name: "compose yaml without services",
			req:  ReconcileRequest{Name: "svc", ComposeContent: "version: '3'\nnetworks:\n  a:\n"},
		},
		{
			name: "malformed compose yaml",
			req:  ReconcileRequest{Name: "svc", ComposeContent: "services:\n  app:\n    image: alpine\n      broken: true\n"},
		},
		{
			name:   "extra file escapes the stack directory",
			req:    ReconcileRequest{Name: "svc", ComposeContent: validCompose, ExtraFiles: []StackFileEntry{{Path: "../outside.conf", Content: "x"}}},
			absent: []string{filepath.Join(root, "outside.conf")},
		},
		{
			name:   "extra file uses an absolute path",
			req:    ReconcileRequest{Name: "svc", ComposeContent: validCompose, ExtraFiles: []StackFileEntry{{Path: "/etc/passwd", Content: "x"}}},
			absent: []string{filepath.Join(base, "etc")},
		},
		{
			name: "extra file targets an engine-owned path",
			req:  ReconcileRequest{Name: "svc", ComposeContent: validCompose, ExtraFiles: []StackFileEntry{{Path: ".env", Content: "PWNED=1"}}},
		},
		{
			name: "extra file targets a junk path",
			req:  ReconcileRequest{Name: "svc", ComposeContent: validCompose, ExtraFiles: []StackFileEntry{{Path: ".git/config", Content: "x"}}},
		},
		{
			name: "extra file listed twice",
			req: ReconcileRequest{Name: "svc", ComposeContent: validCompose, ExtraFiles: []StackFileEntry{
				{Path: "a.conf", Content: "1"}, {Path: "a.conf", Content: "2"},
			}},
		},
		{
			name: "extra file sets content and dir",
			req:  ReconcileRequest{Name: "svc", ComposeContent: validCompose, ExtraFiles: []StackFileEntry{{Path: "a.conf", Content: "1", Dir: true}}},
		},
		{
			name: "extra file base64 is malformed",
			req:  ReconcileRequest{Name: "svc", ComposeContent: validCompose, ExtraFiles: []StackFileEntry{{Path: "a.bin", ContentB64: "!!!not base64!!!"}}},
		},
		{
			name: "extra file sets a setuid mode",
			req:  ReconcileRequest{Name: "svc", ComposeContent: validCompose, ExtraFiles: []StackFileEntry{{Path: "a.conf", Content: "x", Mode: "4755"}}},
		},
		{
			name:   "removed path escapes the stack directory",
			req:    ReconcileRequest{Name: "svc", ComposeContent: validCompose, RemoveFiles: []string{"../../etc/shadow"}},
			absent: []string{filepath.Join(root, "etc")},
		},
		{
			name: "write inside a path the same request removes",
			req: ReconcileRequest{Name: "svc", ComposeContent: validCompose,
				ExtraFiles:  []StackFileEntry{{Path: "conf/app.conf", Content: "x"}},
				RemoveFiles: []string{"conf"}},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			storage := NewStorageWithBaseDir(filepath.Join(base, strings.NewReplacer("/", "_", " ", "_").Replace(tc.name)))
			result, err := reconcileWithDocker(context.Background(), storage, tc.req)
			if err == nil {
				t.Fatalf("ReconcileStack accepted an invalid request: %#v", result)
			}
			if tc.req.Name == "" {
				return
			}
			if _, statErr := os.Stat(storage.GetStackDir(tc.req.Name)); !os.IsNotExist(statErr) {
				t.Errorf("rejected request created %s", storage.GetStackDir(tc.req.Name))
			}
			if left := txnLeftovers(t, filepath.Dir(storage.GetStackDir(tc.req.Name))); len(left) > 0 {
				t.Errorf("rejected request left transaction staging behind: %v", left)
			}
			for _, p := range tc.absent {
				if _, statErr := os.Lstat(p); statErr == nil {
					t.Errorf("rejected request wrote %s", p)
				}
			}
		})
	}
}

// The central promise of the feature: a failed deploy must leave the stack
// directory exactly as it found it, custom files and directories included.
func TestReconcileStackRollsBackExtraFilesWhenComposeFails(t *testing.T) {
	record := stubDockerOnPath(t, 1)
	base := filepath.Join(t.TempDir(), "stacks")
	storage := NewStorageWithBaseDir(base)
	const name = "rollback-stack"
	stackDir := seedStack(t, storage, name)

	before := treeSnapshot(t, stackDir)

	result, err := reconcileWithDocker(context.Background(), storage, ReconcileRequest{
		Name:           name,
		ComposeContent: "services:\n  app:\n    image: alpine:2\n",
		EnvContent:     "TAG=2\n",
		ExtraFiles: []StackFileEntry{
			// overwrite an existing file
			{Path: "nginx/nginx.conf", Content: "worker_processes 8;\n"},
			// create a file through directories that do not exist yet
			{Path: "deep/nested/seed/dump.sql", Content: "-- root\n"},
			// create an empty directory, plus a file in a brand-new tree
			{Path: "certs", Dir: true},
			{Path: "brand/new/dir/app.conf", Content: "listen 443;\n"},
		},
		RemoveFiles: []string{"stale/notes.txt", "seed/old.sql"},
	})
	if err == nil {
		t.Fatal("expected the deploy to fail with the stand-in docker exiting 1")
	}
	if result == nil || result.Success {
		t.Fatalf("result = %#v, want a non-success result", result)
	}
	if result.Status != "rollback" {
		t.Errorf("result.Status = %q, want %q", result.Status, "rollback")
	}
	if _, statErr := os.Stat(record); statErr != nil {
		t.Fatalf("the stand-in docker never ran, so this test would prove nothing: %v", statErr)
	}

	if diffs := diffTree(before, treeSnapshot(t, stackDir)); len(diffs) > 0 {
		t.Errorf("failed deploy did not leave %s as it started:\n%s", stackDir, strings.Join(diffs, "\n"))
	}

	// Named explicitly, because a whole-tree diff that silently compares nothing
	// is the failure mode worth guarding against.
	for _, rel := range []string{"nginx/nginx.conf", "certs/ca.pem", "seed/old.sql", "stale/notes.txt", "docker-compose.yml", ".env", ".conman.spec.json"} {
		if !xfExists(t, filepath.Join(stackDir, filepath.FromSlash(rel))) {
			t.Errorf("%s is gone after rollback", rel)
		}
	}
	if got := xfRead(t, filepath.Join(stackDir, "nginx", "nginx.conf")); got != "worker_processes 1;\n" {
		t.Errorf("overwritten custom file holds %q after rollback, want the original bytes", got)
	}
	for _, rel := range []string{"deep", "brand", "deep/nested/seed/dump.sql", "brand/new/dir/app.conf"} {
		if xfExists(t, filepath.Join(stackDir, filepath.FromSlash(rel))) {
			t.Errorf("%s survived the rollback", rel)
		}
	}
	if left := txnLeftovers(t, base); len(left) > 0 {
		t.Errorf("failed deploy left transaction staging behind in %s: %v", base, left)
	}
}

// Removals are the other half of the transaction: a deploy that deletes a
// certificate directory and then fails must not leave the stack without it.
func TestReconcileStackRestoresRemovedPathsWhenComposeFails(t *testing.T) {
	stubDockerOnPath(t, 1)
	base := filepath.Join(t.TempDir(), "stacks")
	storage := NewStorageWithBaseDir(base)
	const name = "remove-rollback"
	stackDir := seedStack(t, storage, name)

	before := treeSnapshot(t, stackDir)

	if _, err := reconcileWithDocker(context.Background(), storage, ReconcileRequest{
		Name:           name,
		ComposeContent: "services:\n  app:\n    image: alpine:2\n",
		RemoveFiles:    []string{"certs", "nginx/nginx.conf", "stale"},
	}); err == nil {
		t.Fatal("expected the deploy to fail")
	}

	if diffs := diffTree(before, treeSnapshot(t, stackDir)); len(diffs) > 0 {
		t.Errorf("failed deploy did not restore the removed paths:\n%s", strings.Join(diffs, "\n"))
	}
	for _, rel := range []string{"certs/ca.pem", "stale/notes.txt", "nginx/nginx.conf"} {
		if !xfExists(t, filepath.Join(stackDir, filepath.FromSlash(rel))) {
			t.Errorf("%s was not restored", rel)
		}
	}
	if left := txnLeftovers(t, base); len(left) > 0 {
		t.Errorf("failed deploy left transaction staging behind: %v", left)
	}
}

// A failure *after* the extra-file transaction has been staged - here the
// compose write itself - must undo the staged writes too. A directory named
// docker-compose.yml makes writeAtomic's rename fail on every platform, which is
// the cheapest deterministic post-staging failure available.
func TestReconcileStackRollsBackExtraFilesWhenConfigWriteFails(t *testing.T) {
	stubDockerOnPath(t, 0)
	base := filepath.Join(t.TempDir(), "stacks")
	storage := NewStorageWithBaseDir(base)
	const name = "write-fails"
	stackDir := seedStack(t, storage, name)

	composePath := filepath.Join(stackDir, "docker-compose.yml")
	if err := os.Remove(composePath); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(composePath, 0o755); err != nil {
		t.Fatal(err)
	}

	result, err := reconcileWithDocker(context.Background(), storage, ReconcileRequest{
		Name:           name,
		ComposeContent: "services:\n  app:\n    image: alpine:2\n",
		ExtraFiles: []StackFileEntry{
			{Path: "nginx/nginx.conf", Content: "worker_processes 8;\n"},
			{Path: "fresh/tree/conf/app.conf", Content: "x\n"},
		},
	})
	if err == nil {
		t.Fatalf("expected the config write to fail, got %#v", result)
	}
	if result != nil {
		t.Errorf("result = %#v, want nil for a pre-deploy failure", result)
	}

	for _, rel := range []string{"nginx/nginx.conf"} {
		full := filepath.Join(stackDir, filepath.FromSlash(rel))
		if !xfExists(t, full) {
			t.Errorf("%s is gone", rel)
			continue
		}
		if got := xfRead(t, full); got != "worker_processes 1;\n" {
			t.Errorf("%s holds %q, want the pre-deploy bytes", rel, got)
		}
	}
	for _, rel := range []string{"fresh", "fresh/tree", "fresh/tree/conf", "fresh/tree/conf/app.conf"} {
		if xfExists(t, filepath.Join(stackDir, filepath.FromSlash(rel))) {
			t.Errorf("%s survived the rollback", rel)
		}
	}
	if left := txnLeftovers(t, base); len(left) > 0 {
		t.Errorf("failed deploy left transaction staging behind: %v", left)
	}
}

// The success half: writes stick, removals stick, and nothing about the
// transaction is visible in the stack directory afterwards.
func TestReconcileStackCommitsExtraFilesWhenComposeSucceeds(t *testing.T) {
	record := stubDockerOnPath(t, 0)
	base := filepath.Join(t.TempDir(), "stacks")
	storage := NewStorageWithBaseDir(base)
	const name = "commit-stack"
	stackDir := seedStack(t, storage, name)

	result, err := reconcileWithDocker(context.Background(), storage, ReconcileRequest{
		Name:           name,
		ComposeContent: "services:\n  app:\n    image: alpine:2\n",
		EnvContent:     "TAG=2\n",
		ExtraFiles: []StackFileEntry{
			{Path: "nginx/nginx.conf", Content: "worker_processes 8;\n"},
			{Path: "certs", Dir: true},
			{Path: "deep/nested/seed/dump.sql", Content: "-- root\n"},
		},
		RemoveFiles: []string{"stale"},
	})
	if err != nil {
		t.Fatalf("ReconcileStack: %v", err)
	}
	if !result.Success || result.Status != "reconciled" {
		t.Fatalf("result = %#v, want a successful reconcile", result)
	}
	if _, statErr := os.Stat(record); statErr != nil {
		t.Fatalf("the stand-in docker never ran, so this test would prove nothing: %v", statErr)
	}

	if got := xfRead(t, filepath.Join(stackDir, "nginx", "nginx.conf")); got != "worker_processes 8;\n" {
		t.Errorf("committed file holds %q", got)
	}
	if got := xfRead(t, filepath.Join(stackDir, "deep", "nested", "seed", "dump.sql")); got != "-- root\n" {
		t.Errorf("committed nested file holds %q", got)
	}
	for _, rel := range []string{"deep", "deep/nested", "deep/nested/seed", "nginx", "certs"} {
		full := filepath.Join(stackDir, filepath.FromSlash(rel))
		fi, statErr := os.Stat(full)
		if statErr != nil || !fi.IsDir() {
			t.Errorf("%s should be a committed directory (stat: %v)", rel, statErr)
		}
	}
	if xfExists(t, filepath.Join(stackDir, "stale")) {
		t.Error("committed removal is still on disk")
	}
	if !xfExists(t, filepath.Join(stackDir, "certs", "ca.pem")) {
		t.Error("a `dir: true` entry for an existing directory must not delete its contents")
	}
	if got := xfRead(t, composePathIn(stackDir)); !strings.Contains(got, "alpine:2") {
		t.Errorf("compose file holds %q after a successful deploy", got)
	}

	// Nothing about the transaction may outlive it: no journal, no backups, and
	// no staging directory beside the stack.
	if left := txnLeftovers(t, base); len(left) > 0 {
		t.Errorf("successful deploy left transaction staging behind: %v", left)
	}
	entries, err := os.ReadDir(base)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if len(names) != 1 || names[0] != name {
		t.Errorf("%s holds %v, want only the stack directory", base, names)
	}
	for _, rel := range []string{"docker-compose.yml.bak", ".env.bak", ".conman.spec.json.bak"} {
		if xfExists(t, filepath.Join(stackDir, filepath.FromSlash(rel))) {
			t.Errorf("%s survived a successful deploy", rel)
		}
	}
}

func composePathIn(stackDir string) string {
	return filepath.Join(stackDir, "docker-compose.yml")
}
