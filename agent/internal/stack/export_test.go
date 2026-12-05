package stack

import (
	"archive/zip"
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// stackFixture writes a stack directory the way the agent leaves one after a
// deploy: the definition, the environment, a reconciler backup set, the internal
// sidecars, plus files that must survive.
func stackFixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{
		"docker-compose.yml":        "services:\n  web:\n    image: nginx:alpine\n",
		"docker-compose.yml.bak":    "services:\n  web:\n    image: nginx:1.25\n",
		".env":                      "DB_PASSWORD=s3cret\n",
		".env.bak":                  "DB_PASSWORD=older-s3cret\n",
		".env.example":              "DB_PASSWORD=\n",
		".env.production":           "DB_PASSWORD=prod\n",
		".conman.spec.json":         `{"config_hash":"abc"}`,
		".conman.spec.json.bak":     `{"config_hash":"old"}`,
		".conman.import.json":       `{"source_commit":"deadbeef"}`,
		".conman.import.json.bak":   `{"source_commit":"cafe"}`,
		"config/app.yml":            "key: value\n",
		"config/nginx/app.conf":     "server { listen 80; }\n",
		".dockerignore":             "build/\n",
		"scratch.tmp":               "temp\n",
		"node_modules/pkg/index.js": "junk\n",
	}
	for name, content := range files {
		full := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}

	// A symlink inside the tree and one that reaches outside it. Creating them
	// needs a privilege Windows only grants to administrators or Developer Mode,
	// so failure is tolerated and the symlink tests skip on Lstat instead.
	outside := filepath.Join(filepath.Dir(dir), "outside")
	if err := os.MkdirAll(outside, 0755); err == nil {
		_ = os.WriteFile(filepath.Join(outside, "secret.env"), []byte("OUTSIDE_SECRET=leaky\n"), 0644)
		_ = os.Symlink(filepath.Join(outside, "secret.env"), filepath.Join(dir, "link-outside.env"))
	}
	_ = os.Symlink("docker-compose.yml", filepath.Join(dir, "link-compose.yml"))
	return dir
}

// exportArchiveEntries writes the archive and returns what it actually contains,
// measured by reading every entry back out, so a test can compare a reported
// number against real bytes rather than against a second calculation.
func exportArchiveEntries(t *testing.T, dir string, opts ExportOptions) map[string]int {
	t.Helper()
	var buf bytes.Buffer
	if err := WriteExportArchive(&buf, dir, opts); err != nil {
		t.Fatalf("WriteExportArchive(%s): %v", opts.EnvPolicy, err)
	}
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]int{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		content, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		out[f.Name] = len(content)
	}
	return out
}

// The summary exists so the UI can say "this export is N files, M bytes" before
// the download starts, so it has to agree with the archive entry for entry -
// including the names-only .env.example, which the archive generates rather than
// copies. SummarizeExport used to size the file list on its own, which left the
// generated .env.example out of both the count and the total, and would hide any
// future drift between the two filters behind a number nobody could trust.
func TestExportSummaryReportsExactlyWhatTheArchiveContains(t *testing.T) {
	dir := stackFixture(t)

	for _, policy := range []string{EnvExportExclude, EnvExportNames, EnvExportInclude} {
		opts := ExportOptions{EnvPolicy: policy}
		sum, err := SummarizeExport(dir, opts)
		if err != nil {
			t.Fatalf("SummarizeExport(%s): %v", policy, err)
		}
		want := exportArchiveEntries(t, dir, opts)

		reported := map[string]bool{}
		for _, n := range sum.Files {
			if reported[n] {
				t.Errorf("policy %s listed %s twice", policy, n)
			}
			reported[n] = true
		}
		for name := range want {
			if !reported[name] {
				t.Errorf("policy %s: archive contains %s but the summary omits it", policy, name)
			}
		}
		for _, name := range sum.Files {
			if _, ok := want[name]; !ok {
				t.Errorf("policy %s: summary promises %s which the archive does not contain", policy, name)
			}
		}
		if len(sum.Files) != len(want) {
			t.Errorf("policy %s: summary reports %d files, archive contains %d", policy, len(sum.Files), len(want))
		}

		var total int
		for _, size := range want {
			total += size
		}
		if sum.TotalBytes != int64(total) {
			t.Errorf("policy %s: summary total_bytes = %d, archive holds %d", policy, sum.TotalBytes, total)
		}
	}
}

