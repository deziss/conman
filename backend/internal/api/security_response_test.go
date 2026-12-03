package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"conman-backend/internal/models"
	"conman-backend/internal/service"

	"github.com/glebarez/sqlite"
	"github.com/go-chi/chi/v5"
	"gorm.io/gorm"
)

func securityResponseTestDB(t *testing.T, modelsToMigrate ...interface{}) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	sqlDB.SetMaxOpenConns(1)
	if err := db.AutoMigrate(modelsToMigrate...); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestEnvironmentResponsesOmitAuthTokenButAcceptInput(t *testing.T) {
	db := securityResponseTestDB(t, &models.Environment{})
	handler := NewEnvironmentHandler(db)
	const secret = "env-auth-token-canary"

	req := httptest.NewRequest(http.MethodPost, "/environments", strings.NewReader(
		`{"name":"prod","api_url":"https://api.example.test","auth_token":"`+secret+`"}`,
	))
	rec := httptest.NewRecorder()
	handler.CreateEnvironment(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("CreateEnvironment status = %d, want 201: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), secret) {
		t.Fatalf("create response leaked auth token: %s", rec.Body.String())
	}
	var created models.Environment
	if err := db.Where("name = ?", "prod").First(&created).Error; err != nil {
		t.Fatal(err)
	}
	if created.AuthToken != secret {
		t.Fatal("JSON request decoding did not persist auth_token input")
	}

	rec = httptest.NewRecorder()
	handler.ListEnvironments(rec, httptest.NewRequest(http.MethodGet, "/environments", nil))
	if strings.Contains(rec.Body.String(), secret) || !strings.Contains(rec.Body.String(), `"auth_token_configured":true`) {
		t.Fatalf("list response should redact token and retain configured status: %s", rec.Body.String())
	}
}

func TestAlertChannelResponsesRedactSecretsAndUpdatePreservesRedactedValues(t *testing.T) {
	db := securityResponseTestDB(t, &models.AlertChannel{})
	handler := NewAlertHandler(db)
	const token = "alert-api-token-canary"
	const hookURL = "https://hooks.example.test/path?token=hook-url-canary"
	const privateKey = "private-key-canary"
	const cookie = "session-cookie-canary"

	req := httptest.NewRequest(http.MethodPost, "/alerts/channels", strings.NewReader(
		`{"name":"prod","type":"webhook","config":{"url":"`+hookURL+`","api_key":"`+token+`","private_key":"`+privateKey+`","headers":{"Cookie":"`+cookie+`","X-Request-ID":"request-1"},"channel":"ops"}}`,
	))
	rec := httptest.NewRecorder()
	handler.CreateChannel(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("CreateChannel status = %d, want 201: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), token) || strings.Contains(rec.Body.String(), "hook-url-canary") ||
		strings.Contains(rec.Body.String(), privateKey) || strings.Contains(rec.Body.String(), cookie) {
		t.Fatalf("create response leaked channel credentials: %s", rec.Body.String())
	}

	var channel models.AlertChannel
	if err := db.Where("name = ?", "prod").First(&channel).Error; err != nil {
		t.Fatal(err)
	}
	var stored map[string]interface{}
	if err := json.Unmarshal(channel.Config, &stored); err != nil {
		t.Fatal(err)
	}
	if stored["api_key"] != token || stored["url"] != hookURL || stored["private_key"] != privateKey {
		t.Fatalf("secret-bearing request config was not stored: %#v", stored)
	}

	// Simulate a client editing a returned redacted config. The sentinel must
	// preserve old secrets instead of replacing them with the display marker.
	router := chi.NewRouter()
	router.Put("/alerts/channels/{id}", handler.UpdateChannel)
	update := httptest.NewRequest(http.MethodPut, "/alerts/channels/"+strconv.Itoa(int(channel.ID)),
		strings.NewReader(`{"config":{"url":"<redacted>","api_key":"<redacted>","private_key":"<redacted>","headers":{"Cookie":"<redacted>","X-Request-ID":"request-2"},"channel":"ops-updated"}}`))
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, update)
	if rec.Code != http.StatusOK {
		t.Fatalf("UpdateChannel status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), token) || strings.Contains(rec.Body.String(), "hook-url-canary") ||
		strings.Contains(rec.Body.String(), privateKey) || strings.Contains(rec.Body.String(), cookie) {
		t.Fatalf("update response leaked channel credentials: %s", rec.Body.String())
	}
	if err := db.First(&channel, channel.ID).Error; err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(channel.Config, &stored); err != nil {
		t.Fatal(err)
	}
	headers, ok := stored["headers"].(map[string]interface{})
	if stored["api_key"] != token || stored["url"] != hookURL || stored["private_key"] != privateKey ||
		!ok || headers["Cookie"] != cookie || headers["X-Request-ID"] != "request-2" || stored["channel"] != "ops-updated" {
		t.Fatalf("redacted update did not preserve secrets and update public config: %#v", stored)
	}
}

func TestAlertEventResponsesRedactPreloadedRuleConfig(t *testing.T) {
	db := securityResponseTestDB(t, &models.AlertRule{}, &models.AlertEvent{})
	const secret = "event-rule-secret-canary"
	rule := models.AlertRule{
		Name:    "sensitive-rule",
		Type:    "agent_offline",
		Config:  []byte(`{"private_key":"` + secret + `"}`),
		Enabled: true,
	}
	if err := db.Create(&rule).Error; err != nil {
		t.Fatal(err)
	}
	event := models.AlertEvent{RuleID: rule.ID, Message: "Agent offline"}
	if err := db.Create(&event).Error; err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	NewAlertHandler(db).ListEvents(rec, httptest.NewRequest(http.MethodGet, "/alerts/events", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("ListEvents status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), secret) {
		t.Fatalf("preloaded alert rule response leaked secret config: %s", rec.Body.String())
	}
	var response []AlertEventResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if len(response) != 1 {
		t.Fatalf("preloaded alert rule config was not redacted: %#v", response)
	}
	var redactedConfig map[string]interface{}
	if err := json.Unmarshal([]byte(response[0].Rule.Config), &redactedConfig); err != nil {
		t.Fatal(err)
	}
	if redactedConfig["private_key"] != redactedConfigValue {
		t.Fatalf("preloaded alert rule config was not redacted: %#v", redactedConfig)
	}
}

func TestStackListAndGetOmitEnvironmentContent(t *testing.T) {
	db := securityResponseTestDB(t, &models.Stack{})
	stack := models.Stack{
		Name:           "safe-test-stack",
		ComposeContent: "services:\n  web:\n    image: nginx\n",
		EnvContent:     "API_TOKEN=stack-env-canary",
		WebhookSecret:  "webhook-secret-canary",
	}
	if err := db.Create(&stack).Error; err != nil {
		t.Fatal(err)
	}
	handler := &StackHandler{DB: db, ComposeService: &service.ComposeService{}}

	router := chi.NewRouter()
	router.Get("/stacks", handler.ListStacks)
	router.Get("/stacks/{id}", handler.GetStack)

	for _, path := range []string{"/stacks", "/stacks/" + strconv.Itoa(int(stack.ID))} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d: %s", path, rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), "stack-env-canary") || strings.Contains(rec.Body.String(), "webhook-secret-canary") {
			t.Fatalf("GET %s leaked stored stack secrets: %s", path, rec.Body.String())
		}
	}
}
