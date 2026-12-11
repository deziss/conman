package stack

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeStackTestFile(t *testing.T, dir, rel, content string) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

const demoCompose = `name: demo
services:
  web:
    image: nginx:alpine
    ports:
      - "8080:80"
  db:
    image: postgres:16
    environment:
      POSTGRES_PASSWORD: ${POSTGRES_PASSWORD}
`

func TestSafeRelativePathRejectsTraversal(t *testing.T) {
	cases := []string{
		"../evil",
		"a/../../evil",
		"/etc/passwd",
		`C:\Windows\win.ini`,
		"..",
		"a/..",
		"",
		"./../x",
		"a//../../x",
		"..\\evil",
	}
	for _, c := range cases {
		if _, err := SafeRelativePath(c); err == nil {
			t.Errorf("SafeRelativePath(%q) accepted a traversal path", c)
		}
	}

	ok := []struct{ in, want string }{
		{"docker-compose.yml", "docker-compose.yml"},
		{"./a/b.txt", "a/b.txt"},
		{"a\\b\\c.txt", "a/b/c.txt"},
		{"a//b/./c.txt", "a/b/c.txt"},
	}
	for _, c := range ok {
		got, err := SafeRelativePath(c.in)
		if err != nil {
			t.Errorf("SafeRelativePath(%q) = error %v", c.in, err)
			continue
		}
		if got != c.want {
			t.Errorf("SafeRelativePath(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestResolveContainedBlocksEscape(t *testing.T) {
	root := t.TempDir()
	if _, err := ResolveContained(root, "../outside"); err == nil {
		t.Error("ResolveContained allowed escaping the root")
	}
	p, err := ResolveContained(root, "a/b.txt")
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(p) != filepath.Join(root, "a") {
		t.Errorf("unexpected path %s", p)
	}
}

func TestNormalizeProjectName(t *testing.T) {
	cases := map[string]string{
		"My Stack":               "my-stack",
		"my_stack":               "my_stack",
		"  Foo.Bar  ":            "foo-bar",
		"1abc":                   "1abc",
		"___":                    "",
		"-lead":                  "lead",
		strings.Repeat("a", 100): strings.Repeat("a", MaxProjectNameLength),
	}
	for in, want := range cases {
		if got := NormalizeProjectName(in); got != want {
			t.Errorf("NormalizeProjectName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestIsJunkPath(t *testing.T) {
	junk := []string{".git/config", "node_modules/pkg/index.js", "app/__pycache__/x.pyc", ".DS_Store", "a/.vscode/settings.json"}
	for _, p := range junk {
		if !IsJunkPath(p) {
			t.Errorf("IsJunkPath(%q) = false, want true", p)
		}
	}
	// dist/ and vendor/ are deliberately kept: they are build inputs for some
	// stacks and silently dropping them breaks a deploy.
	for _, p := range []string{"dist/app.js", "vendor/github.com/x/y.go", "docker-compose.yml"} {
		if IsJunkPath(p) {
			t.Errorf("IsJunkPath(%q) = true, want false", p)
		}
	}
}

func TestValidateGitURL(t *testing.T) {
	ok := []string{
		"https://github.com/owner/repo.git",
		"http://git.internal/team/stack",
		"ssh://git@github.com/owner/repo.git",
		"git@github.com:owner/repo.git",
		"git://github.com/owner/repo",
	}
	for _, u := range ok {
		if err := ValidateGitURL(u); err != nil {
			t.Errorf("ValidateGitURL(%q) = %v, want nil", u, err)
		}
	}
	bad := []string{"", "   ", "/srv/repos/x", "./local-repo", `C:\repos\x`, "ftp://host/repo", "https://user:tok@host/repo.git", "https://host/repo\n-x"}
	for _, u := range bad {
		if err := ValidateGitURL(u); err == nil {
			t.Errorf("ValidateGitURL(%q) = nil, want error", u)
		}
	}
}

func TestLocalCloneNeedsAllowList(t *testing.T) {
	// file:// is a valid git URL but a host-local one, so it is gated by the same
	// allow-list as directory import. Without roots it must be refused outright.
	root := t.TempDir()
	inside := fileURL(filepath.Join(root, "repo.git"))
	outside := fileURL(filepath.Join(t.TempDir(), "repo.git"))

	if err := validateLocalGitURL(inside, nil); err == nil {
		t.Error("file:// clones must be disabled when no roots are configured")
	}
	if err := validateLocalGitURL(inside, []string{root}); err != nil {
		t.Errorf("a repository inside an allowed root was rejected: %v", err)
	}
	if err := validateLocalGitURL(outside, []string{root}); err == nil {
		t.Error("a repository outside the allowed roots was accepted")
	}
	// Remote URLs are not affected by the local allow-list.
	if err := validateLocalGitURL("https://github.com/owner/repo.git", nil); err != nil {
		t.Errorf("https URL rejected by the local check: %v", err)
	}
}

func TestValidateGitRefAndRedact(t *testing.T) {
	for _, r := range []string{"main", "release/1.2", "v1.0.0", "feature_x"} {
		if err := validateGitRef(r); err != nil {
			t.Errorf("validateGitRef(%q) = %v", r, err)
		}
	}
	for _, r := range []string{"main~1", "a..b", "-x", "/abs", "bad ref", "heads/x^{}", "a/", ".hidden"} {
		if err := validateGitRef(r); err == nil {
			t.Errorf("validateGitRef(%q) = nil, want error", r)
		}
	}
	if got := redactURL("https://user:tok@github.com/o/r.git"); got != "https://github.com/o/r.git" {
		t.Errorf("redactURL = %q", got)
	}
}

func makeZip(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestStageFromZipRejectsTraversalAndSymlinks(t *testing.T) {
	// An escaping member fails the whole archive closed rather than being
	// quietly skipped: a partial tree would deploy as something unintended.
	for _, name := range []string{"../escape.txt", "/etc/escape.txt", "a/../../escape.txt"} {
		data := makeZip(t, map[string]string{
			"docker-compose.yml": demoCompose,
			name:                 "nope",
		})
		st, err := stageFromZip(bytes.NewReader(data), int64(len(data)))
		if err == nil {
			st.cleanup()
			t.Errorf("archive with entry %q was accepted", name)
			continue
		}
		if _, statErr := os.Stat(filepath.Join(os.TempDir(), "escape.txt")); statErr == nil {
			t.Errorf("entry %q may have escaped the staging directory", name)
		}
	}

	// A symlink member is refused rather than materialised.
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	h := &zip.FileHeader{Name: "link"}
	h.SetMode(0777 | os.ModeSymlink)
	w, err := zw.CreateHeader(h)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write([]byte("/etc/passwd"))
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	st2, err := stageFromZip(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err == nil {
		st2.cleanup()
		t.Error("symlink entry was accepted")
	}
}

func TestStageFromZipRejectsZipBomb(t *testing.T) {
	data := makeZip(t, map[string]string{"docker-compose.yml": strings.Repeat("A", 2<<20)})
	// Claim a tiny compressed size while the members declare 2 MiB: the ratio
	// check is what stops a 42.zip style bomb from being inflated.
	if _, err := stageFromZip(bytes.NewReader(data), 1024); err == nil {
		t.Error("zip bomb ratio was accepted")
	}
}

func TestPreviewFromZipAndCommit(t *testing.T) {
	data := makeZip(t, map[string]string{
		"my-stack/docker-compose.yml": demoCompose,
		"my-stack/.env":               "POSTGRES_PASSWORD=s3cr3t\n",
		"my-stack/app/config.yaml":    "key: value\n",
		"my-stack/README.md":          "hello\n",
		"my-stack/.git/config":        "junk\n",
	})
	st, err := stageFromZip(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	defer st.cleanup()

	p, err := buildPreview("archive", st, ImportOptions{}, "", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if p.SuggestedName != "my-stack" {
		t.Errorf("suggested name = %q, want my-stack", p.SuggestedName)
	}
	if p.BaseFile != "docker-compose.yml" {
		t.Errorf("base file = %q", p.BaseFile)
	}
	if p.EnvFile != "" {
		t.Error(".env was adopted without IncludeEnv")
	}
	if len(p.Services) != 2 {
		t.Errorf("services = %v", p.Services)
	}

	base := t.TempDir()
	s := &Storage{BaseDir: base}
	res, err := s.CommitImport(&p, st.dir, ImportOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Name != "my-stack" {
		t.Errorf("name = %q", res.Name)
	}
	if res.EnvIncluded {
		t.Error("env was included despite IncludeEnv=false")
	}
	dir := res.Directory
	for _, want := range []string{"docker-compose.yml", filepath.Join("app", "config.yaml")} {
		if _, err := os.Stat(filepath.Join(dir, want)); err != nil {
			t.Errorf("missing %s in the stack: %v", want, err)
		}
	}
	// WriteStackFiles always materialises .env (it is part of the managed
	// layout), so declining the environment must leave it *empty*, not carry the
	// imported values through.
	envRaw, err := os.ReadFile(filepath.Join(dir, ".env"))
	if err != nil && !os.IsNotExist(err) {
		t.Errorf("unexpected .env state: %v", err)
	}
	if len(envRaw) != 0 {
		t.Errorf(".env kept the imported values: %q", envRaw)
	}
	if _, err := os.Stat(filepath.Join(dir, ".git")); !os.IsNotExist(err) {
		t.Error("junk .git directory was copied into the stack")
	}
	if meta := ReadImportMeta(dir); meta == nil || meta.SourceKind != "archive" {
		t.Errorf("provenance sidecar missing or wrong: %+v", meta)
	}
}

func TestCommitImportAdoptsEnvAndRefusesCollision(t *testing.T) {
	data := makeZip(t, map[string]string{
		"stack-a/docker-compose.yml": demoCompose,
		"stack-a/.env":               "POSTGRES_PASSWORD=s3cr3t\n",
	})
	st, err := stageFromZip(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	defer st.cleanup()

	base := t.TempDir()
	s := &Storage{BaseDir: base}

	p, err := buildPreview("archive", st, ImportOptions{IncludeEnv: true}, "", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := s.CommitImport(&p, st.dir, ImportOptions{IncludeEnv: true})
	if err != nil {
		t.Fatal(err)
	}
	if !res.EnvIncluded {
		t.Error("env not included")
	}
	envRaw, err := os.ReadFile(filepath.Join(res.Directory, ".env"))
	if err != nil || !strings.Contains(string(envRaw), "s3cr3t") {
		t.Errorf(".env not adopted: %q %v", envRaw, err)
	}

	// Same name again without Replace must be refused, not silently merged.
	p2, err := buildPreview("archive", st, ImportOptions{}, "", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CommitImport(&p2, st.dir, ImportOptions{}); err == nil {
		t.Error("an existing stack was overwritten without Replace")
	}
	if _, err := s.CommitImport(&p2, st.dir, ImportOptions{Replace: true}); err != nil {
		t.Errorf("Replace=true should succeed: %v", err)
	}
}

func TestCommitImportReRootsNestedBase(t *testing.T) {
	// Docker resolves relative paths against the *base* file's directory, so the
	// tree has to be re-rooted there or the build context stops existing.
	data := makeZip(t, map[string]string{
		"monorepo/deploy/docker-compose.yml": demoCompose,
		"monorepo/deploy/app/conf.txt":       "inside\n",
		"monorepo/shared/util.txt":           "outside\n",
	})
	st, err := stageFromZip(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	defer st.cleanup()

	p, err := buildPreview("archive", st, ImportOptions{}, "", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	s := &Storage{BaseDir: t.TempDir()}
	res, err := s.CommitImport(&p, st.dir, ImportOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(res.Directory, "app", "conf.txt")); err != nil {
		t.Errorf("file under the base directory was not preserved: %v", err)
	}
	if len(res.OutsideSourceRoot) == 0 {
		t.Error("files above the base directory were not reported")
	}
}

func TestStageFromDirRootsOutsideAllowList(t *testing.T) {
	allowed := t.TempDir()
	outside := t.TempDir()
	writeStackTestFile(t, outside, "docker-compose.yml", demoCompose)
	if _, _, err := stageFromDir(outside, allowed); err == nil {
		t.Error("a directory outside the allow-list was staged")
	}

	writeStackTestFile(t, allowed, "sub/docker-compose.yml", demoCompose)
	st, _, err := stageFromDir(filepath.Join(allowed, "sub"), allowed)
	if err != nil {
		t.Fatal(err)
	}
	defer st.cleanup()
	if len(st.files) != 1 {
		t.Errorf("files = %v", st.files)
	}
}

func TestComposeCandidatesPrefersCanonicalName(t *testing.T) {
	files := []ImportFile{{Path: "docker-compose.yml"}, {Path: "compose.yaml"}, {Path: "deploy/compose.yaml"}, {Path: "README.md"}}
	cands := composeCandidates(files)
	// compose.yaml outranks docker-compose.yml (Docker's own resolution order)
	// and both root files outrank the nested one.
	if len(cands) == 0 || cands[0] != "compose.yaml" || cands[1] != "docker-compose.yml" {
		t.Errorf("candidates = %v", cands)
	}
	if cands[len(cands)-1] != "deploy/compose.yaml" {
		t.Errorf("nested file should rank last: %v", cands)
	}
	for _, c := range cands {
		if c == "README.md" {
			t.Error("non-compose file listed as a candidate")
		}
	}
}

func TestComposeServiceNames(t *testing.T) {
	got := ComposeServiceNames(demoCompose)
	if len(got) != 2 || got[0] != "db" || got[1] != "web" {
		t.Errorf("service names = %v", got)
	}
	if got := ComposeServiceNames("services:\n"); len(got) != 0 {
		t.Errorf("expected none, got %v", got)
	}
}

func TestImportMetaRoundTrip(t *testing.T) {
	dir := t.TempDir()
	meta := ImportMeta{ExtraComposeFiles: []string{"override.yml"}, SourceKind: "git", SourceRef: "main", SourceCommit: "abc", BaseFileName: "compose.yaml"}
	if err := WriteImportMeta(dir, meta); err != nil {
		t.Fatal(err)
	}
	got := ReadImportMeta(dir)
	if got == nil || got.SourceCommit != "abc" || len(got.ExtraComposeFiles) != 1 {
		t.Fatalf("round trip failed: %+v", got)
	}

	// A corrupt sidecar must not break callers that read the stack page.
	if err := os.WriteFile(filepath.Join(dir, ImportMetaFileName), []byte("{"), 0644); err != nil {
		t.Fatal(err)
	}
	if got := ReadImportMeta(dir); got != nil {
		t.Error("corrupt sidecar should read as absent")
	}
}
