package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"conman-backend/internal/buildinfo"
	"conman-backend/internal/config"
	"conman-backend/pkg/protocol"
)

// registerAgent posts a registration exactly as an agent does, so the test
// covers the real handler rather than the fields we hope it sets.
func registerAgent(t *testing.T, h *AgentHandler, reg protocol.AgentRegistration) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(reg)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/agents/register", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	h.Register(rec, req)
	return rec
}

func TestRegisterPersistsAgentVersion(t *testing.T) {
	// Registration has always carried the agent's build version, and until it
	// was stored there was no way to answer "which hosts are still on 1.4.0"
	// without SSH-ing into each one.
	prev := config.AppConfig
	config.AppConfig = &config.Config{AgentToken: "a-strong-agent-token-at-least-32-chars"}
	t.Cleanup(func() { config.AppConfig = prev })

	h, db := newPersistTestHandler(t)

	rec := registerAgent(t, h, protocol.AgentRegistration{
		AgentID:     "host-a",
		AgentName:   "host-a",
		Version:     "1.5.0",
		Mode:        "push",
		RuntimeType: "docker",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("register status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}

	if got := loadAgent(t, db, "host-a").AgentVersion; got != "1.5.0" {
		t.Errorf("stored AgentVersion = %q, want 1.5.0", got)
	}

	// Re-registering after an upgrade must update it, not leave the old build
	// on record forever.
	rec = registerAgent(t, h, protocol.AgentRegistration{
		AgentID:     "host-a",
		AgentName:   "host-a",
		Version:     "1.6.0",
		Mode:        "push",
		RuntimeType: "docker",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("re-register status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	if got := loadAgent(t, db, "host-a").AgentVersion; got != "1.6.0" {
		t.Errorf("AgentVersion after upgrade = %q, want 1.6.0", got)
	}
}

func TestRegisterReportsServerVersion(t *testing.T) {
	prev := config.AppConfig
	config.AppConfig = &config.Config{AgentToken: "a-strong-agent-token-at-least-32-chars"}
	t.Cleanup(func() { config.AppConfig = prev })

	h, _ := newPersistTestHandler(t)
	rec := registerAgent(t, h, protocol.AgentRegistration{
		AgentID:   "host-b",
		AgentName: "host-b",
		Version:   "1.5.0",
		Mode:      "push",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("register status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}

	var resp protocol.AgentRegistrationResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	// The version is informational (the agent does not act on it), but an empty
	// value would mean an agent has no way to notice a server/agent skew.
	if resp.ServerVersion == "" {
		t.Errorf("server_version = %q, want the build version %q", resp.ServerVersion, buildinfo.Version)
	}
}
