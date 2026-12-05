package agent

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"conman-agent/internal/stack"
)

// newExportTestAgent returns an agent whose managed storage contains a stack
// called "demo" with a compose file and an environment file. CONMAN_IMPORT_ROOTS
// points at roots so file:// push targets can be allowed or denied on purpose.
func newExportTestAgent(t *testing.T) (*Agent, string, string) {
	t.Helper()

	storageDir := t.TempDir()
	stackDir := filepath.Join(storageDir, "demo")
	if err := os.MkdirAll(filepath.Join(stackDir, "certs"), 0755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"docker-compose.yml": "services:\n  web:\n    image: nginx:alpine\n",
		".env":               "SUPER_SECRET=1\n",
		// The reconciler snapshots .env as .env.bak before each deploy, so this is
		// the secret an export that only filters ".env" would still publish.
		".env.bak":             "SUPER_SECRET=old\n",
		".env.example":         "SUPER_SECRET=\n",
		".conman.spec.json":    "{}",
		"certs/server.crt":     "cert\n",
		"scratch.tmp":          "temp\n",
		"node_modules/x/index": "junk\n",
	}
	for name, content := range files {
		full := filepath.Join(stackDir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}

	roots := t.TempDir()
	t.Setenv("CONMAN_IMPORT_ROOTS", roots)

	return &Agent{stackStore: stack.NewStorage(storageDir)}, stackDir, roots
}

func postExportGit(t *testing.T, a *Agent, body map[string]interface{}) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/stacks/demo/export/git", strings.NewReader(string(raw)))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	a.handleExportGit(rec, req)
	return rec
}

// The push handler used to unpack stackDirForName as (dir, _, ok) when it returns
// (name, dir, ok), so every push failed with "stack directory not found" no matter
// how valid the stack was. A git failure is fine here - what must never come back
// is the 404 that says we could not find the stack we were asked to export.
func TestExportGitFindsTheRequestedStack(t *testing.T) {
	a, _, roots := newExportTestAgent(t)

	rec := postExportGit(t, a, map[string]interface{}{
		"name": "demo",
		"url":  "file://" + filepath.ToSlash(filepath.Join(roots, "out.git")),
		"ref":  "main",
	})

	if body := rec.Body.String(); strings.Contains(body, "directory not found") {
		t.Fatalf("push could not resolve the stack directory: %d %s", rec.Code, body)
	}
	if rec.Code == http.StatusBadRequest && strings.Contains(rec.Body.String(), "import roots") {
		t.Fatalf("a target inside CONMAN_IMPORT_ROOTS was refused: %s", rec.Body.String())
	}
}

func TestExportGitRejectsUnknownStack(t *testing.T) {
	a, _, roots := newExportTestAgent(t)

	rec := postExportGit(t, a, map[string]interface{}{
		"name": "does-not-exist",
		"url":  "file://" + filepath.ToSlash(filepath.Join(roots, "out.git")),
	})
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404; body %s", rec.Code, rec.Body.String())
	}
}

// A file:// remote is a path on this host, so it is gated by the allow-list just
// like a directory import. Without this, "export to git" writes into any
// repository the agent's user can reach.
func TestExportGitRefusesFileURLOutsideRoots(t *testing.T) {
	a, _, _ := newExportTestAgent(t)

	outside := t.TempDir()
	rec := postExportGit(t, a, map[string]interface{}{
		"name": "demo",
		"url":  "file://" + filepath.ToSlash(filepath.Join(outside, "victim.git")),
		"ref":  "main",
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "import roots") {
		t.Fatalf("want an allow-list refusal, got %s", rec.Body.String())
	}
}

func TestExportGitValidatesRefBeforeTouchingDisk(t *testing.T) {
	a, _, roots := newExportTestAgent(t)

	rec := postExportGit(t, a, map[string]interface{}{
		"name": "demo",
		"url":  "file://" + filepath.ToSlash(filepath.Join(roots, "out.git")),
		"ref":  "-pushit",
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body %s", rec.Code, rec.Body.String())
	}
}

// writeStackError must treat a ref the repository does not have as the caller's
// mistake. It used to fall through to 500, which told the UI to retry a request
// that can never succeed.
func TestWriteStackErrorClassifiesGitErrors(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want int
	}{
		{"unknown ref", fmt.Errorf("branch or tag %q does not exist in the repository: %w", "nope", stack.ErrRefNotFound), http.StatusBadRequest},
		{"unsupported url scheme", fmt.Errorf("unsupported repository URL: %w", stack.ErrInvalidGitURL), http.StatusBadRequest},
		{"non-fast-forward", stack.ErrNonFastForward, http.StatusConflict},
		{"missing dir", errors.New("stack directory not found: open /nope: no such file or directory"), http.StatusNotFound},
		{"expired", errors.New("this import has expired"), http.StatusGone},
		{"already exists", errors.New(`stack "x" already exists at /tmp/x`), http.StatusConflict},
		{"bad url", errors.New("invalid git url: unsupported scheme ftp://x/y"), http.StatusBadRequest},
		{"real failure", errors.New("git operation failed: exit status 128"), http.StatusInternalServerError},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			writeStackError(rec, tc.err)
			if rec.Code != tc.want {
				t.Errorf("writeStackError(%v) = %d, want %d", tc.err, rec.Code, tc.want)
			}
		})
	}
}

