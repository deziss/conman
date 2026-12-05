package agent

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"conman-agent/internal/stack"
)

// fakeDockerOnPath installs a stand-in "docker" that records each argv element
// one per line, and returns the record file. The recorder has to carry the
// platform's executable suffix or Go's LookPath never finds it.
func fakeDockerOnPath(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	record := filepath.Join(dir, "argv.txt")

	var name, body string
	if runtime.GOOS == "windows" {
		// Redirect before the value: `echo %~1>>file` breaks on arguments ending
		// in a digit, and stack paths routinely do.
		name = "docker.bat"
		body = "@echo off\r\n:loop\r\nif \"%~1\"==\"\" goto end\r\n>>\"" + record + "\" echo %~1\r\nshift\r\ngoto loop\r\n:end\r\n"
	} else {
		name = "docker"
		body = "#!/bin/sh\nprintf '%s\\n' \"$@\" >> '" + record + "'\n"
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return record
}

func recordedDockerArgs(t *testing.T, record string) []string {
	t.Helper()
	b, err := os.ReadFile(record)
	if err != nil {
		t.Fatalf("the stand-in docker never ran, so this test would prove nothing: %v", err)
	}
	var out []string
	for _, line := range strings.Split(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n") {
		if line != "" {
			out = append(out, strings.TrimRight(line, " "))
		}
	}
	return out
}

// multiFileStack lays down an imported three-manifest stack: base plus two
// overrides recorded in the sidecar in a deliberately non-alphabetical order.
func multiFileStack(t *testing.T, name string) (string, *stack.Storage) {
	t.Helper()
	store := stack.NewStorage(t.TempDir())
	dir := store.GetStackDir(name)
	if _, err := store.WriteStackFiles(name, "services:\n  app:\n    image: alpine\n", "FOO=bar\n", "imported"); err != nil {
		t.Fatal(err)
	}
	extras := []string{"prod.override.yml", "a.override.yml"}
	for _, rel := range extras {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.WriteFile(p, []byte("services:\n  app:\n    restart: always\n"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := stack.WriteImportMeta(dir, stack.ImportMeta{ExtraComposeFiles: extras}); err != nil {
		t.Fatal(err)
	}
	return dir, store
}

// The lifecycle handlers deploy from the stack directory without naming a
// manifest, so an imported stack's overrides only reach the engine if each one
// builds the `-f` list from the sidecar. Getting `up` right and `restart` or
// `down` wrong would leave a stack running with its overrides on one path and
// without them on the next.
func TestStackLifecycleHandlersHonourRecordedOverrides(t *testing.T) {
	cases := []struct {
		name    string
		handler func(*Agent) http.HandlerFunc
		tail    []string
	}{
		{"up", func(a *Agent) http.HandlerFunc { return a.handleUpStack }, []string{"up", "-d"}},
		{"restart", func(a *Agent) http.HandlerFunc { return a.handleRestartStack }, []string{"restart"}},
		{"remove", func(a *Agent) http.HandlerFunc { return a.handleRemoveStack }, []string{"down"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			record := fakeDockerOnPath(t)
			dir, store := multiFileStack(t, "lifecycle")
			a := &Agent{stackStore: store}

			req := httptest.NewRequest(http.MethodPost, "/stacks/"+tc.name+"?name=lifecycle", nil)
			rec := httptest.NewRecorder()
			tc.handler(a)(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
			}

			argv := recordedDockerArgs(t, record)
			want := strings.Join([]string{
				"compose",
				"-f", filepath.Join(dir, "docker-compose.yml"),
				"-f", filepath.Join(dir, "prod.override.yml"),
				"-f", filepath.Join(dir, "a.override.yml"),
			}, "\x00")
			hay := strings.Join(argv, "\x00")
			if !strings.HasPrefix(hay, want) {
				t.Errorf("%s argv = %v, want the merge set first: %v", tc.name, argv, want)
			}
			if got := argv[len(argv)-len(tc.tail):]; strings.Join(got, " ") != strings.Join(tc.tail, " ") {
				t.Errorf("%s argv tail = %v, want %v", tc.name, got, tc.tail)
			}
		})
	}
}

// A plain stack has no sidecar; its argv must stay exactly as it was before
// overrides were ever considered.
func TestStackLifecycleHandlersUnchangedForSingleFileStack(t *testing.T) {
	record := fakeDockerOnPath(t)
	store := stack.NewStorage(t.TempDir())
	name := "solo"
	if _, err := store.WriteStackFiles(name, "services:\n  app:\n    image: alpine\n", "FOO=bar\n", "managed"); err != nil {
		t.Fatal(err)
	}
	a := &Agent{stackStore: store}

	rec := httptest.NewRecorder()
	a.handleUpStack(rec, httptest.NewRequest(http.MethodPost, "/stacks/up?name="+name, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}

	argv := recordedDockerArgs(t, record)
	want := []string{"compose", "up", "-d"}
	if strings.Join(argv, " ") != strings.Join(want, " ") {
		t.Errorf("argv changed for a single-file stack:\n got %v\nwant %v", argv, want)
	}
}

func TestComposeArgsPlacesFlagsBeforeSubcommand(t *testing.T) {
	set := stack.ComposeFileSet{Files: []string{"base.yml", "override.yml"}}
	got := composeArgs(set, "up", "-d")
	want := []string{"compose", "-f", "base.yml", "-f", "override.yml", "up", "-d"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("composeArgs = %v, want %v", got, want)
	}

	// compose rejects options after the subcommand, so the ordering is not
	// cosmetic: assert no -f appears after the subcommand token.
	for i, a := range got {
		if a == "-f" && i > 0 && got[i-1] == "up" {
			t.Errorf("-f placed after the subcommand: %v", got)
		}
	}
}
