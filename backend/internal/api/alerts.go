package api

import (
	"bytes"
	"conman-backend/internal/com0"
	"conman-backend/internal/license"
	"conman-backend/internal/service"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"conman-backend/internal/models"

	"github.com/go-chi/chi/v5"
	"gorm.io/gorm"
)

// com0UserMessage turns a com0 failure into something an operator can act on.
// com0's own bodies mix policy codes with transport detail; the request id is
// kept because com0 correlates on it when support is asked about a dropped
// message, and nothing here echoes a credential or a resolved address.
func com0UserMessage(err error) string {
	var sendErr *com0.SendError
	if !errors.As(err, &sendErr) {
		return "Com0 request failed"
	}
	switch sendErr.Kind {
	case com0.ErrForbidden:
		return "Com0 blocked this delivery by policy: " + sendErr.Message
	case com0.ErrThrottled:
		return "Com0 is rate limiting this project. Try again shortly."
	case com0.ErrBadRequest:
		return "Com0 rejected the request: " + sendErr.Message
	case com0.ErrServer:
		return "Com0 reported a server error. Try again shortly."
	case com0.ErrNetwork:
		return "Failed to reach Com0 endpoint"
	}
	if sendErr.RequestID != "" {
		return "Com0 request failed (request id " + sendErr.RequestID + ")"
	}
	return "Com0 request failed"
}

// AlertHandler manages alert rules, channels, and events via REST API.
type AlertHandler struct {
	DB *gorm.DB
}

// com0Entitled reports whether the licence in this request's context may use
// com0 as a notification channel.
//
// The check lives in the handlers instead of route middleware because the
// channel type is carried in the request body (or the stored row), not in the
// URL: gating the whole /alerts/channels group would take webhook delivery away
// from plans that are entitled to it.
func com0Entitled(r *http.Request) bool {
	state, ok := r.Context().Value(models.LicenseContextKey).(*license.LicenseState)
	return ok && state != nil && state.HasFeature("com0_alerts")
}

// rejectCom0WithoutEntitlement writes the licence error and reports whether it
// did so.
func (h *AlertHandler) rejectCom0WithoutEntitlement(w http.ResponseWriter, r *http.Request) bool {
	if com0Entitled(r) {
		return false
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusForbidden)
	_, _ = w.Write([]byte(`{"error":"Com0 notification channels require a plan with the com0_alerts entitlement","license_required":true,"feature":"com0_alerts"}`))
	return true
}

func NewAlertHandler(db *gorm.DB) *AlertHandler {
	return &AlertHandler{DB: db}
}

// Request and Response DTOs
type AlertRulePayload struct {
	Name    string          `json:"name"`
	Type    string          `json:"type"`
	Config  json.RawMessage `json:"config"`
	Enabled *bool           `json:"enabled"`
}

type AlertRuleResponse struct {
	ID        uint      `json:"ID"`
	CreatedAt time.Time `json:"CreatedAt"`
	UpdatedAt time.Time `json:"UpdatedAt"`
	Name      string    `json:"Name"`
	Type      string    `json:"Type"`
	Config    string    `json:"Config"`
	Enabled   bool      `json:"Enabled"`
}

type AlertChannelPayload struct {
	Name   string          `json:"name"`
	Type   string          `json:"type"`
	Config json.RawMessage `json:"config"`
}

type AlertChannelResponse struct {
	ID        uint      `json:"ID"`
	CreatedAt time.Time `json:"CreatedAt"`
	UpdatedAt time.Time `json:"UpdatedAt"`
	Name      string    `json:"Name"`
	Type      string    `json:"Type"`
	Config    string    `json:"Config"`
}

type AlertEventResponse struct {
	ID        uint              `json:"ID"`
	CreatedAt time.Time         `json:"CreatedAt"`
	UpdatedAt time.Time         `json:"UpdatedAt"`
	DeletedAt gorm.DeletedAt    `json:"DeletedAt"`
	RuleID    uint              `json:"RuleID"`
	Rule      AlertRuleResponse `json:"Rule"`
	AgentID   string            `json:"AgentID"`
	Message   string            `json:"Message"`
	FiredAt   time.Time         `json:"FiredAt"`
	Resolved  bool              `json:"Resolved"`
}

