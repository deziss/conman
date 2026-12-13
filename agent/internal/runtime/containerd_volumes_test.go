package runtime

import (
	"os"
	"path/filepath"
	"testing"
)

func TestNerdctlDataStoreMatchesNerdctlHash(t *testing.T) {
	// nerdctl's own documented value for the default socket:
	// echo -n /run/containerd/containerd.sock | sha256sum | cut -c1-8
	// The hash is what must match nerdctl byte for byte; the join uses the host
	// separator, so the expected path is built with filepath.Join.
	got := nerdctlDataStore("/var/lib/nerdctl", "/run/containerd/containerd.sock")
	if want := filepath.Join("/var/lib/nerdctl", "1935db59"); got != want {
		t.Fatalf("nerdctlDataStore = %s, want %s", got, want)
	}
	if got := nerdctlDataStore("/x", "unix:///run/containerd/containerd.sock"); got != filepath.Join("/x", "1935db59") {
		t.Fatalf("unix:// prefix must be stripped, got %s", got)
	}
}

// makeNerdctlVolume lays out a volume the way nerdctl does:
// <store>/volumes/<ns>/<name>/{volume.json,_data/}.
func makeNerdctlVolume(t *testing.T, store, ns, name, labels string, data string) {
	t.Helper()
	dir := filepath.Join(store, "volumes", ns, name)
	if err := os.MkdirAll(filepath.Join(dir, "_data"), 0o755); err != nil {
		t.Fatal(err)
	}
	if labels != "" {
		if err := os.WriteFile(filepath.Join(dir, "volume.json"), []byte(labels), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if data != "" {
		if err := os.WriteFile(filepath.Join(dir, "_data", "file.txt"), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestVolumeStoreReadsNerdctlLayout(t *testing.T) {
	store := t.TempDir()
	makeNerdctlVolume(t, store, "default", "pgdata", `{"labels":{"app":"db"}}`, "0123456789")
	makeNerdctlVolume(t, store, "default", "cache", "", "")
	// A directory without _data is not a volume.
	if err := os.MkdirAll(filepath.Join(store, "volumes", "default", "stray"), 0o755); err != nil {
		t.Fatal(err)
	}

	vs := volumeStore{root: filepath.Join(store, "volumes")}
	list := vs.list("default")
	if len(list) != 2 {
		t.Fatalf("listed %d volumes, want 2: %+v", len(list), list)
	}
	var pg volumeRecord
	for _, v := range list {
		if v.name == "pgdata" {
			pg = v
		}
	}
	if pg.labels["app"] != "db" {
		t.Fatalf("labels = %v", pg.labels)
	}
	if want := filepath.Join(store, "volumes", "default", "pgdata", "_data"); pg.mountpoint != want {
		t.Fatalf("mountpoint = %s, want %s", pg.mountpoint, want)
	}
	if size := dirSize(pg.mountpoint); size != 10 {
		t.Fatalf("size = %d, want 10 bytes of data", size)
	}
	if got := vs.list("other-ns"); len(got) != 0 {
		t.Fatalf("namespace isolation broken: %+v", got)
	}
}

func TestVolumeNameValidation(t *testing.T) {
	for _, ok := range []string{"pgdata", "my-vol_1.2", "ab"} {
		if !volumeNameRE.MatchString(ok) {
			t.Errorf("%q should be a valid volume name", ok)
		}
	}
	for _, bad := range []string{"", "a", "../etc", "-x", "a/b", "a b"} {
		if volumeNameRE.MatchString(bad) {
			t.Errorf("%q must be rejected", bad)
		}
	}
}
