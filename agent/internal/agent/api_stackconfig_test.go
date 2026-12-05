package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	conmanruntime "conman-agent/internal/runtime"
	"conman-agent/internal/stack"
	"conman-agent/pkg/protocol"
)

// labelRuntime returns containers whose compose labels point at a directory, so
// resolution can be tested without a Docker daemon. Embedding the interface
// means only ListContainers matters here; every other method would panic if a
// test ever reached it, which is the point.
type labelRuntime struct {
	conmanruntime.ContainerRuntime
	containers []protocol.Container
	err        error
	calls      int
}

func (r *labelRuntime) ListContainers(context.Context, bool) ([]protocol.Container, error) {
	r.calls++
	return r.containers, r.err
}

func composeLabels(project, workingDir, configFiles string) map[string]string {
	return map[string]string{
		"com.docker.compose.project":              project,
		"com.docker.compose.project.working_dir":  workingDir,
		"com.docker.compose.project.config_files": configFiles,
	}
}

func TestStackDirFromLabels(t *testing.T) {
	// A stack directory as Compose would have left it: compose file plus .env.
	proj := t.TempDir()
	if err := os.WriteFile(filepath.Join(proj, "compose.yaml"), []byte("services: {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	t.Run("recovers a stack that was never registered with Conman", func(t *testing.T) {
		a := &Agent{
			stackStore: stack.NewStorage(t.TempDir()),
			runtime: &labelRuntime{containers: []protocol.Container{
				{Labels: composeLabels("native", proj, filepath.Join(proj, "compose.yaml"))},
			}},
		}
		dir, readable := a.stackDirFromLabels(context.Background(), "native")
		if dir != proj || !readable {
			t.Errorf("stackDirFromLabels() = (%q, %v), want (%q, true)", dir, readable, proj)
		}
	})

	t.Run("ignores other projects", func(t *testing.T) {
		a := &Agent{
			stackStore: stack.NewStorage(t.TempDir()),
			runtime: &labelRuntime{containers: []protocol.Container{
				{Labels: composeLabels("other", proj, filepath.Join(proj, "compose.yaml"))},
			}},
		}
		dir, readable := a.stackDirFromLabels(context.Background(), "native")
		if dir != "" || readable {
			t.Errorf("stackDirFromLabels() = (%q, %v), want empty", dir, readable)
		}
	})

	t.Run("reports a host path it cannot read without claiming it is usable", func(t *testing.T) {
		// The engine reports paths as its own host spells them, so an agent in a
		// container commonly receives a real directory it has not been given.
		// The path is worth reporting (it tells the operator what to mount), but
		// it must never be treated as readable.
		hostPath := `C:\host\only\not\mounted`
		a := &Agent{
			stackStore: stack.NewStorage(t.TempDir()),
			runtime: &labelRuntime{containers: []protocol.Container{
				{Labels: composeLabels("native", hostPath, hostPath+`\compose.yaml`)},
			}},
		}
		dir, readable := a.stackDirFromLabels(context.Background(), "native")
		if readable {
			t.Errorf("stackDirFromLabels() reported %q as readable, but it is a host path", dir)
		}
		if dir != hostPath {
			t.Errorf("stackDirFromLabels() dir = %q, want the reported %q so the error can name it", dir, hostPath)
		}
	})

	t.Run("falls back to config_files when working_dir is absent", func(t *testing.T) {
		a := &Agent{
			stackStore: stack.NewStorage(t.TempDir()),
			runtime: &labelRuntime{containers: []protocol.Container{
				{Labels: map[string]string{
					"com.docker.compose.project":              "native",
					"com.docker.compose.project.config_files": filepath.Join(proj, "compose.yaml"),
				}},
			}},
		}
		dir, readable := a.stackDirFromLabels(context.Background(), "native")
		if dir != proj || !readable {
			t.Errorf("stackDirFromLabels() = (%q, %v), want (%q, true)", dir, readable, proj)
		}
	})

	t.Run("a runtime listing failure is not fatal", func(t *testing.T) {
		a := &Agent{
			stackStore: stack.NewStorage(t.TempDir()),
			runtime:    &labelRuntime{err: http.ErrServerClosed},
		}
		dir, readable := a.stackDirFromLabels(context.Background(), "native")
		if dir != "" || readable {
			t.Errorf("stackDirFromLabels() = (%q, %v), want empty", dir, readable)
		}
	})

	t.Run("no runtime does not panic", func(t *testing.T) {
		a := &Agent{stackStore: stack.NewStorage(t.TempDir())}
		dir, readable := a.stackDirFromLabels(context.Background(), "native")
		if dir != "" || readable {
			t.Errorf("stackDirFromLabels() = (%q, %v), want empty", dir, readable)
		}
	})
}