const redactedConfigValue = "<redacted>"

func parseConfigBytes(raw json.RawMessage) []byte {
	if len(raw) == 0 {
		return []byte("{}")
	}
	// If it's a quoted JSON string, unquote it
	var str string
	if err := json.Unmarshal(raw, &str); err == nil {
		return []byte(str)
	}
	return []byte(raw)
}

// isSensitiveConfigKey reports whether a config key holds a credential that
// must never be echoed back through the API.
//
// URL-shaped keys are matched on purpose: Slack/Discord/Telegram webhook URLs
// and Com0 endpoints carry their bearer token inside the URL itself, so the URL
// *is* the credential and exposing it through a read endpoint would defeat the
// masking. Redacted values are replaced with the exact redactedConfigValue
// sentinel, which preserveRedactedConfigSecrets interprets as "keep the stored
// secret" — that is what makes masked read → edit → write round-trips lossless.
func isSensitiveConfigKey(key string) bool {
	normalized := strings.ToLower(key)
	normalized = strings.NewReplacer("_", "", "-", "", ".", "").Replace(normalized)
	return strings.Contains(normalized, "token") ||
		strings.Contains(normalized, "secret") ||
		strings.Contains(normalized, "password") ||
		strings.Contains(normalized, "credential") ||
		strings.Contains(normalized, "apikey") ||
		strings.HasSuffix(normalized, "key") ||
		strings.Contains(normalized, "authorization") ||
		strings.Contains(normalized, "cookie") ||
		normalized == "auth" ||
		normalized == "url" ||
		strings.HasSuffix(normalized, "url") ||
		normalized == "endpoint"
}

func redactConfigValue(value interface{}, key string) interface{} {
	if isSensitiveConfigKey(key) {
		return redactedConfigValue
	}

	switch current := value.(type) {
	case map[string]interface{}:
		redacted := make(map[string]interface{}, len(current))
		for childKey, childValue := range current {
			redacted[childKey] = redactConfigValue(childValue, childKey)
		}
		return redacted
	case []interface{}:
		redacted := make([]interface{}, len(current))
		for i, childValue := range current {
			redacted[i] = redactConfigValue(childValue, key)
		}
		return redacted
	default:
		return value
	}
}

func redactSensitiveConfig(raw []byte) string {
	if len(raw) == 0 {
		return "{}"
	}
	var value interface{}
	if err := json.Unmarshal(parseConfigBytes(raw), &value); err != nil {
		return "{}"
	}
	redacted, err := json.Marshal(redactConfigValue(value, ""))
	if err != nil {
		return "{}"
	}
	return string(redacted)
}

func preserveRedactedConfigSecrets(existing, incoming []byte) []byte {
	var existingValue, incomingValue interface{}
	if json.Unmarshal(parseConfigBytes(existing), &existingValue) != nil ||
		json.Unmarshal(parseConfigBytes(incoming), &incomingValue) != nil {
		return incoming
	}
	merged := mergeRedactedConfigSecrets(existingValue, incomingValue, "")
	encoded, err := json.Marshal(merged)
	if err != nil {
		return incoming
	}
	return encoded
}

func mergeRedactedConfigSecrets(existing, incoming interface{}, key string) interface{} {
	if incomingString, ok := incoming.(string); ok && incomingString == redactedConfigValue && isSensitiveConfigKey(key) {
		return existing
	}

	incomingMap, ok := incoming.(map[string]interface{})
	if !ok {
		return incoming
	}
	existingMap, _ := existing.(map[string]interface{})
	merged := make(map[string]interface{}, len(incomingMap))
	for childKey, childValue := range incomingMap {
		if oldValue, exists := existingMap[childKey]; exists {
			merged[childKey] = mergeRedactedConfigSecrets(oldValue, childValue, childKey)
		} else {
			merged[childKey] = childValue
		}
	}
	return merged
}

func toRuleResponse(r models.AlertRule) AlertRuleResponse {
	return AlertRuleResponse{
		ID:        r.ID,
		CreatedAt: r.CreatedAt,
		UpdatedAt: r.UpdatedAt,
		Name:      r.Name,
		Type:      r.Type,
		Config:    redactSensitiveConfig(r.Config),
		Enabled:   r.Enabled,
	}
}