// A second push of an unchanged stack must read as success: the remote does hold
// exactly this tree. It used to come back as 500 "repository is already up to
// date", which the UI showed as a failed export.
func TestExportGitUnchangedPushIsSuccess(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not available")
	}
	a, _, roots := newExportTestAgent(t)

	remote := filepath.Join(roots, "out.git")
	if out, err := runGit(t, "", "init", "--bare", "-b", "main", remote); err != nil {
		t.Fatalf("git init --bare: %v %s", err, out)
	}
	url := "file:///" + filepath.ToSlash(remote)
	body := map[string]interface{}{"name": "demo", "url": url, "ref": "main", "message": "first"}

	first := postExportGit(t, a, body)
	if first.Code != http.StatusOK {
		t.Fatalf("first push = %d %s", first.Code, first.Body.String())
	}
	var got map[string]string
	if err := json.Unmarshal(first.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got["status"] != "pushed" || got["commit"] == "" {
		t.Fatalf("first push = %v, want status pushed with a commit", got)
	}

	second := postExportGit(t, a, body)
	if second.Code != http.StatusOK {
		t.Fatalf("second push = %d %s, want 200", second.Code, second.Body.String())
	}
	got = nil
	if err := json.Unmarshal(second.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got["status"] != "unchanged" {
		t.Fatalf("second push = %v, want status unchanged", got)
	}
}

// The whole point of excluding the environment is that it never reaches the
// remote, so check the published tree rather than only the local copy.
func TestExportGitDoesNotPublishEnv(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not available")
	}
	a, _, roots := newExportTestAgent(t)

	remote := filepath.Join(roots, "out.git")
	if out, err := runGit(t, "", "init", "--bare", "-b", "main", remote); err != nil {
		t.Fatalf("git init --bare: %v %s", err, out)
	}
	rec := postExportGit(t, a, map[string]interface{}{
		"name": "demo",
		"url":  "file:///" + filepath.ToSlash(remote),
		"ref":  "main",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("push = %d %s", rec.Code, rec.Body.String())
	}

	// --git-dir rather than cwd, so git never has to decide whether the directory
	// it was started in is a bare repository.
	out, err := runGit(t, "", "--git-dir", remote, "ls-tree", "-r", "--name-only", "HEAD")
	if err != nil {
		t.Fatalf("git ls-tree: %v %s", err, out)
	}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if filepath.Base(line) == ".env" {
			t.Errorf("pushed the environment to the remote: %s", out)
		}
	}
	if !strings.Contains(out, "docker-compose.yml") {
		t.Errorf("pushed tree is missing the compose file: %s", out)
	}
}

// Every other import/export handler answers only the verb it implements; the two
// export getters answered everything, so a DELETE or POST bought a full directory
// listing (and, on the archive route, a zip download) from a request whose verb
// said it wanted something else entirely. The refusal has to be the same refusal
// the import routes make, not a second wording.
func TestExportRoutesGuardTheirMethod(t *testing.T) {
	a, _, _ := newExportTestAgent(t)

	// What the import routes answer when handed the wrong verb.
	allowed := httptest.NewRequest(http.MethodGet, "/stacks/import/commit", nil)
	allowedRec := httptest.NewRecorder()
	a.handleImportCommit(allowedRec, allowed)
	if allowedRec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("import route with the wrong verb = %d %q, want 405", allowedRec.Code, allowedRec.Body.String())
	}
	wantBody := allowedRec.Body.String()

	handlers := map[string]func(http.ResponseWriter, *http.Request){
		"summary": a.handleExportArchiveSummary,
		"archive": a.handleExportArchive,
	}
	for route, handler := range handlers {
		for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch} {
			req := httptest.NewRequest(method, "/stacks/export/"+route+"?name=demo", nil)
			rec := httptest.NewRecorder()
			handler(rec, req)
			if rec.Code != http.StatusMethodNotAllowed {
				t.Errorf("%s %s = %d, want 405; body %q", method, route, rec.Code, rec.Body.String())
				continue
			}
			if rec.Body.String() != wantBody {
				t.Errorf("%s %s body = %q, want the import routes' %q", method, route, rec.Body.String(), wantBody)
			}
		}

		// The verb these routes do implement still works, so the guard did not
		// just replace the handler with a refusal.
		get := httptest.NewRequest(http.MethodGet, "/stacks/export/"+route+"?name=demo", nil)
		getRec := httptest.NewRecorder()
		handler(getRec, get)
		if getRec.Code != http.StatusOK {
			t.Errorf("GET %s = %d, want 200; body %q", route, getRec.Code, getRec.Body.String())
		}
	}
}

