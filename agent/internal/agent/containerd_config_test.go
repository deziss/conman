package agent

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"

	conmanruntime "conman-agent/internal/runtime"
)

// loadTestConfig sets the minimum env LoadConfig requires and loads it.
func loadTestConfig(t *testing.T) *Config {
	t.Helper()
	t.Setenv("CONMAN_SERVER_TOKEN", "test-token-not-a-default-value-0123456789")
	t.Setenv("SCRAPE_BIND_ADDRESS", "127.0.0.1")
	cfg, err := LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestContainerdNamespacesFromEnv(t *testing.T) {
	t.Setenv("RUNTIME_TYPE", "containerd")
	t.Setenv("CONTAINERD_NAMESPACES", "k8s.io, conman-test")
	t.Setenv("K8S_CONTAINER_OPS", "observe")
	t.Setenv("K8S_PROTECTED_NAMESPACES", "kube-system,monitoring")
	cfg := loadTestConfig(t)
	opts := containerdOptions(cfg)
	if !reflect.DeepEqual(opts.Namespaces, []string{"k8s.io", "conman-test"}) {
		t.Fatalf("namespaces = %v", opts.Namespaces)
	}
	if opts.K8sOps != "observe" || !reflect.DeepEqual(opts.ProtectedNamespaces, []string{"kube-system", "monitoring"}) {
		t.Fatalf("k8s policy = %q %v", opts.K8sOps, opts.ProtectedNamespaces)
	}
	// Unset env means the OS defaults. containerd's exec FIFOs do not exist on
	// Windows (cio uses named pipes), so the directory is empty there instead of
	// a path nothing would ever use. The literals are pinned rather than compared
	// against internal/paths, so a wrong default fails here.
	wantFIFO, wantLog := "/run/containerd/fifo", "/var/lib/conman-agent/logs"
	if runtime.GOOS == "windows" {
		// ProgramData is resolved when the defaults are initialised, so the
		// expectation reads the ambient value rather than injecting one.
		pd := os.Getenv("ProgramData")
		if pd == "" {
			pd = `C:\ProgramData`
		}
		wantFIFO = ""
		wantLog = filepath.Join(pd, "conman-agent", "logs")
	}
	if opts.FIFODir != wantFIFO || opts.LogDir != wantLog {
		t.Fatalf("dirs = %q %q, want %q %q", opts.FIFODir, opts.LogDir, wantFIFO, wantLog)
	}
}

func TestContainerdLegacyNamespaceHonored(t *testing.T) {
	t.Setenv("CONTAINERD_NAMESPACES", "")
	t.Setenv("CONTAINERD_NAMESPACE", "legacy")
	cfg := loadTestConfig(t)
	if opts := containerdOptions(cfg); !reflect.DeepEqual(opts.Namespaces, []string{"legacy"}) {
		t.Fatalf("legacy namespaces = %v", opts.Namespaces)
	}
}

func TestContainerdWildcardMeansDiscover(t *testing.T) {
	t.Setenv("CONTAINERD_NAMESPACES", "*")
	t.Setenv("CONTAINERD_NAMESPACE", "")
	cfg := loadTestConfig(t)
	opts := containerdOptions(cfg)
	if len(opts.Namespaces) != 0 {
		t.Fatalf("* must leave the list empty, got %v", opts.Namespaces)
	}
}

func TestWithNamespaceQueryPinsNamespace(t *testing.T) {
	var got string
	h := withNamespaceQuery(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, _ = conmanruntime.NamespaceFromContext(r.Context())
	}))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/containers/inspect?id=x&ns=k8s.io", nil))
	if got != "k8s.io" {
		t.Fatalf("ns = %q", got)
	}
	got = "unset"
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/containers/inspect?id=x", nil))
	if _, ok := conmanruntime.NamespaceFromContext(httptest.NewRequest(http.MethodGet, "/", nil).Context()); ok {
		t.Fatal("background context should not carry a namespace")
	}
}

func TestAmbiguousContainerIsConflict(t *testing.T) {
	a := &Agent{}
	rec := httptest.NewRecorder()
	err := fmt.Errorf("%w: abc is in default, k8s.io", conmanruntime.ErrAmbiguousContainer)
	a.writeRuntimeError(rec, httptest.NewRequest(http.MethodGet, "/", nil), "", err, http.StatusInternalServerError)
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409", rec.Code)
	}
}