func toChannelResponse(c models.AlertChannel) AlertChannelResponse {
	return AlertChannelResponse{
		ID:        c.ID,
		CreatedAt: c.CreatedAt,
		UpdatedAt: c.UpdatedAt,
		Name:      c.Name,
		Type:      c.Type,
		Config:    redactSensitiveConfig(c.Config),
	}
}

// RegisterRoutes registers alert management routes.
func (h *AlertHandler) RegisterRoutes(r chi.Router, requirePermission func(obj, act string) func(http.Handler) http.Handler) {
	r.Route("/alerts", func(r chi.Router) {
		r.Group(func(r chi.Router) {
			r.Use(requirePermission("alerts", "read"))
			r.Get("/rules", h.ListRules)
			r.Get("/channels", h.ListChannels)
			r.Get("/events", h.ListEvents)
		})
		r.Group(func(r chi.Router) {
			r.Use(requirePermission("alerts", "write"))
			r.Post("/rules", h.CreateRule)
			r.Put("/rules/{id}", h.UpdateRule)
			r.Delete("/rules/{id}", h.DeleteRule)
			r.Post("/channels", h.CreateChannel)
			r.Put("/channels/{id}", h.UpdateChannel)
			r.Delete("/channels/{id}", h.DeleteChannel)
			r.Post("/channels/{id}/test", h.TestChannel)
		})
	})
}

// --- Rules ---

func (h *AlertHandler) ListRules(w http.ResponseWriter, r *http.Request) {
	var rules []models.AlertRule
	h.DB.Find(&rules)

	resp := make([]AlertRuleResponse, len(rules))
	for i, rule := range rules {
		resp[i] = toRuleResponse(rule)
	}
	WriteJSON(w, http.StatusOK, resp)
}

func (h *AlertHandler) CreateRule(w http.ResponseWriter, r *http.Request) {
	var payload AlertRulePayload
	if err := ReadJSON(w, r, &payload); err != nil {
		ErrorJSON(w, http.StatusBadRequest, "Invalid request body: "+err.Error())
		return
	}
	if payload.Name == "" || payload.Type == "" {
		ErrorJSON(w, http.StatusBadRequest, "Name and type are required")
		return
	}

	enabled := true
	if payload.Enabled != nil {
		enabled = *payload.Enabled
	}

	rule := models.AlertRule{
		Name:    payload.Name,
		Type:    payload.Type,
		Config:  parseConfigBytes(payload.Config),
		Enabled: enabled,
	}

	if err := h.DB.Create(&rule).Error; err != nil {
		ErrorJSON(w, http.StatusConflict, "Rule already exists or DB error: "+err.Error())
		return
	}

	WriteJSON(w, http.StatusCreated, toRuleResponse(rule))
}

func (h *AlertHandler) UpdateRule(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var existing models.AlertRule
	if err := h.DB.First(&existing, id).Error; err != nil {
		ErrorJSON(w, http.StatusNotFound, "Rule not found")
		return
	}

	var payload AlertRulePayload
	if err := ReadJSON(w, r, &payload); err != nil {
		ErrorJSON(w, http.StatusBadRequest, "Invalid request body: "+err.Error())
		return
	}

	if payload.Name != "" {
		existing.Name = payload.Name
	}
	if payload.Type != "" {
		existing.Type = payload.Type
	}
	if len(payload.Config) > 0 {
		existing.Config = preserveRedactedConfigSecrets(existing.Config, parseConfigBytes(payload.Config))
	}
	if payload.Enabled != nil {
		existing.Enabled = *payload.Enabled
	}

	if err := h.DB.Save(&existing).Error; err != nil {
		ErrorJSON(w, http.StatusInternalServerError, err.Error())
		return
	}

	WriteJSON(w, http.StatusOK, toRuleResponse(existing))
}

func (h *AlertHandler) DeleteRule(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	h.DB.Delete(&models.AlertRule{}, id)
	h.DB.Where("rule_id = ?", id).Delete(&models.AlertEvent{})
	WriteJSON(w, http.StatusOK, map[string]string{"message": "Rule deleted"})
}

// --- Channels ---