// Under exclude/names the archive carries a generated .env.example, so the
// summary has to count it; under include it carries the source copy plus .env.
// Naming the expected set here keeps the equality test above from passing
// against two filters that drifted together in the wrong direction.
func TestExportSummaryFileSetPerPolicy(t *testing.T) {
	dir := stackFixture(t)

	for _, tc := range []struct {
		policy string
		want   []string
		deny   []string
	}{
		{
			policy: EnvExportExclude,
			want: []string{
				".dockerignore", ".env.example", ".env.production", "config/app.yml",
				"config/nginx/app.conf", "docker-compose.yml",
			},
			deny: []string{".env", ".env.bak", "scratch.tmp", ".conman.spec.json",
				".conman.import.json", "node_modules/pkg/index.js",
				"link-compose.yml", "link-outside.env"},
		},
		{
			policy: EnvExportInclude,
			want: []string{
				".dockerignore", ".env", ".env.example", ".env.production",
				"config/app.yml", "config/nginx/app.conf", "docker-compose.yml",
			},
			deny: []string{".env.bak", "scratch.tmp", ".conman.spec.json",
				".conman.import.json", "node_modules/pkg/index.js",
				"link-compose.yml", "link-outside.env"},
		},
	} {
		opts := ExportOptions{EnvPolicy: tc.policy}
		sum, err := SummarizeExport(dir, opts)
		if err != nil {
			t.Fatalf("SummarizeExport(%s): %v", tc.policy, err)
		}
		got := map[string]bool{}
		for _, n := range sum.Files {
			got[n] = true
		}
		for _, name := range tc.want {
			if !got[name] {
				t.Errorf("policy %s summary omitted %s (got %v)", tc.policy, name, sum.Files)
			}
		}
		for _, name := range tc.deny {
			if got[name] {
				t.Errorf("policy %s summary listed %s", tc.policy, name)
			}
		}
		// The same names the summary must not promise must not be shipped either.
		for name := range exportArchiveEntries(t, dir, opts) {
			for _, name2 := range tc.deny {
				if name == name2 {
					t.Errorf("policy %s archive contains %s", tc.policy, name)
				}
			}
		}
	}
}

