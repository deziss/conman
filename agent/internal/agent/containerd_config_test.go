package agent

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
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
	if opts.FIFODir != "/run/containerd/fifo" || opts.LogDir != "/var/lib/conman-agent/logs" {
		t.Fatalf("dirs = %q %q", opts.FIFODir, opts.LogDir)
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