func (h *AlertHandler) ListChannels(w http.ResponseWriter, r *http.Request) {
	var channels []models.AlertChannel
	h.DB.Find(&channels)

	resp := make([]AlertChannelResponse, len(channels))
	for i, ch := range channels {
		resp[i] = toChannelResponse(ch)
	}
	WriteJSON(w, http.StatusOK, resp)
}

func (h *AlertHandler) CreateChannel(w http.ResponseWriter, r *http.Request) {
	var payload AlertChannelPayload
	if err := ReadJSON(w, r, &payload); err != nil {
		ErrorJSON(w, http.StatusBadRequest, "Invalid request body: "+err.Error())
		return
	}
	if payload.Name == "" {
		ErrorJSON(w, http.StatusBadRequest, "Name is required")
		return
	}
	channelType := payload.Type
	if channelType == "" {
		channelType = "webhook"
	}
	if channelType == "com0" && h.rejectCom0WithoutEntitlement(w, r) {
		return
	}

	channel := models.AlertChannel{
		Name:   payload.Name,
		Type:   channelType,
		Config: parseConfigBytes(payload.Config),
	}

	if err := h.DB.Create(&channel).Error; err != nil {
		ErrorJSON(w, http.StatusConflict, "Channel already exists or DB error: "+err.Error())
		return
	}

	WriteJSON(w, http.StatusCreated, toChannelResponse(channel))
}

func (h *AlertHandler) UpdateChannel(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var existing models.AlertChannel
	if err := h.DB.First(&existing, id).Error; err != nil {
		ErrorJSON(w, http.StatusNotFound, "Channel not found")
		return
	}

	var payload AlertChannelPayload
	if err := ReadJSON(w, r, &payload); err != nil {
		ErrorJSON(w, http.StatusBadRequest, "Invalid request body: "+err.Error())
		return
	}

	if payload.Name != "" {
		existing.Name = payload.Name
	}
	if payload.Type != "" {
		existing.Type = payload.Type
	}
	// Either the stored row or the incoming edit can make this a com0 channel,
	// so the entitlement is checked against the result, not the request alone.
	// An entitlement that lapsed while the channel existed still allows a
	// rename: only pointing at com0 (type or config) is refused.
	if existing.Type == "com0" && !com0Entitled(r) && (payload.Type == "com0" || len(payload.Config) > 0) {
		h.rejectCom0WithoutEntitlement(w, r)
		return
	}
	if len(payload.Config) > 0 {
		existing.Config = preserveRedactedConfigSecrets(existing.Config, parseConfigBytes(payload.Config))
	}

	if err := h.DB.Save(&existing).Error; err != nil {
		ErrorJSON(w, http.StatusInternalServerError, err.Error())
		return
	}

	WriteJSON(w, http.StatusOK, toChannelResponse(existing))
}

func (h *AlertHandler) DeleteChannel(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	h.DB.Delete(&models.AlertChannel{}, id)
	WriteJSON(w, http.StatusOK, map[string]string{"message": "Channel deleted"})
}

