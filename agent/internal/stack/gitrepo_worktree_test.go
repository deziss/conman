package stack

import (
	"os"
	"path/filepath"
	"testing"
)

// PushDir builds the commit out of whatever replaceWorkingTree puts in the scratch
// clone, so this is where the "never publish host state" rule is enforced -
// including when the caller asked to include .env.
func TestReplaceWorkingTreeDropsEnvBackupAndSidecars(t *testing.T) {
	src := stackFixture(t)
	dest := t.TempDir()

	if err := os.WriteFile(filepath.Join(dest, "removed-later.yml"), []byte("stale: true\n"), 0644); err != nil {
		t.Fatal(err)
	}

	if err := replaceWorkingTree(dest, src); err != nil {
		t.Fatalf("replaceWorkingTree: %v", err)
	}

	var names []string
	err := filepath.Walk(dest, func(path string, fi os.FileInfo, err error) error {
		if err != nil || fi.IsDir() {
			return err
		}
		rel, rerr := filepath.Rel(dest, path)
		if rerr != nil {
			return rerr
		}
		names = append(names, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, n := range names {
		got[n] = true
	}

	for _, unwanted := range []string{
		".env.bak", ".conman.spec.json", ".conman.spec.json.bak",
		".conman.import.json", ".conman.import.json.bak",
		"docker-compose.yml.bak", "scratch.tmp", "node_modules/pkg/index.js",
		"removed-later.yml",
	} {
		if got[unwanted] {
			t.Errorf("pushed tree contains %s", unwanted)
		}
	}
	// .env itself is kept here on purpose: the caller decides via include_env, and
	// PushDir has already handed over a pre-filtered tree when it was not asked.
	for _, want := range []string{"docker-compose.yml", ".env.production", "config/app.yml"} {
		if !got[want] {
			t.Errorf("pushed tree is missing %s (got %v)", want, names)
		}
	}
}

// The tree the commit is built from is a full replacement, so a file the stack no
// longer has must not linger in the pushed tree either.
func TestReplaceWorkingTreeRemovesStaleFiles(t *testing.T) {
	src := t.TempDir()
	dest := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "docker-compose.yml"), []byte("services: {}\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dest, "removed-later.yml"), []byte("stale: true\n"), 0644); err != nil {
		t.Fatal(err)
	}

	if err := replaceWorkingTree(dest, src); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dest, "docker-compose.yml")); err != nil {
		t.Errorf("the definition itself must be published: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dest, "removed-later.yml")); !os.IsNotExist(err) {
		t.Errorf("a file the stack no longer has was still published: err = %v", err)
	}
}
