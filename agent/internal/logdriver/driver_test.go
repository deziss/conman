package logdriver

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestServeWritesJSONFileOverPipes drives the protocol with pipes standing in
// for fds 3 and 4 and checks the json-file output and the ready callback.
func TestServeWritesJSONFileOverPipes(t *testing.T) {
	dir := t.TempDir()
	outR, outW := io.Pipe()
	errR, errW := io.Pipe()

	readyCalled := false
	done := make(chan error, 1)
	go func() {
		done <- Serve(dir, "conman-test", "abc123", outR, errR, func() error {
			readyCalled = true
			return nil
		})
	}()

	go func() {
		_, _ = outW.Write([]byte("hello\npartial"))
		_, _ = outW.Write([]byte(" line\n"))
		outW.Close()
	}()
	go func() {
		_, _ = errW.Write([]byte("boom\n"))
		errW.Close()
	}()

	if err := <-done; err != nil {
		t.Fatalf("Serve: %v", err)
	}
	if !readyCalled {
		t.Fatal("ready was not called before streaming")
	}

	f, err := os.Open(filepath.Join(dir, "conman-test", "abc123.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var stdout, stderr []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var e struct {
			Log    string `json:"log"`
			Stream string `json:"stream"`
			Time   string `json:"time"`
		}
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			t.Fatalf("bad json line %q: %v", sc.Text(), err)
		}
		if e.Time == "" {
			t.Fatalf("entry without time: %q", sc.Text())
		}
		if e.Stream == "stderr" {
			stderr = append(stderr, e.Log)
		} else {
			stdout = append(stdout, e.Log)
		}
	}
	if strings.Join(stdout, "") != "hello\npartial line\n" {
		t.Fatalf("stdout = %q", stdout)
	}
	if strings.Join(stderr, "") != "boom\n" {
		t.Fatalf("stderr = %q", stderr)
	}
}

func TestOpenWriterRequiresIdentity(t *testing.T) {
	if _, err := OpenWriter(t.TempDir(), "", "id"); err == nil {
		t.Fatal("expected error for missing namespace")
	}
}

func TestServeReadyErrorStopsBeforeStreaming(t *testing.T) {
	dir := t.TempDir()
	r := strings.NewReader("never read\n")
	err := Serve(dir, "ns", "id", r, strings.NewReader(""), func() error { return io.ErrClosedPipe })
	if err == nil {
		t.Fatal("expected ready error")
	}
	if r.Len() == 0 {
		t.Fatal("stdout was read even though ready failed")
	}
}