// TestChannel sends a ping to the configured channel (webhook or com0)
func (h *AlertHandler) TestChannel(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var channel models.AlertChannel
	if err := h.DB.First(&channel, id).Error; err != nil {
		ErrorJSON(w, http.StatusNotFound, "Channel not found")
		return
	}

	if channel.Type == "com0" {
		if h.rejectCom0WithoutEntitlement(w, r) {
			return
		}
		var cfg com0.ChannelConfig
		if err := json.Unmarshal(channel.Config, &cfg); err != nil {
			ErrorJSON(w, http.StatusBadRequest, "Invalid Com0 configuration")
			return
		}
		if err := cfg.Validate(); err != nil {
			// Say exactly what is wrong: the previous code would dial com0 with
			// an invalid channel and report a generic "Com0 returned HTTP 400",
			// leaving the user to guess that WhatsApp != WHATSAPP.
			ErrorJSON(w, http.StatusBadRequest, err.Error())
			return
		}

		client, err := com0.ClientFor(cfg)
		if err != nil {
			ErrorJSON(w, http.StatusBadRequest, com0UserMessage(err))
			return
		}

		chType, _ := com0.NormalizeChannel(cfg.Channel)
		sent, err := client.Send(r.Context(), com0.Message{
			Channel: chType,
			To:      cfg.To,
			Body: com0.MessageBody{
				Text:    "Conman Test Notification: Alert channel is configured correctly.",
				Subject: "Conman test notification",
			},
			Metadata: map[string]string{"source": "conman-container-manager", "test": "true"},
			// A test ping gets a fresh key every click: unlike a fired alert, the
			// user expects repeated presses to deliver repeatedly.
		}, "conman-test-"+strconv.FormatInt(time.Now().UnixNano(), 36))
		if err != nil {
			var sendErr *com0.SendError
			if errors.As(err, &sendErr) {
				if sendErr.Kind == com0.ErrNetwork {
					// security: do not echo dial errors verbatim — they leak
					// resolved IPs and internal network shape (SSRF oracle).
					ErrorJSON(w, http.StatusBadGateway, "Failed to reach Com0 endpoint")
					return
				}
				ErrorJSON(w, http.StatusBadGateway, com0UserMessage(err))
				return
			}
			ErrorJSON(w, http.StatusBadGateway, com0UserMessage(err))
			return
		}

		// Report what com0 actually accepted. "Dispatched" previously meant only
		// "under 400", which hid the fact that the message was merely queued.
		h.DB.Model(&models.AlertChannel{}).Where("id = ?", channel.ID).Updates(map[string]interface{}{
			"last_ok": true, "last_error": "", "retry_pending": false,
		})
		WriteJSON(w, http.StatusOK, map[string]string{
			"message":    "Com0 test notification accepted",
			"message_id": sent.ID,
			"status":     sent.Status,
		})
		return
	}

	// Standard Webhook test
	var cfg struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal(channel.Config, &cfg); err != nil || cfg.URL == "" {
		ErrorJSON(w, http.StatusBadRequest, "Invalid channel webhook URL")
		return
	}

	payload := map[string]interface{}{
		"alert_name": "Test Notification",
		"rule_type":  "test",
		"message":    "This is a test notification from Conman container manager.",
		"fired_at":   time.Now(),
		"severity":   "info",
	}
	body, _ := json.Marshal(payload)

	req, err := http.NewRequestWithContext(r.Context(), "POST", cfg.URL, bytes.NewBuffer(body))
	if err != nil {
		ErrorJSON(w, http.StatusInternalServerError, err.Error())
		return
	}
	req.Header.Set("Content-Type", "application/json")

	client := service.NewOutboundHTTPClient(5 * time.Second)
	resp, err := client.Do(req)
	if err != nil {
		// security: generic message; raw errors leak resolved IPs
		// (SSRF probing oracle).
		ErrorJSON(w, http.StatusBadGateway, "Failed to reach webhook")
		return
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, resp.Body)

	if resp.StatusCode >= 400 {
		ErrorJSON(w, http.StatusBadGateway, fmt.Sprintf("Webhook returned status %d", resp.StatusCode))
		return
	}

	WriteJSON(w, http.StatusOK, map[string]string{"message": "Test notification sent successfully"})
}

// --- Events ---

func (h *AlertHandler) ListEvents(w http.ResponseWriter, r *http.Request) {
	var events []models.AlertEvent
	query := h.DB.Preload("Rule").Order("fired_at DESC").Limit(100)

	if agentID := r.URL.Query().Get("agent_id"); agentID != "" {
		query = query.Where("agent_id = ?", agentID)
	}
	if resolved := r.URL.Query().Get("resolved"); resolved == "false" {
		query = query.Where("resolved = ?", false)
	}

	query.Find(&events)
	resp := make([]AlertEventResponse, len(events))
	for i, event := range events {
		resp[i] = AlertEventResponse{
			ID:        event.ID,
			CreatedAt: event.CreatedAt,
			UpdatedAt: event.UpdatedAt,
			DeletedAt: event.DeletedAt,
			RuleID:    event.RuleID,
			Rule:      toRuleResponse(event.Rule),
			AgentID:   event.AgentID,
			Message:   event.Message,
			FiredAt:   event.FiredAt,
			Resolved:  event.Resolved,
		}
	}
	WriteJSON(w, http.StatusOK, resp)
}
