package stack

import (
	"os"
	"path/filepath"
	"testing"
)

func TestValidStackName(t *testing.T) {
	valid := []string{"web-app", "a.b_c-1", "MyStack1"}
	invalid := []string{"", ".", "..", "../evil", "a/b", `a\b`, "a b", "a$b", "a..b/", "x\ny"}

	for _, n := range valid {
		if !ValidStackName(n) {
			t.Errorf("ValidStackName(%q) = false, want true", n)
		}
	}
	for _, n := range invalid {
		if ValidStackName(n) {
			t.Errorf("ValidStackName(%q) = true, want false", n)
		}
	}
}

func TestWriteStackFilesRejectsTraversalName(t *testing.T) {
	dir := t.TempDir()
	s := NewStorage(dir)

	if _, err := s.WriteStackFiles("../escape", "services: {}", "", "managed"); err == nil {
		t.Fatal("expected error for path traversal stack name, got nil")
	}
	if _, err := os.Stat(filepath.Join(dir, "..", "escape")); err == nil {
		t.Fatal("escape directory was created outside base dir")
	}
}

func TestLoadRegistryCorruptReturnsError(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".registry.json"), []byte("{torn write"), 0644); err != nil {
		t.Fatal(err)
	}

	reg, err := LoadRegistry(dir)
	if err == nil {
		t.Fatal("expected error for corrupt registry, got nil (callers would treat registry as empty)")
	}
	if reg != nil {
		t.Errorf("expected nil registry on error, got %v", reg)
	}
}

func TestSaveAndLoadRegistryRoundTrip(t *testing.T) {
	dir := t.TempDir()

	if err := SaveRegistry(dir, map[string]string{"web": "/opt/web"}); err != nil {
		t.Fatalf("SaveRegistry: %v", err)
	}
	reg, err := LoadRegistry(dir)
	if err != nil {
		t.Fatalf("LoadRegistry: %v", err)
	}
	if reg["web"] != "/opt/web" {
		t.Errorf("registry = %v, want web -> /opt/web", reg)
	}

	if err := UpdateRegistry(dir, func(m map[string]string) { delete(m, "web"); m["db"] = "/opt/db" }); err != nil {
		t.Fatalf("UpdateRegistry: %v", err)
	}
	reg, err = LoadRegistry(dir)
	if err != nil {
		t.Fatalf("LoadRegistry after update: %v", err)
	}
	if _, ok := reg["web"]; ok {
		t.Error("web should have been deleted")
	}
	if reg["db"] != "/opt/db" {
		t.Errorf("db = %q, want /opt/db", reg["db"])
	}
}

func TestUpdateRegistrySkippedOnCorrupt(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".registry.json")
	if err := os.WriteFile(path, []byte("{{{"), 0644); err != nil {
		t.Fatal(err)
	}

	err := UpdateRegistry(dir, func(m map[string]string) { m["x"] = "y" })
	if err == nil {
		t.Fatal("expected UpdateRegistry to fail on corrupt registry")
	}

	// The corrupt file must not have been overwritten with the mutation.
	data, _ := os.ReadFile(path)
	if string(data) != "{{{" {
		t.Errorf("corrupt registry file was overwritten: %q", string(data))
	}
}
