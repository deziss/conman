package agent

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"conman-agent/internal/engine"
)

// containerdTestAgent builds an agent with just enough state for the containerd
// endpoints, which touch no runtime.
func containerdTestAgent() *Agent {
	return &Agent{cfg: &Config{ServerToken: testServerToken}}
}

// doContainerdRequest drives a request through the full scrape handler, so the
// agent token gate is exercised too.
func doContainerdRequest(t *testing.T, method, path string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, nil)
	req.Header.Set("X-Agent-Token", testServerToken)
	rec := httptest.NewRecorder()
	containerdTestAgent().scrapeHandler().ServeHTTP(rec, req)
	return rec
}

func TestContainerdStatusShape(t *testing.T) {
	rec := doContainerdRequest(t, http.MethodGet, "/api/system/containerd/status")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %q)", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", ct)
	}
	var body containerdStatusResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("body is not JSON: %v (%s)", err, rec.Body.String())
	}
	if body.Version == "" {
		t.Error("version must name the pinned release")
	}
	if body.GOOS == "" || body.GOARCH == "" {
		t.Errorf("goos/goarch = %q/%q", body.GOOS, body.GOARCH)
	}
	if body.OverrideEnv == "" {
		t.Error("the override env var name must be published so an operator can force the verdict")
	}
	if body.RuntimeStatus.CanInstall && !body.RuntimeStatus.BaseMetal {
		t.Error("can_install must never be true when base_metal is false")
	}
	if !body.RuntimeStatus.CanInstall && body.RuntimeStatus.Reason == "" {
		t.Error("a refusal must carry a reason")
	}
	if body.RuntimeStatus.ContainerdFound != (body.Endpoint != "") {
		t.Errorf("containerd_found = %v but endpoint = %q", body.RuntimeStatus.ContainerdFound, body.Endpoint)
	}
	// The engine knob must be published even when no engine applies, so a host
	// that shows engine="" still tells the operator which variable decides it.
	if body.EngineEnv != engine.EngineEnv {
		t.Errorf("engine_env = %q, want %q", body.EngineEnv, engine.EngineEnv)
	}
	// On Windows nothing can be installed, and that has to be *said*: an empty
	// engine field with no note reads as a bug rather than as a platform limit.
	if runtime.GOOS == "windows" && body.Engine == "" && body.EngineNote == "" {
		t.Error("windows must explain why no engine applies, not report a blank")
	}
}

// withEngineRecord points the agent at a throwaway engine marker for the
// duration of fn. The real path is the agent's state directory, which the tests
// neither own nor should write.
func withEngineRecord(t *testing.T, path string) {
	t.Helper()
	prev := engineRecordPath
	engineRecordPath = path
	t.Cleanup(func() { engineRecordPath = prev })
}

// TestRuntimeInstallStatusReflectsRecord proves the published host info reports
// the engine, not just containerd. The distinction is the point: a host can
// serve a containerd socket and still have nothing able to exec a container.
func TestRuntimeInstallStatusReflectsRecord(t *testing.T) {
	dir := t.TempDir()
	rec := filepath.Join(dir, "oci-engine.json")
	withEngineRecord(t, rec)

	if got := runtimeInstallStatus(); got.OciEngine != "" {
		t.Errorf("OciEngine = %q with no record written; the agent must claim nothing it did not install", got.OciEngine)
	}

	bin := filepath.Join(dir, "crun")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := engine.WriteRecord(rec, engine.Record{Name: "crun", Version: engine.CrunVersion, Path: bin}); err != nil {
		t.Fatal(err)
	}
	if got := runtimeInstallStatus(); got.OciEngine != "crun" {
		t.Errorf("OciEngine = %q, want crun", got.OciEngine)
	}

	// A corrupt marker must not publish a half-truth or break host info.
	if err := os.WriteFile(rec, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := runtimeInstallStatus(); got.OciEngine != "" {
		t.Errorf("OciEngine = %q for an unreadable record, want empty", got.OciEngine)
	}
}

// TestContainerdStatusEndpointReportsRecordedEngine: the status endpoint is what
// the UI renders on a host, so it has to read the same marker host info reads.
// Two sources for one fact is how a UI ends up advertising an engine the agent
// is not actually naming.
func TestContainerdStatusEndpointReportsRecordedEngine(t *testing.T) {
	dir := t.TempDir()
	rec := filepath.Join(dir, "oci-engine.json")
	bin := filepath.Join(dir, "crun")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := engine.WriteRecord(rec, engine.Record{Name: "crun", Version: engine.CrunVersion, Path: bin}); err != nil {
		t.Fatal(err)
	}
	withEngineRecord(t, rec)

	resp := doContainerdRequest(t, http.MethodGet, "/api/system/containerd/status")
	if resp.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %q)", resp.Code, resp.Body.String())
	}
	var body containerdStatusResponse
	if err := json.Unmarshal(resp.Body.Bytes(), &body); err != nil {
		t.Fatalf("body is not JSON: %v (%s)", err, resp.Body.String())
	}
	if body.RuntimeStatus.OciEngine != "crun" {
		t.Errorf("status endpoint oci_engine = %q, want crun", body.RuntimeStatus.OciEngine)
	}
	if got := runtimeInstallStatus(); got.OciEngine != body.RuntimeStatus.OciEngine {
		t.Errorf("host info oci_engine = %q but status endpoint says %q", got.OciEngine, body.RuntimeStatus.OciEngine)
	}
	if body.EngineEnv != engine.EngineEnv {
		t.Errorf("engine_env = %q, want %q", body.EngineEnv, engine.EngineEnv)
	}
}