// A symlink is never exported, and neither is anything it points at: the summary
// must not report bytes for content the archive refuses to read. Symlink creation
// needs a privilege Windows only grants to administrators or Developer Mode.
func TestExportIgnoresSymlinksEntirely(t *testing.T) {
	dir := stackFixture(t)
	if _, err := os.Lstat(filepath.Join(dir, "link-outside.env")); err != nil {
		t.Skip("platform does not allow creating symlinks here")
	}

	sum, err := SummarizeExport(dir, ExportOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range sum.Files {
		if n == "link-compose.yml" || n == "link-outside.env" {
			t.Errorf("summary listed symlink %s", n)
		}
	}
	for name := range exportArchiveEntries(t, dir, ExportOptions{}) {
		if name == "link-compose.yml" || name == "link-outside.env" {
			t.Errorf("archive contained symlink %s", name)
		}
	}
	// Counting a link target rather than refusing it is the bug being pinned, and
	// equality against the real archive bytes is what catches it: the target weighs
	// more than any file the export is allowed to carry.
	outside, err := os.ReadFile(filepath.Join(filepath.Dir(dir), "outside", "secret.env"))
	if err != nil {
		t.Fatal(err)
	}
	if len(outside) == 0 {
		t.Fatal("symlink target is empty, the test needs weight to detect")
	}
	var total int
	for name, size := range exportArchiveEntries(t, dir, ExportOptions{}) {
		total += size
		if strings.HasPrefix(name, "link-") {
			t.Errorf("archive carried the symlink %s", name)
		}
	}
	if sum.TotalBytes != int64(total) {
		t.Errorf("total_bytes = %d, archive holds %d; symlink target weighs %d",
			sum.TotalBytes, total, len(outside))
	}
}

func TestIsInternalStackFile(t *testing.T) {
	// .env.bak is the case that matters: CreateStackBackup snapshots the live .env
	// before every deploy, so exporting it publishes the secret the .env filter was
	// written to protect.
	for _, p := range []string{
		".env.bak",
		".conman.spec.json",
		".conman.spec.json.bak",
		".conman.import.json",
		"docker-compose.yml.bak",
		"config/app.yml.bak",
		"x.tmp",
	} {
		if !IsInternalStackFile(p) {
			t.Errorf("IsInternalStackFile(%q) = false, want true", p)
		}
	}
	// .env.production is a real compose input referenced by env_file:, so treating
	// it as bookkeeping would break the stack that gets exported.
	for _, p := range []string{
		".env",
		".env.production",
		".env.example",
		"docker-compose.yml",
		"config/app.yml",
		"backup/postgres.sql",
	} {
		if IsInternalStackFile(p) {
			t.Errorf("IsInternalStackFile(%q) = true, want false", p)
		}
	}
}

// SummarizeExport and WriteExportArchive share one filter, so both have to drop
// the same files: a summary that promises a clean export while the zip carries
// .env.bak is worse than no filter at all.
func TestExportExcludesEnvBackupAndSidecars(t *testing.T) {
	dir := stackFixture(t)

	for _, policy := range []string{EnvExportExclude, EnvExportNames} {
		sum, err := SummarizeExport(dir, ExportOptions{EnvPolicy: policy})
		if err != nil {
			t.Fatalf("SummarizeExport(%s): %v", policy, err)
		}
		got := map[string]bool{}
		for _, n := range sum.Files {
			got[n] = true
		}
		for _, unwanted := range []string{
			".env", ".env.bak", ".conman.spec.json", ".conman.spec.json.bak",
			".conman.import.json", ".conman.import.json.bak", "docker-compose.yml.bak",
			"scratch.tmp", "node_modules/pkg/index.js",
		} {
			if got[unwanted] {
				t.Errorf("policy %s exported %s", policy, unwanted)
			}
		}
		for _, want := range []string{"docker-compose.yml", ".env.production", "config/app.yml"} {
			if !got[want] {
				t.Errorf("policy %s dropped %s", policy, want)
			}
		}
		if sum.EnvIncluded {
			t.Errorf("policy %s reported the environment as included", policy)
		}
		if len(sum.EnvKeys) != 1 || sum.EnvKeys[0] != "DB_PASSWORD" {
			t.Errorf("policy %s env keys = %v, want [DB_PASSWORD]", policy, sum.EnvKeys)
		}
	}
}

// Even the explicit include-the-secrets policy must not carry the reconciler's
// .bak snapshots or the host-specific sidecars. Opting in to publishing .env is
// not consent to publishing every stale copy of it.
func TestExportIncludePolicyStillDropsBackups(t *testing.T) {
	dir := stackFixture(t)

	var buf bytes.Buffer
	if err := WriteExportArchive(&buf, dir, ExportOptions{EnvPolicy: EnvExportInclude}); err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, f := range zr.File {
		seen[f.Name] = true
	}
	for _, unwanted := range []string{
		".env.bak", ".conman.spec.json", ".conman.spec.json.bak",
		".conman.import.json", "docker-compose.yml.bak", "scratch.tmp",
	} {
		if seen[unwanted] {
			t.Errorf("include-policy archive contains %s", unwanted)
		}
	}
	if !seen[".env"] {
		t.Error("include_env was requested but .env is missing from the archive")
	}
}

// The archive filter is a deny list, so it has to be checked against the actual
// bytes too - a name that is skipped while listing can still be written by name.
// Contents are read back out of each entry, because a deflated stream would hide a
// match from a scan of the raw file.
func TestExportArchiveCarriesNoSecretBytes(t *testing.T) {
	dir := stackFixture(t)

	var buf bytes.Buffer
	if err := WriteExportArchive(&buf, dir, ExportOptions{EnvPolicy: EnvExportExclude}); err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		content, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		for _, secret := range [][]byte{[]byte("s3cret"), []byte("older-s3cret")} {
			if bytes.Contains(content, secret) {
				t.Errorf("archive entry %s carries %q", f.Name, secret)
			}
		}
		// .env.production is deliberately kept (compose env_file: input), so only
		// the live .env and its backup are expected to hold a password here.
		if f.Name == ".env" || f.Name == ".env.bak" {
			t.Errorf("exclude policy emitted %s", f.Name)
		}
	}
}
