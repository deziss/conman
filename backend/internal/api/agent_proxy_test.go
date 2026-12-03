package api

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"conman-backend/internal/config"
	"conman-backend/internal/models"

	"github.com/go-chi/chi/v5"
)

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (fn roundTripperFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return fn(req)
}

func TestAgentProxyStackConfigAndCredentialIsolation(t *testing.T) {
	oldConfig := config.AppConfig
	config.AppConfig = &config.Config{
		AgentToken:           "strong-agent-psk-0123456789abcdef",
		AgentScrapeAllowlist: "agent.example.test",
	}
	defer func() { config.AppConfig = oldConfig }()

	var receivedPath string
	var receivedMethod string
	var receivedBody string
	var receivedHeaders http.Header

	client := &http.Client{Transport: roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		receivedMethod = r.Method
		receivedPath = r.URL.RequestURI()
		receivedHeaders = r.Header.Clone()
		bodyBytes, _ := io.ReadAll(r.Body)
		receivedBody = string(bodyBytes)
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"success":true}`)),
			Request:    r,
		}, nil
	})}

	handler := &AgentHandler{
		agents: map[string]*AgentState{
			"agent-1": {
				ID:        "agent-1",
				Name:      "test-agent",
				ScrapeURL: "https://agent.example.test:5073",
			},
		},
		proxyHTTPClient: client,
	}

	r := chi.NewRouter()
	r.Get("/agents/{id}/stacks/{stackName}/config", handler.ProxyGetStackConfig)
	r.Post("/agents/{id}/stacks/{stackName}/config", handler.ProxyUpdateStackConfig)
	r.Post("/agents/{id}/containers/{containerId}/adopt-stack", handler.ProxyAdoptContainerToStack)

	t.Run("ProxyGetStackConfig strips dashboard credentials", func(t *testing.T) {
		req := httptest.NewRequest("GET", "/agents/agent-1/stacks/my-web/config?token=dashboard-jwt&page=3", nil)
		req.Header.Set("Authorization", "Bearer dashboard-jwt")
		req.Header.Set("X-Master-Key", "dashboard-master-key")
		req.Header.Set("X-API-Key", "dashboard-api-key")
		req.Header.Set("X-Agent-Token", "attacker-controlled-token")
		req.Header.Set("Accept", "application/json")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200 OK, got %d: %s", rec.Code, rec.Body.String())
		}
		if receivedMethod != http.MethodGet {
			t.Errorf("method = %s, want GET", receivedMethod)
		}
		if receivedPath != "/api/stacks/config?name=my-web&page=3" {
			t.Errorf("path = %s, want credentials-stripped query", receivedPath)
		}
		for _, header := range []string{"Authorization", "X-Master-Key", "X-API-Key"} {
			if got := receivedHeaders.Get(header); got != "" {
				t.Errorf("forwarded dashboard header %s=%q", header, got)
			}
		}
		if got := receivedHeaders.Get("X-Agent-Token"); got != config.AppConfig.AgentToken {
			t.Errorf("X-Agent-Token = %q, want configured agent PSK", got)
		}
		if got := receivedHeaders.Get("Accept"); got != "application/json" {
			t.Errorf("safe Accept header = %q, want application/json", got)
		}
	})

	t.Run("ProxyUpdateStackConfig preserves request body", func(t *testing.T) {
		payload := `{"name":"my-web","compose_content":"services:\n  web:\n    image: nginx\n","env_content":"PORT=80\n"}`
		req := httptest.NewRequest("POST", "/agents/agent-1/stacks/my-web/config", strings.NewReader(payload))
		ctx := context.WithValue(req.Context(), models.UserContextKey, &models.User{Email: "admin@example.com"})
		req = req.WithContext(ctx)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200 OK, got %d: %s", rec.Code, rec.Body.String())
		}
		if receivedMethod != http.MethodPost || receivedPath != "/api/stacks/config" {
			t.Errorf("upstream request = %s %s, want POST /api/stacks/config", receivedMethod, receivedPath)
		}
		if !strings.Contains(receivedBody, "image: nginx") || !strings.Contains(receivedBody, "PORT=80") {
			t.Errorf("upstream body did not preserve config input: %s", receivedBody)
		}
	})

	t.Run("ProxyAdoptContainerToStack preserves route mapping", func(t *testing.T) {
		payload := `{"container_id":"c123","stack_name":"c123-stack"}`
		req := httptest.NewRequest("POST", "/agents/agent-1/containers/c123/adopt-stack", strings.NewReader(payload))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200 OK, got %d: %s", rec.Code, rec.Body.String())
		}
		if receivedMethod != http.MethodPost || receivedPath != "/api/containers/adopt-stack" {
			t.Errorf("upstream request = %s %s, want POST /api/containers/adopt-stack", receivedMethod, receivedPath)
		}
	})
}