// The summary and the archive are the two faces of one export, so the numbers the
// UI shows before the download have to be the numbers the download delivers.
func TestExportSummaryMatchesArchiveOverHTTP(t *testing.T) {
	a, _, _ := newExportTestAgent(t)

	summaryRec := httptest.NewRecorder()
	a.handleExportArchiveSummary(summaryRec, httptest.NewRequest(http.MethodGet, "/stacks/export/summary?name=demo", nil))
	if summaryRec.Code != http.StatusOK {
		t.Fatalf("summary = %d %s", summaryRec.Code, summaryRec.Body.String())
	}
	var sum struct {
		Files      []string `json:"files"`
		TotalBytes int64    `json:"total_bytes"`
	}
	if err := json.Unmarshal(summaryRec.Body.Bytes(), &sum); err != nil {
		t.Fatal(err)
	}

	archiveRec := httptest.NewRecorder()
	a.handleExportArchive(archiveRec, httptest.NewRequest(http.MethodGet, "/stacks/export/archive?name=demo", nil))
	if archiveRec.Code != http.StatusOK {
		t.Fatalf("archive = %d %s", archiveRec.Code, archiveRec.Body.String())
	}
	body := archiveRec.Body.Bytes()
	zr, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil {
		t.Fatal(err)
	}
	var total int64
	names := map[string]bool{}
	for _, f := range zr.File {
		names[f.Name] = true
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		content, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		total += int64(len(content))
	}
	for _, n := range sum.Files {
		if !names[n] {
			t.Errorf("summary promises %s which the served archive does not contain", n)
		}
	}
	if len(sum.Files) != len(zr.File) {
		t.Errorf("summary reports %d files, served archive has %d", len(sum.Files), len(zr.File))
	}
	if sum.TotalBytes != total {
		t.Errorf("summary total_bytes = %d, served archive holds %d", sum.TotalBytes, total)
	}
}

func runGit(t *testing.T, dir string, args ...string) (string, error) {
	t.Helper()
	cmd := exec.Command("git", args...)
	if dir != "" {
		cmd.Dir = dir
	}
	// Inspecting a bare repository needs safe.bareRepository=open, and the
	// developer's environment may already define GIT_CONFIG_COUNT with other keys.
	// Replacing the count keeps git from reading stale GIT_CONFIG_KEY_n entries.
	cmd.Env = append(
		os.Environ(),
		"GIT_CONFIG_COUNT=1",
		"GIT_CONFIG_KEY_0=safe.bareRepository",
		"GIT_CONFIG_VALUE_0=open",
		"GIT_CONFIG_NOSYSTEM=1",
	)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// A push publishes the tree to a repository that outlives the stack, so the
// environment has to be dropped unless it was explicitly requested. The copy also
// has to keep the compose file, otherwise the push silently publishes nothing.
func TestCopyStackTreeDropsEnvAndJunk(t *testing.T) {
	_, src, _ := newExportTestAgent(t)
	dst := filepath.Join(t.TempDir(), "tree")

	if err := copyStackTree(src, dst, false); err != nil {
		t.Fatalf("copyStackTree: %v", err)
	}

	got := map[string]bool{}
	err := filepath.Walk(dst, func(path string, fi os.FileInfo, err error) error {
		if err != nil || fi.IsDir() {
			return err
		}
		rel, rerr := filepath.Rel(dst, path)
		if rerr != nil {
			return rerr
		}
		got[filepath.ToSlash(rel)] = true
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{"docker-compose.yml", ".env.example", "certs/server.crt"} {
		if !got[want] {
			t.Errorf("copied tree is missing %s (got %v)", want, keys(got))
		}
	}
	for _, unwanted := range []string{".env", ".env.bak", "scratch.tmp", ".conman.spec.json", "node_modules/x/index"} {
		if got[unwanted] {
			t.Errorf("copied tree should not contain %s", unwanted)
		}
	}
}

// include_env means the live .env; it is not consent to publish every stale copy
// of it, so the reconciler's .env.bak snapshot stays behind either way.
func TestCopyStackTreeKeepsEnvWhenAsked(t *testing.T) {
	_, src, _ := newExportTestAgent(t)
	dst := filepath.Join(t.TempDir(), "tree")

	if err := copyStackTree(src, dst, true); err != nil {
		t.Fatalf("copyStackTree: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dst, ".env")); err != nil {
		t.Errorf("include_env was requested but .env is missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dst, ".env.bak")); !os.IsNotExist(err) {
		t.Errorf(".env.bak must never be copied, stat err = %v", err)
	}
}

func keys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
