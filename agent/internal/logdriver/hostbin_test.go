package logdriver

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCopyExecutableStagesWithExecBit(t *testing.T) {
	src := filepath.Join(t.TempDir(), "conman-agent")
	if err := os.WriteFile(src, []byte("#!/bin/sh\necho ok\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "bin", "conman-agent")
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := copyExecutable(src, dst); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(dst)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o755 {
		t.Fatalf("mode = %v, want 0755", info.Mode().Perm())
	}
	data, _ := os.ReadFile(dst)
	if string(data) != "#!/bin/sh\necho ok\n" {
		t.Fatalf("content = %q", data)
	}
	// Re-staging replaces the file atomically without leaving temp files behind.
	if err := copyExecutable(src, dst); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(filepath.Dir(dst))
	if len(entries) != 1 {
		t.Fatalf("temp files left behind: %d entries", len(entries))
	}
}

func TestStageLogDriverOutsideContainerUsesExecutable(t *testing.T) {
	if InContainer() {
		t.Skip("running inside a container; the outside-container path is not testable here")
	}
	got, err := StageLogDriver(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	self, _ := os.Executable()
	if got != self {
		t.Fatalf("StageLogDriver = %s, want the agent executable %s", got, self)
	}
}
