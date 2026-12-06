package agent

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"conman-agent/internal/stack"
	"conman-agent/pkg/protocol"
)

// extraFilesAgent returns an agent whose managed storage holds a stack called
// "demo" with the engine-owned files plus the custom tree the feature is for: a
// nested text config, an empty directory, a certificate dir with contents, and a
// binary asset. The returned directory is the stack directory.
func extraFilesAgent(t *testing.T) (*Agent, string) {
	t.Helper()
	store := stack.NewStorage(t.TempDir())
	const name = "demo"
	if _, err := store.WriteStackFiles(name, "services:\n  web:\n    image: nginx\n", "WEB_PORT=8080\n", "managed"); err != nil {
		t.Fatal(err)
	}
	dir := store.GetStackDir(name)

	files := map[string]string{
		"nginx/nginx.conf": "worker_processes 1;\n",
		"certs/ca.pem":     "CA-BYTES\n",
		"seed/dump.sql":    "-- root\n",
		// A NUL byte in the first KiB is what makes the reader call a file binary.
		"assets/blob.bin": "\x00\x01\x02binary\x00",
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
	// An empty directory is a first-class entry: Compose bind-mounts it over
	// whatever the image provided, so the UI has to be able to show one.
	if err := os.MkdirAll(filepath.Join(dir, "empty-dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	return &Agent{stackStore: store}, dir
}

func getFileURL(stack, path string) string {
	if path == "" {
		return "/api/stacks/config/file?name=" + stack
	}
	return "/api/stacks/config/file?name=" + stack + "&path=" + path
}

func getConfigFile(t *testing.T, a *Agent, url string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	a.handleStackConfigFile(rec, httptest.NewRequest(http.MethodGet, url, nil))
	return rec
}

func TestHandleStackConfigFileServesFile(t *testing.T) {
	a, dir := extraFilesAgent(t)

	rec := getConfigFile(t, a, getFileURL("demo", "nginx/nginx.conf"))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", ct)
	}

	var body struct {
		Path    string `json:"path"`
		Content string `json:"content"`
		Binary  bool   `json:"binary"`
		Size    int64  `json:"size"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	const want = "worker_processes 1;\n"
	if body.Content != want {
		t.Errorf("content = %q, want %q", body.Content, want)
	}
	if body.Binary {
		t.Errorf("binary = true for a plain text file")
	}
	// size is the on-disk size the editor uses for limits, not the byte count of
	// whatever it happened to return.
	if fi, err := os.Stat(filepath.Join(dir, "nginx", "nginx.conf")); err != nil {
		t.Fatal(err)
	} else if body.Size != fi.Size() {
		t.Errorf("size = %d, want %d", body.Size, fi.Size())
	}
	// The path is echoed back as the client spelled it, so the editor can match
	// the response to the row it clicked.
	if body.Path != "nginx/nginx.conf" {
		t.Errorf("path = %q, want the requested path", body.Path)
	}
}

func TestHandleStackConfigFileReportsBinary(t *testing.T) {
	// ReadStackFile's contract: a binary file yields binary=true, no error, and
	// an empty content string - never a mangled copy of the bytes.
	a, dir := extraFilesAgent(t)

	rec := getConfigFile(t, a, getFileURL("demo", "assets/blob.bin"))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Content string `json:"content"`
		Binary  bool   `json:"binary"`
		Size    int64  `json:"size"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if !body.Binary {
		t.Errorf("binary = false for a file containing NUL bytes")
	}
	if body.Content != "" {
		t.Errorf("content = %q for a binary file, want it withheld", body.Content)
	}
	if fi, err := os.Stat(filepath.Join(dir, "assets", "blob.bin")); err != nil {
		t.Fatal(err)
	} else if body.Size != fi.Size() {
		t.Errorf("size = %d, want the real on-disk size %d", body.Size, fi.Size())
	}
}

func TestHandleStackConfigFileRejects(t *testing.T) {
	a, dir := extraFilesAgent(t)

	// Lays down a path that *would* be readable if the request reached the disk:
	// an escape target outside the stack, and the engine-owned files that have
	// their own API fields.
	if err := os.WriteFile(filepath.Join(filepath.Dir(dir), "outside.txt"), []byte("SECRET"), 0o644); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name string
		url  string
	}{
		{"parent traversal", getFileURL("demo", "..%2Foutside.txt")},
		{"parent traversal nested", getFileURL("demo", "nginx%2F..%2F..%2Foutside.txt")},
		{"bare parent", getFileURL("demo", "..")},
		{"absolute posix", getFileURL("demo", "%2Fetc%2Fpasswd")},
		{"absolute windows", getFileURL("demo", "C%3A%5CWindows%5Cwin.ini")},
		{"drive relative", getFileURL("demo", "C%3Awindows%5Cwin.ini")},
		{"backslash smuggling", getFileURL("demo", "..%5Coutside.txt")},
		{"nul byte", getFileURL("demo", "nginx%2Fnginx.conf%00.txt")},
		{"engine env", getFileURL("demo", ".env")},
		{"engine compose", getFileURL("demo", "docker-compose.yml")},
		{"engine compose yaml", getFileURL("demo", "docker-compose.yaml")},
		{"engine spec", getFileURL("demo", ".conman.spec.json")},
		{"engine import sidecar", getFileURL("demo", ".conman.import.json")},
		{"engine backup", getFileURL("demo", ".env.bak")},
		{"junk dir", getFileURL("demo", ".git%2Fconfig")},
		{"junk dir nested", getFileURL("demo", "node_modules%2Fpkg%2Findex.js")},
		{"junk file", getFileURL("demo", ".DS_Store")},
		{"tmp file", getFileURL("demo", "scratch.tmp")},
		{"missing file", getFileURL("demo", "nope%2Fmissing.conf")},
		{"directory instead of file", getFileURL("demo", "nginx")},
		{"empty path", getFileURL("demo", "")},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := getConfigFile(t, a, tc.url)
			if rec.Code != http.StatusBadRequest {
				t.Errorf("status = %d, want 400; body = %s", rec.Code, rec.Body.String())
			}
			if strings.Contains(rec.Body.String(), "SECRET") {
				t.Errorf("response leaked file contents: %s", rec.Body.String())
			}
		})
	}

	// The missing-name cases are the handler's own guard, not the path checker's.
	t.Run("missing name", func(t *testing.T) {
		rec := getConfigFile(t, a, "/api/stacks/config/file?path=nginx%2Fnginx.conf")
		if rec.Code != http.StatusBadRequest {
			t.Errorf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("invalid name", func(t *testing.T) {
		rec := getConfigFile(t, a, getFileURL("bad%21name", "nginx%2Fnginx.conf"))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("status = %d, want 400", rec.Code)
		}
	})
}

func TestHandleStackConfigFileAcceptsStackParamAlias(t *testing.T) {
	a, _ := extraFilesAgent(t)
	rec := getConfigFile(t, a, "/api/stacks/config/file?stack=demo&path=certs%2Fca.pem")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "CA-BYTES") {
		t.Errorf("body = %s, want the certificate contents", rec.Body.String())
	}
}

func TestHandleStackConfigFileUnknownStackIs404(t *testing.T) {
	// A distinctive name so the legacy /tmp/conman-stacks fallback cannot match.
	a, _ := extraFilesAgent(t)
	rec := getConfigFile(t, a, getFileURL("absent-stack-9e1c", "nginx%2Fnginx.conf"))
	if rec.Code != http.StatusNotFound {
		t.Errorf("status = %d, want 404; body = %s", rec.Code, rec.Body.String())
	}
}

func TestHandleStackConfigFileRejectsNonGet(t *testing.T) {
	a, _ := extraFilesAgent(t)
	rec := httptest.NewRecorder()
	a.handleStackConfigFile(rec, httptest.NewRequest(http.MethodPost, getFileURL("demo", "nginx%2Fnginx.conf"), nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("status = %d, want 405", rec.Code)
	}
}

// Symlinks are the classic way out of a directory the caller does not own. An
// unprivileged Windows process cannot make one, so the case skips there rather
// than passing vacuously.
func TestHandleStackConfigFileRefusesSymlink(t *testing.T) {
	if _, err := os.Lstat("C:"); err != nil && os.PathSeparator != '/' {
		t.Skip("symlinks need privileges on this host")
	}
	a, dir := extraFilesAgent(t)
	outside := t.TempDir()
	victim := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(victim, []byte("SECRET"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.conf")
	if err := os.Symlink(victim, link); err != nil {
		t.Skipf("cannot create symlink here: %v", err)
	}

	rec := getConfigFile(t, a, getFileURL("demo", "link.conf"))
	if rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400; body = %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "SECRET") {
		t.Errorf("serving a symlink leaked %s into the response", victim)
	}
}

// The inventory is what tells the UI which files exist; if it listed the
// engine-owned files the editor would offer to rewrite compose and .env through
// the wrong door, and if it missed a real file the operator would "add" a
// duplicate. So the list must agree with the disk.
func TestHandleStackConfigGetIncludesInventoryAndCapabilities(t *testing.T) {
	a, dir := extraFilesAgent(t)

	rec := httptest.NewRecorder()
	a.handleStackConfig(rec, httptest.NewRequest(http.MethodGet, "/api/stacks/config?name=demo", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}

	var body struct {
		Name         string `json:"name"`
		Directory    string `json:"directory"`
		Capabilities struct {
			ExtraFiles bool `json:"extra_files"`
		} `json:"capabilities"`
		Files []struct {
			Path       string `json:"path"`
			Dir        bool   `json:"dir"`
			Size       int64  `json:"size"`
			Mode       string `json:"mode"`
			ModifiedAt string `json:"modified_at"`
		} `json:"files"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if !body.Capabilities.ExtraFiles {
		t.Errorf("capabilities.extra_files = false, want true so an old agent is detectable")
	}
	if body.Directory != dir {
		t.Errorf("directory = %q, want %q", body.Directory, dir)
	}

	got := map[string]struct {
		Dir        bool
		Size       int64
		Mode       string
		ModifiedAt string
	}{}
	var order []string
	for _, f := range body.Files {
		got[f.Path] = struct {
			Dir        bool
			Size       int64
			Mode       string
			ModifiedAt string
		}{f.Dir, f.Size, f.Mode, f.ModifiedAt}
		order = append(order, f.Path)
	}

	wantFiles := []string{
		"assets", "assets/blob.bin", "certs", "certs/ca.pem", "empty-dir",
		"nginx", "nginx/nginx.conf", "seed", "seed/dump.sql",
	}
	for _, rel := range wantFiles {
		entry, ok := got[rel]
		if !ok {
			t.Errorf("inventory is missing %s (got %v)", rel, order)
			continue
		}
		fi, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatal(err)
		}
		if entry.Dir != fi.IsDir() {
			t.Errorf("%s dir = %v, want %v", rel, entry.Dir, fi.IsDir())
		}
		if fi.IsDir() {
			if entry.Size != 0 {
				t.Errorf("%s size = %d for a directory, want it omitted", rel, entry.Size)
			}
		} else if entry.Size != fi.Size() {
			t.Errorf("%s size = %d, want %d", rel, entry.Size, fi.Size())
		}
		// Mode is the string form of the on-disk permission bits; compared against
		// the disk rather than a literal because Windows cannot represent them.
		if want := fi.Mode().Perm().String(); entry.Mode != want {
			t.Errorf("%s mode = %q, want %q", rel, entry.Mode, want)
		}
		if entry.ModifiedAt == "" {
			t.Errorf("%s has no modified_at", rel)
		}
	}

	// Engine-owned, bookkeeping and junk paths belong to other fields or must not
	// be edited as generic files, so they must never appear here.
	for _, rel := range []string{"docker-compose.yml", ".env", ".conman.spec.json", ".conman.import.json", ".env.bak", "scratch.tmp", "node_modules/pkg/index.js"} {
		if _, ok := got[rel]; ok {
			t.Errorf("inventory lists %s, which the stack engine owns", rel)
		}
	}
	if len(body.Files) != len(wantFiles) {
		t.Errorf("inventory has %d entries %v, want %d", len(body.Files), order, len(wantFiles))
	}

	// Directories sort first so the list has structure.
	sawFile := false
	for _, rel := range order {
		if got[rel].Dir {
			if sawFile {
				t.Errorf("directory %s listed after files: %v", rel, order)
			}
		} else {
			sawFile = true
		}
	}
}

// handleStackConfigFile has to resolve the same directory the inventory came
// from, including for a stack the agent never created (a native compose
// project). A missing `files` or `capabilities` key would silently hide the
// whole feature in the UI.
func TestHandleStackConfigGetNativeStackHasInventory(t *testing.T) {
	proj := t.TempDir()
	if err := os.WriteFile(filepath.Join(proj, "compose.yaml"), []byte("services:\n  web:\n    image: nginx\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(proj, "nginx"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(proj, "nginx", "nginx.conf"), []byte("worker_processes 2;\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	a := &Agent{
		stackStore: stack.NewStorage(t.TempDir()),
		runtime: &labelRuntime{containers: []protocol.Container{
			{Labels: composeLabels("native", proj, filepath.Join(proj, "compose.yaml"))},
		}},
	}

	rec := httptest.NewRecorder()
	a.handleStackConfig(rec, httptest.NewRequest(http.MethodGet, "/api/stacks/config?name=native", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Directory    string `json:"directory"`
		Capabilities struct {
			ExtraFiles bool `json:"extra_files"`
		} `json:"capabilities"`
		Files []struct {
			Path string `json:"path"`
		} `json:"files"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if !body.Capabilities.ExtraFiles {
		t.Errorf("capabilities.extra_files missing for a native stack")
	}
	if len(body.Files) != 2 {
		t.Fatalf("files = %+v, want the nginx dir and its config", body.Files)
	}
	if body.Files[0].Path != "nginx" || body.Files[1].Path != "nginx/nginx.conf" {
		t.Errorf("files = %+v, want nginx and nginx/nginx.conf", body.Files)
	}

	// And the per-file endpoint must resolve that same unmanaged directory.
	rec = getConfigFile(t, a, getFileURL("native", "nginx%2Fnginx.conf"))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "worker_processes 2;") {
		t.Errorf("body = %s, want the file contents", rec.Body.String())
	}
}

// The whole point of validating before deploying: a create request carrying a
// traversal path must be refused without running compose and without writing
// anything. The stand-in docker in this package *succeeds*, so if validation were
// skipped the files would land and the assertions below would fail.
func TestHandleCreateStackValidatesExtraFilesBeforeDeploying(t *testing.T) {
	tests := []struct {
		name       string
		extraFiles interface{}
		remove     interface{}
		absent     []string
	}{
		{
			name:       "parent traversal",
			extraFiles: []map[string]interface{}{{"path": "../escaped.conf", "content": "x"}},
			absent:     []string{"escaped.conf"},
		},
		{
			name:       "nested parent traversal",
			extraFiles: []map[string]interface{}{{"path": "nginx/../../escaped2.conf", "content": "x"}},
			absent:     []string{"escaped2.conf"},
		},
		{
			name:       "absolute path",
			extraFiles: []map[string]interface{}{{"path": "/etc/escaped3.conf", "content": "x"}},
			absent:     []string{"etc/escaped3.conf"},
		},
		{
			name:       "engine owned path",
			extraFiles: []map[string]interface{}{{"path": ".env", "content": "PWNED=1"}},
		},
		{
			name:       "junk path",
			extraFiles: []map[string]interface{}{{"path": "node_modules/x/index.js", "content": "x"}},
			absent:     []string{"node_modules/x/index.js"},
		},
		{
			name:       "invalid mode",
			extraFiles: []map[string]interface{}{{"path": "a.conf", "content": "x", "mode": "9999"}},
			absent:     []string{"a.conf"},
		},
		{
			name:   "remove escapes the stack",
			remove: []string{"../outside"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			record := fakeDockerOnPath(t)
			store := stack.NewStorage(t.TempDir())
			a := &Agent{stackStore: store}

			body := map[string]interface{}{
				"name":            "valid-create",
				"compose_content": "services:\n  app:\n    image: alpine\n",
			}
			if tc.extraFiles != nil {
				body["extra_files"] = tc.extraFiles
			}
			if tc.remove != nil {
				body["remove_files"] = tc.remove
			}
			raw, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}

			rec := httptest.NewRecorder()
			a.handleCreateStack(rec, httptest.NewRequest(http.MethodPost, "/api/stacks", strings.NewReader(string(raw))))
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400; body = %s", rec.Code, rec.Body.String())
			}
			if _, statErr := os.Stat(record); statErr == nil {
				t.Errorf("compose ran despite an invalid request: %v", recordedDockerArgs(t, record))
			}

			stackDir := store.GetStackDir("valid-create")
			for _, rel := range tc.absent {
				if _, statErr := os.Lstat(filepath.Join(filepath.Dir(stackDir), filepath.FromSlash(rel))); statErr == nil {
					t.Errorf("%s was written outside the intended place", rel)
				}
			}
			// handleCreateStack writes compose/.env before staging the extras, so
			// the only thing that must be absent is the custom tree and the
			// transaction journal.
			if _, statErr := os.Lstat(filepath.Join(stackDir, "nginx")); statErr == nil {
				t.Error("rejected extra files were written into the stack directory")
			}
			if left := txnDirs(t, store.BaseDir); len(left) > 0 {
				t.Errorf("rejected create left transaction staging behind: %v", left)
			}
		})
	}
}

// TestHandleCreateStackWritesExtraFilesOnSuccess is the counterweight to the
// validation table: with a real (successful) deploy the custom tree must
// actually land, or the validation tests above would pass on a handler that
// ignored extra_files entirely.
func TestHandleCreateStackWritesExtraFilesOnSuccess(t *testing.T) {
	record := fakeDockerOnPath(t)
	store := stack.NewStorage(t.TempDir())
	a := &Agent{stackStore: store}

	body := map[string]interface{}{
		"name":            "good-create",
		"compose_content": "services:\n  app:\n    image: alpine\n",
		"env_content":     "FOO=bar\n",
		"extra_files": []map[string]interface{}{
			{"path": "nginx/nginx.conf", "content": "worker_processes 1;"},
			{"path": "certs", "dir": true},
			{"path": "seed/dump.sql", "content_b64": "LS0gcm9vdA=="},
		},
	}
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	a.handleCreateStack(rec, httptest.NewRequest(http.MethodPost, "/api/stacks", strings.NewReader(string(raw))))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	if _, statErr := os.Stat(record); statErr != nil {
		t.Fatalf("the stand-in docker never ran, so this test would prove nothing: %v", statErr)
	}

	stackDir := store.GetStackDir("good-create")
	for rel, want := range map[string]string{
		"nginx/nginx.conf": "worker_processes 1;",
		"seed/dump.sql":    "-- root",
	} {
		b, readErr := os.ReadFile(filepath.Join(stackDir, filepath.FromSlash(rel)))
		if readErr != nil {
			t.Errorf("read %s: %v", rel, readErr)
			continue
		}
		if string(b) != want {
			t.Errorf("%s = %q, want %q", rel, b, want)
		}
	}
	fi, statErr := os.Stat(filepath.Join(stackDir, "certs"))
	if statErr != nil || !fi.IsDir() {
		t.Errorf("certs directory not created (stat: %v)", statErr)
	}
	if left := txnDirs(t, store.BaseDir); len(left) > 0 {
		t.Errorf("successful create left transaction staging behind: %v", left)
	}
}

func txnDirs(t *testing.T, baseDir string) []string {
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