func TestResolveStackDirUsesLabelsOnlyWhenUsable(t *testing.T) {
	proj := t.TempDir()

	t.Run("resolves an unregistered stack through the runtime", func(t *testing.T) {
		runtime := &labelRuntime{containers: []protocol.Container{
			{Labels: composeLabels("native", proj, filepath.Join(proj, "compose.yaml"))},
		}}
		a := &Agent{stackStore: stack.NewStorage(t.TempDir()), runtime: runtime}
		if got := a.resolveStackDir("native"); got != proj {
			t.Errorf("resolveStackDir() = %q, want %q", got, proj)
		}
	})

	t.Run("an unreadable label path never escapes resolveStackDir", func(t *testing.T) {
		a := &Agent{
			stackStore: stack.NewStorage(t.TempDir()),
			runtime: &labelRuntime{containers: []protocol.Container{
				{Labels: composeLabels("native", `C:\host\not\mounted`, `C:\host\not\mounted\compose.yaml`)},
			}},
		}
		// Callers only guard against "", so returning a path they cannot use
		// would send them off to read and write files that are not there.
		if got := a.resolveStackDir("native"); got != "" {
			t.Errorf("resolveStackDir() = %q, want empty", got)
		}
	})
}

func TestResolveStackDirPrefersRegisteredPath(t *testing.T) {
	registered := t.TempDir()
	labelled := t.TempDir()

	base := t.TempDir()
	store := stack.NewStorage(base)
	if err := stack.SaveRegistry(base, map[string]string{"demo": registered}); err != nil {
		t.Fatal(err)
	}

	runtime := &labelRuntime{containers: []protocol.Container{
		{Labels: composeLabels("demo", labelled, filepath.Join(labelled, "compose.yaml"))},
	}}
	a := &Agent{stackStore: store, runtime: runtime}

	if got := a.resolveStackDir("demo"); got != registered {
		t.Errorf("resolveStackDir() = %q, want the registered %q", got, registered)
	}
	if runtime.calls != 0 {
		t.Errorf("label lookup ran %d time(s) even though the registry resolved the stack", runtime.calls)
	}
}

