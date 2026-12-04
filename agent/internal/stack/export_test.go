package stack

import (
	"archive/zip"
	"bytes"
	"io"
	"os"
	"path/filepath"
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
	return dir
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
