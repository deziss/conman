package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	conmanruntime "conman-agent/internal/runtime"
	"conman-agent/pkg/protocol"
)

// scaleRuntime reports compose.scale as supported; everything else is inherited
// from unsupportedRuntime.
type scaleRuntime struct {
	unsupportedRuntime
}

func (scaleRuntime) Capabilities(context.Context) map[string]protocol.Capability {
	return map[string]protocol.Capability{protocol.CapComposeScale: {Supported: true, Via: "cli"}}
}

// recordingScale records Scale calls and can be told to fail.
type recordingScale struct {
	unsupportedCompose
	calls []string
	err   error
}

func (r *recordingScale) Scale(_ context.Context, _ conmanruntime.ComposeProject, service string, replicas int) ([]byte, error) {
	r.calls = append(r.calls, fmt.Sprintf("%s=%d", service, replicas))
	return []byte("scaled"), r.err
}

func postScale(t *testing.T, a *Agent, query, body string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/stacks/scale?name="+query, strings.NewReader(body))
	a.handleScaleStack(rec, req)
	return rec
}

func TestScaleStackSuccessReturnsServiceAndReplicas(t *testing.T) {
	a := newRouteTestAgent(t)
	a.runtime = scaleRuntime{}
	fake := &recordingScale{}
	a.compose = fake

	rec := postScale(t, a, "demo", `{"service":"app","replicas":3}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%q", rec.Code, rec.Body.String())
	}
	var got struct {
		Service  string `json:"service"`
		Replicas int    `json:"replicas"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Service != "app" || got.Replicas != 3 {
		t.Fatalf("body = %+v", got)
	}
	if len(fake.calls) != 1 || fake.calls[0] != "app=3" {
		t.Fatalf("Scale calls = %v", fake.calls)
	}
}

func TestScaleStackValidationIs400(t *testing.T) {
	a := newRouteTestAgent(t)
	a.runtime = scaleRuntime{}
	a.compose = &recordingScale{}
	cases := map[string]string{
		"not json":          `{"service":`,
		"flag-like service": `{"service":"-x","replicas":1}`,
		"missing replicas":  `{"service":"app"}`,
		"negative":          `{"service":"app","replicas":-1}`,
		"too many":          `{"service":"app","replicas":101}`,
	}
	for name, body := range cases {
		if rec := postScale(t, a, "demo", body); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status = %d, want 400", name, rec.Code)
		}
	}
}

func TestScaleStackRejectedByRunnerIs400(t *testing.T) {
	a := newRouteTestAgent(t)
	a.runtime = scaleRuntime{}
	a.compose = &recordingScale{err: fmt.Errorf("%w: service \"app\" publishes a fixed host port", conmanruntime.ErrScaleInvalid)}
	rec := postScale(t, a, "demo", `{"service":"app","replicas":2}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "fixed host port") {
		t.Fatalf("400 body should explain the rejection: %q", rec.Body.String())
	}
}

func TestScaleStackUnsupportedIs501WithCapability(t *testing.T) {
	a := newRouteTestAgent(t)
	a.compose = unsupportedCompose{}
	rec := postScale(t, a, "demo", `{"service":"app","replicas":2}`)
	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("status = %d, want 501", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), protocol.CapComposeScale) {
		t.Fatalf("501 body must name compose.scale: %q", rec.Body.String())
	}
}

func TestScaleStackUnknownStackIs404(t *testing.T) {
	a := newRouteTestAgent(t)
	a.runtime = scaleRuntime{}
	a.compose = &recordingScale{}
	if rec := postScale(t, a, "nope", `{"service":"app","replicas":1}`); rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

func TestScaleStackRequiresPOST(t *testing.T) {
	a := newRouteTestAgent(t)
	rec := httptest.NewRecorder()
	a.handleScaleStack(rec, httptest.NewRequest(http.MethodGet, "/api/stacks/scale?name=demo", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want 405", rec.Code)
	}
}

func TestHostTrivyScanArgs(t *testing.T) {
	got := hostTrivyScanArgs("nginx:1.25", false)
	want := []string{"image", "--format", "json", "--quiet", "nginx:1.25"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("args = %q", got)
	}
	off := hostTrivyScanArgs("nginx:1.25", true)
	if !contains(off, "--offline-scan") || !contains(off, "--skip-db-update") {
		t.Fatalf("offline flags missing: %q", off)
	}
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