func TestStackDirForConfig(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"unix path", "/opt/stacks/web/docker-compose.yml", "/opt/stacks/web"},
		// Compose spells paths the way its own host does, so a Windows engine
		// reports backslashes; splitting only on "/" returned the file itself.
		{"windows path", `C:\anshu\learn\conman\docker-compose.simple.yml`, `C:\anshu\learn\conman`},
		{"first of several", "/opt/web/docker-compose.yml,/opt/web/override.yml", "/opt/web"},
		{"trailing separator", "/opt/web/", "/opt/web"},
		{"empty", "", ""},
		{"whitespace only", "   ", ""},
		{"bare name with no directory", "docker-compose.yml", "docker-compose.yml"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := stackDirForConfig(tt.in); got != tt.want {
				t.Errorf("stackDirForConfig(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

// TestHandleStackConfigReadsNativeStack is the regression test for the
// dashboard's "Could not load stack configuration" toast: a stack started with
// plain `docker compose up` is in neither managed storage nor the registry, so
// the endpoint used to 404 even though the engine knows where the files are.
func TestHandleStackConfigReadsNativeStack(t *testing.T) {
	proj := t.TempDir()
	const compose = "services:\n  web:\n    image: nginx\n"
	const env = "WEB_PORT=8080\n"
	if err := os.WriteFile(filepath.Join(proj, "compose.yaml"), []byte(compose), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(proj, ".env"), []byte(env), 0o644); err != nil {
		t.Fatal(err)
	}

	a := &Agent{
		stackStore: stack.NewStorage(t.TempDir()),
		runtime: &labelRuntime{containers: []protocol.Container{
			{Labels: composeLabels("native", proj, filepath.Join(proj, "compose.yaml"))},
		}},
	}

	req := httptest.NewRequest(http.MethodGet, "/api/stacks/config?name=native", nil)
	rec := httptest.NewRecorder()
	a.handleStackConfig(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}

	var got struct {
		Name           string `json:"name"`
		ComposeContent string `json:"compose_content"`
		EnvContent     string `json:"env_content"`
		Directory      string `json:"directory"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	if got.ComposeContent != compose {
		t.Errorf("compose_content = %q, want %q", got.ComposeContent, compose)
	}
	if got.EnvContent != env {
		t.Errorf("env_content = %q, want %q", got.EnvContent, env)
	}
	if got.Directory != proj {
		t.Errorf("directory = %q, want %q", got.Directory, proj)
	}
}

func TestMapStackPath(t *testing.T) {
	tests := []struct {
		name string
		spec string
		path string
		want string
	}{
		{"no mapping configured", "", `/srv/proj`, ``},
		{"exact prefix", `/host=/mnt/host`, `/srv/proj`, ``},
		{"child path", `/srv=/mnt/srv`, `/srv/proj/web`, filepath.Join("/mnt/srv", "proj", "web")},
		{"the prefix itself", `/srv/proj=/mnt/proj`, `/srv/proj`, `/mnt/proj`},
		{"trailing slash on either side", `/srv/proj/=/mnt/proj`, `/srv/proj/`, `/mnt/proj`},
		{"boundary must be a directory", `/sr=/mnt/x`, `/srv/proj`, ``},
		{"longest prefix wins", `/srv=/a;/srv/proj=/b`, `/srv/proj/web`, filepath.Join("/b", "web")},
		{"windows engine path against POSIX mapping", `C:\projects=/stacks`, `C:\projects\web`, filepath.Join("/stacks", "web")},
		{"drive letter case differs", `c:/projects=/stacks`, `C:\projects\web`, filepath.Join("/stacks", "web")},
		{"posix engine path against windows mapping", `/stacks=C:\stacks`, `/stacks/web`, filepath.Join(`C:\stacks`, "web")},
		{"separator style differs on both sides", `C:\projects=/stacks`, `C:/projects/web`, filepath.Join("/stacks", "web")},
		{"semicolon separated", `/a=/x;/b=/y`, `/b/one`, filepath.Join("/y", "one")},
		{"malformed entries are ignored", `nonsense,/srv=/mnt`, `/srv/proj`, filepath.Join("/mnt", "proj")},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("CONMAN_STACK_PATH_MAPS", tc.spec)
			if got := mapStackPath(tc.path); got != tc.want {
				t.Errorf("mapStackPath(%q) = %q, want %q", tc.path, got, tc.want)
			}
		})
	}
}

func TestStackFromLabelsUsesPathMap(t *testing.T) {
	// The usual containerised-agent shape: the engine reports host paths, the
	// operator bind-mounted the same directory somewhere else inside the agent.
	// `host` is only ever a string the engine reports — it must not exist here,
	// otherwise resolution succeeds without consulting the mapping at all.
	host := filepath.Join(t.TempDir(), "host-project")
	agent := t.TempDir()
	manifest := filepath.Join(host, "docker-compose.simple.yml")
	if err := os.WriteFile(filepath.Join(agent, "docker-compose.simple.yml"), []byte("services: {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CONMAN_STACK_PATH_MAPS", host+"="+agent)

	a := &Agent{
		stackStore: stack.NewStorage(t.TempDir()),
		runtime: &labelRuntime{containers: []protocol.Container{
			{Labels: composeLabels("native", host, manifest)},
		}},
	}

	dir, file, readable := a.stackFromLabels(context.Background(), "native")
	if !readable {
		t.Fatalf("stackFromLabels() not readable despite the mapping")
	}
	if dir != agent {
		t.Errorf("dir = %q, want the mapped %q", dir, agent)
	}
	// The engine named a manifest no candidate list would guess; the mapping has
	// to carry that name across rather than falling back to compose.yaml.
	if file != filepath.Join(agent, "docker-compose.simple.yml") {
		t.Errorf("file = %q, want the mapped manifest", file)
	}
}

func TestStackFromLabelsPrefersEngineFile(t *testing.T) {
	proj := t.TempDir()
	named := filepath.Join(proj, "docker-compose.prod.yml")
	if err := os.WriteFile(named, []byte("services: {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// A decoy with a name the candidate list would find first.
	if err := os.WriteFile(filepath.Join(proj, "compose.yaml"), []byte("stale: true\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	a := &Agent{
		stackStore: stack.NewStorage(t.TempDir()),
		runtime: &labelRuntime{containers: []protocol.Container{
			{Labels: composeLabels("native", proj, named)},
		}},
	}
	_, file, readable := a.stackFromLabels(context.Background(), "native")
	if !readable {
		t.Fatal("want readable")
	}
	if file != named {
		t.Errorf("file = %q, want the manifest Compose actually used (%q)", file, named)
	}
}

func TestHandleStackConfigReadsManifestNamedByTheEngine(t *testing.T) {
	// A project may use any manifest name; only the label knows which one was
	// started, so a candidate list alone cannot find it.
	proj := t.TempDir()
	named := filepath.Join(proj, "docker-compose.simple.yml")
	if err := os.WriteFile(named, []byte("services:\n  web:\n    image: nginx\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	a := &Agent{
		stackStore: stack.NewStorage(t.TempDir()),
		runtime: &labelRuntime{containers: []protocol.Container{
			{Labels: composeLabels("conman", proj, named)},
		}},
	}
	req := httptest.NewRequest(http.MethodGet, "/api/stacks/config?name=conman", nil)
	rec := httptest.NewRecorder()
	a.handleStackConfig(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Compose string `json:"compose_content"`
		Dir     string `json:"directory"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(body.Compose, "image: nginx") {
		t.Errorf("compose_content = %q, want the contents of the manifest Compose used", body.Compose)
	}
	if body.Dir != proj {
		t.Errorf("directory = %q, want %q", body.Dir, proj)
	}
}

func TestHandleStackConfigReadsMappedHostPath(t *testing.T) {
	// Reproduces the deployment that prompted this: the engine reports a host
	// directory, the operator bind-mounted it elsewhere in the agent container.
	// `host` must not exist here, or the agent would resolve it without the map.
	host := filepath.Join(t.TempDir(), "host-project")
	agent := t.TempDir()
	if err := os.WriteFile(filepath.Join(agent, "compose.yaml"), []byte("services:\n  api:\n    image: ghcr.io/x/y\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CONMAN_STACK_PATH_MAPS", host+"="+agent)

	a := &Agent{
		stackStore: stack.NewStorage(t.TempDir()),
		runtime: &labelRuntime{containers: []protocol.Container{
			{Labels: composeLabels("web", host, filepath.Join(host, "compose.yaml"))},
		}},
	}
	req := httptest.NewRequest(http.MethodGet, "/api/stacks/config?name=web", nil)
	rec := httptest.NewRecorder()
	a.handleStackConfig(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "ghcr.io/x/y") {
		t.Errorf("body = %q, want the mapped manifest's contents", rec.Body.String())
	}
}

func TestHandleStackConfigUnknownStackStill404(t *testing.T) {
	a := &Agent{
		stackStore: stack.NewStorage(t.TempDir()),
		runtime:    &labelRuntime{},
	}
	req := httptest.NewRequest(http.MethodGet, "/api/stacks/config?name=absent", nil)
	rec := httptest.NewRecorder()
	a.handleStackConfig(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Errorf("status = %d, want 404; body = %s", rec.Code, rec.Body.String())
	}
}

// The containerised-agent case: the engine can see the stack's files, the agent
// cannot. "Not found" sends the operator hunting for a deleted stack when the
// actual fix is a mount.
func TestHandleStackConfigNamesUnreachableHostPath(t *testing.T) {
	// A path under the temp dir that is guaranteed not to exist, so the test
	// cannot pass by accident on a machine where the sample path happens to be.
	hostPath := filepath.Join(t.TempDir(), "stacks", "web")
	a := &Agent{
		stackStore: stack.NewStorage(t.TempDir()),
		runtime: &labelRuntime{containers: []protocol.Container{
			{Labels: composeLabels("native", hostPath, filepath.Join(hostPath, "compose.yaml"))},
		}},
	}
	req := httptest.NewRequest(http.MethodGet, "/api/stacks/config?name=native", nil)
	rec := httptest.NewRecorder()
	a.handleStackConfig(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404; body = %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, hostPath) {
		t.Errorf("body = %q, want it to name the directory the agent cannot read", body)
	}
	if !strings.Contains(body, "Mount") {
		t.Errorf("body = %q, want it to tell the operator to mount that directory", body)
	}
}
