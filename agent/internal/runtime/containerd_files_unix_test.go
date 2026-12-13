//go:build !windows

package runtime

import (
	"archive/tar"
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cyphar/filepath-securejoin"
)

func TestSafeTarNameRefusesEscapes(t *testing.T) {
	ok := map[string]string{
		"etc/hosts":    "etc/hosts",
		"./app/run.sh": "app/run.sh",
		"a/../b":       "b",
	}
	for in, want := range ok {
		got, err := safeTarName(in)
		if err != nil || got != want {
			t.Errorf("safeTarName(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"/etc/passwd", "../x", "a/../../x", "..", `dir\evil`} {
		if _, err := safeTarName(bad); err == nil {
			t.Errorf("safeTarName(%q) accepted an escaping name", bad)
		}
	}
}

func TestSecureJoinKeepsSymlinksInsideRoot(t *testing.T) {
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret")
	if err := os.WriteFile(secret, []byte("host"), 0o600); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "inside"), []byte("container"), 0o644); err != nil {
		t.Fatal(err)
	}
	// An absolute symlink that points at the host. Inside the container root it
	// must resolve relative to the root, never to the host path.
	if err := os.Symlink(secret, filepath.Join(root, "escape")); err != nil {
		t.Fatal(err)
	}
	rootFile, err := os.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer rootFile.Close()

	for _, p := range []string{"/escape", "../../" + secret, "/../../" + secret} {
		h, err := securejoin.OpenatInRoot(rootFile, p)
		if err == nil {
			f, rerr := securejoin.Reopen(h, os.O_RDONLY)
			h.Close()
			if rerr != nil {
				continue
			}
			data, _ := io.ReadAll(f)
			f.Close()
			if string(data) == "host" {
				t.Fatalf("OpenatInRoot(%q) read the host file", p)
			}
		}
	}
	h, err := securejoin.OpenatInRoot(rootFile, "/inside")
	if err != nil {
		t.Fatalf("legitimate path refused: %v", err)
	}
	f, err := securejoin.Reopen(h, os.O_RDONLY)
	h.Close()
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(f)
	f.Close()
	if string(data) != "container" {
		t.Fatalf("inside read = %q", data)
	}
}

func TestExtractEntryWritesOnlyBelowRoot(t *testing.T) {
	root := t.TempDir()
	rootFile, err := os.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer rootFile.Close()

	hdr := &tar.Header{Name: "app.conf", Typeflag: tar.TypeReg, Mode: 0o640}
	if err := extractEntry(rootFile, "/etc/app/app.conf", hdr, strings.NewReader("k=v")); err != nil {
		t.Fatalf("extract: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(root, "etc", "app", "app.conf"))
	if err != nil || string(got) != "k=v" {
		t.Fatalf("written file = %q, %v", got, err)
	}

	// A symlink planted at the leaf must not be followed on write (O_NOFOLLOW).
	victim := filepath.Join(t.TempDir(), "victim")
	if err := os.WriteFile(victim, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, filepath.Join(root, "etc", "app", "planted")); err != nil {
		t.Fatal(err)
	}
	err = extractEntry(rootFile, "/etc/app/planted", &tar.Header{Name: "planted", Typeflag: tar.TypeReg, Mode: 0o600}, strings.NewReader("pwned"))
	if err == nil {
		t.Fatal("writing through a planted symlink must fail")
	}
	if b, _ := os.ReadFile(victim); string(b) != "keep" {
		t.Fatalf("victim outside root was modified: %q", b)
	}
}

func TestTarEntryRoundTripsDirectoryAndSymlinks(t *testing.T) {
	src := t.TempDir()
	if err := os.MkdirAll(filepath.Join(src, "conf"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "conf", "a.txt"), []byte("alpha"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc/hostname", filepath.Join(src, "conf", "link")); err != nil {
		t.Fatal(err)
	}
	dir, err := os.Open(src)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()

	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	if err := tarEntry(tw, dir, "data"); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}

	seen := map[string]string{}
	tr := tar.NewReader(&buf)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		switch h.Typeflag {
		case tar.TypeReg:
			b, _ := io.ReadAll(tr)
			seen[h.Name] = string(b)
		case tar.TypeSymlink:
			seen[h.Name] = "->" + h.Linkname
		}
	}
	if seen["data/conf/a.txt"] != "alpha" {
		t.Fatalf("file entry = %q (all: %v)", seen["data/conf/a.txt"], seen)
	}
	if seen["data/conf/link"] != "->/etc/hostname" {
		t.Fatalf("symlink must be archived as a link, got %q", seen["data/conf/link"])
	}
}