// TestContainerdStatusRequiresToken pins that the new routes sit behind the same
// agent token gate as every other /api path.
func TestContainerdStatusRequiresToken(t *testing.T) {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/system/containerd/status", nil)
	containerdTestAgent().scrapeHandler().ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401 without a token", rec.Code)
	}
}

func TestContainerdStatusRejectsPost(t *testing.T) {
	rec := doContainerdRequest(t, http.MethodPost, "/api/system/containerd/status")
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("status = %d, want 405", rec.Code)
	}
}

// TestContainerdSetupDisabledByDefault is the most important security property:
// with the opt-in unset, POST must refuse, must not stream a plan, and must not
// run anything.
func TestContainerdSetupDisabledByDefault(t *testing.T) {
	t.Setenv("CONMAN_CONTAINERD_BOOTSTRAP", "")
	rec := doContainerdRequest(t, http.MethodPost, "/api/system/containerd/setup")

	if rec.Code == http.StatusOK {
		t.Fatalf("setup ran with the bootstrap disabled; body=%q", rec.Body.String())
	}
	if rec.Code != http.StatusForbidden && rec.Code != http.StatusConflict {
		t.Errorf("status = %d, want 403/409 (body %q)", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", ct)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("body not JSON: %v (%s)", err, rec.Body.String())
	}
	errMsg, _ := body["error"].(string)
	if !strings.Contains(errMsg, "CONMAN_CONTAINERD_BOOTSTRAP") {
		t.Errorf("error = %q, want it to name the opt-in", errMsg)
	}
}

// TestContainerdSetupGateRefusesNonMetal proves the base-metal gate runs in
// front of the stream: an override declaring "not metal" must refuse even with
// the bootstrap enabled.
func TestContainerdSetupGateRefusesNonMetal(t *testing.T) {
	t.Setenv("CONMAN_CONTAINERD_BOOTSTRAP", "true")
	t.Setenv("CONMAN_BASE_IS_METAL", "false")
	rec := doContainerdRequest(t, http.MethodPost, "/api/system/containerd/setup")
	if rec.Code == http.StatusOK {
		t.Fatalf("setup ran on a host declared non-metal; body=%q", rec.Body.String())
	}
	// Either the container verdict or an already-installed containerd explains it;
	// what must never happen is a 200 progress stream.
	if !strings.Contains(rec.Body.String(), "container") {
		t.Errorf("body = %q, want it to explain the container verdict", rec.Body.String())
	}
}

// TestContainerdSetupUnknownFailsClosed covers the Windows case: an unknown
// verdict must never produce a 200 progress stream.
func TestContainerdSetupUnknownFailsClosed(t *testing.T) {
	t.Setenv("CONMAN_CONTAINERD_BOOTSTRAP", "true")
	t.Setenv("CONMAN_BASE_IS_METAL", "maybe") // unparseable => unknown
	rec := doContainerdRequest(t, http.MethodPost, "/api/system/containerd/setup")
	if rec.Code == http.StatusOK {
		t.Fatalf("setup streamed with an unknown verdict; body=%q", rec.Body.String())
	}
	if rec.Code != http.StatusForbidden {
		t.Errorf("status = %d, want 403 (body %q)", rec.Code, rec.Body.String())
	}
}

// TestProgressEventIsOneJSONLinePerObject pins the NDJSON contract the backend
// proxy and the UI both depend on.
func TestProgressEventIsOneJSONLinePerObject(t *testing.T) {
	rec := httptest.NewRecorder()
	writeProgress(rec, progressEvent{Stage: "download", Status: "start", Message: "Downloading"})
	writeProgress(rec, progressEvent{Stage: "verify", Status: "done", Message: "Checksum ok"})

	body := rec.Body.String()
	lines := strings.Split(strings.TrimRight(body, "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("got %d lines, want 2: %q", len(lines), body)
	}
	for i, ln := range lines {
		var ev progressEvent
		if err := json.Unmarshal([]byte(ln), &ev); err != nil {
			t.Fatalf("line %d is not a JSON object: %v (%q)", i, err, ln)
		}
		if ev.Stage == "" || ev.Status == "" {
			t.Errorf("line %d missing stage/status: %+v", i, ev)
		}
	}
}
