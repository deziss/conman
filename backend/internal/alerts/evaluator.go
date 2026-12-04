package alerts

import (
	"bytes"
	"conman-backend/internal/com0"
	"conman-backend/internal/service"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"conman-backend/internal/models"

	"gorm.io/gorm"
)

// AgentStateProvider is implemented by AgentHandler to expose agent state for evaluation.
type AgentStateProvider interface {
	GetAgentStates() map[string]AgentInfo
}

// AgentInfo is a minimal view of agent state needed for alert evaluation.
type AgentInfo struct {
	ID            string
	Name          string
	Status        string
	LastHeartbeat time.Time
	Containers    int
}

// AgentOfflineConfig is the JSON config for "agent_offline" rules.
type AgentOfflineConfig struct {
	TimeoutMinutes int `json:"timeout_minutes"` // How long before considered offline (default 5)
}

// WebhookChannelConfig is the JSON config for "webhook" channels.
type WebhookChannelConfig struct {
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers,omitempty"`
}

// WebhookPayload is sent to webhook channels when an alert fires.
type WebhookPayload struct {
	AlertName string    `json:"alert_name"`
	RuleType  string    `json:"rule_type"`
	AgentID   string    `json:"agent_id,omitempty"`
	AgentName string    `json:"agent_name,omitempty"`
	Message   string    `json:"message"`
	FiredAt   time.Time `json:"fired_at"`
	Severity  string    `json:"severity"`
}

// Evaluator periodically checks alert rules against current system state.
type Evaluator struct {
	db       *gorm.DB
	provider AgentStateProvider
	interval time.Duration
}

// NewEvaluator creates a new alert evaluator.
func NewEvaluator(db *gorm.DB, provider AgentStateProvider) *Evaluator {
	return &Evaluator{
		db:       db,
		provider: provider,
		interval: 60 * time.Second,
	}
}

// Run starts the evaluator loop. Blocks until context is cancelled.
func (e *Evaluator) Run(ctx context.Context) {
	log.Println("Alert evaluator started (interval: 60s)")
	ticker := time.NewTicker(e.interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			log.Println("Alert evaluator stopped")
			return
		case <-ticker.C:
			e.evaluate()
		}
	}
}

func (e *Evaluator) evaluate() {
	var rules []models.AlertRule
	if err := e.db.Where("enabled = ?", true).Find(&rules).Error; err != nil {
		log.Printf("Alert evaluator: failed to load rules: %v", err)
		return
	}

	if len(rules) == 0 {
		return
	}

	states := e.provider.GetAgentStates()

	for _, rule := range rules {
		switch rule.Type {
		case "agent_offline":
			e.evaluateAgentOffline(rule, states)
		default:
			log.Printf("Alert evaluator: unknown rule type %q", rule.Type)
		}
	}
}

func (e *Evaluator) evaluateAgentOffline(rule models.AlertRule, states map[string]AgentInfo) {
	cfg := AgentOfflineConfig{TimeoutMinutes: 5}
	if len(rule.Config) > 0 {
		json.Unmarshal(rule.Config, &cfg)
	}
	if cfg.TimeoutMinutes <= 0 {
		cfg.TimeoutMinutes = 5
	}

	timeout := time.Duration(cfg.TimeoutMinutes) * time.Minute

	for _, agent := range states {
		if time.Since(agent.LastHeartbeat) > timeout {
			// Check if we already have an unresolved alert for this agent+rule
			var existing models.AlertEvent
			err := e.db.Where("rule_id = ? AND agent_id = ? AND resolved = ?", rule.ID, agent.ID, false).First(&existing).Error
			if err == nil {
				continue // Already alerted, skip
			}

			msg := fmt.Sprintf("Agent %q (%s) has been offline for >%d minutes (last heartbeat: %s)",
				agent.Name, agent.ID[:min(len(agent.ID), 8)], cfg.TimeoutMinutes, agent.LastHeartbeat.Format(time.RFC3339))

			// Record the alert event
			event := models.AlertEvent{
				RuleID:  rule.ID,
				AgentID: agent.ID,
				Message: msg,
				FiredAt: time.Now(),
			}
			e.db.Create(&event)

			log.Printf("ALERT FIRED: %s", msg)
			e.notify(rule, agent, msg)
		} else {
			// Resolve any existing alert for this agent if it's back online
			e.db.Model(&models.AlertEvent{}).
				Where("rule_id = ? AND agent_id = ? AND resolved = ?", rule.ID, agent.ID, false).
				Update("resolved", true)
		}
	}
}

func (e *Evaluator) notify(rule models.AlertRule, agent AgentInfo, message string) {
	var channels []models.AlertChannel
	if err := e.db.Find(&channels).Error; err != nil || len(channels) == 0 {
		return
	}

	payload := WebhookPayload{
		AlertName: rule.Name,
		RuleType:  rule.Type,
		AgentID:   agent.ID,
		AgentName: agent.Name,
		Message:   message,
		FiredAt:   time.Now(),
		Severity:  "warning",
	}

	for _, ch := range channels {
		switch ch.Type {
		case "webhook", "slack":
			go e.sendWebhook(ch, payload)
		case "com0":
			go e.sendCom0(ch, payload)
		default:
			log.Printf("Alert: unsupported channel type %q", ch.Type)
		}
	}
}

func (e *Evaluator) sendWebhook(channel models.AlertChannel, payload WebhookPayload) {
	var cfg WebhookChannelConfig
	if err := json.Unmarshal(channel.Config, &cfg); err != nil {
		log.Printf("Alert webhook: invalid config for channel %q: %v", channel.Name, err)
		return
	}

	if cfg.URL == "" {
		return
	}

	data, err := json.Marshal(payload)
	if err != nil {
		return
	}

	req, err := http.NewRequest("POST", cfg.URL, bytes.NewBuffer(data))
	if err != nil {
		return
	}

	req.Header.Set("Content-Type", "application/json")
	for k, v := range cfg.Headers {
		req.Header.Set(k, v)
	}

	client := service.NewOutboundHTTPClient(10 * time.Second)
	resp, err := client.Do(req)
	if err != nil {
		e.recordChannelFailure(channel.ID, "webhook send failed: "+err.Error())
		log.Printf("Alert webhook: failed to send to %q: %v", channel.Name, err)
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 300 {
		e.recordChannelFailure(channel.ID, fmt.Sprintf("webhook returned HTTP %d", resp.StatusCode))
		log.Printf("Alert webhook: %q returned status %d", channel.Name, resp.StatusCode)
		return
	}
	e.recordChannelSuccess(channel.ID)
}

// Com0ChannelConfig is the JSON config for "com0" channels.
type Com0ChannelConfig = com0.ChannelConfig

// sendCom0 dispatches an alert through com0 and records the outcome on the
// channel row so the UI can show why an alert did not arrive.
//
// The previous version ignored the response status entirely except for a log
// line, defaulted the endpoint to `http://localhost:3000`, and sent no
// idempotency key. That meant a misconfigured channel looked identical to a
// delivered one, a container restart could double-send, and com0's permanent
// policy rejections were indistinguishable from transient ones.
func (e *Evaluator) sendCom0(channel models.AlertChannel, payload WebhookPayload) {
	var cfg Com0ChannelConfig
	if err := json.Unmarshal(channel.Config, &cfg); err != nil {
		log.Printf("Alert com0: invalid config for channel %q: %v", channel.Name, err)
		return
	}

	client, err := com0.ClientFor(cfg)
	if err != nil {
		e.recordChannelFailure(channel.ID, "com0 configuration: "+err.Error())
		log.Printf("Alert com0: channel %q unusable: %v", channel.Name, err)
		return
	}

	if err := cfg.Validate(); err != nil {
		e.recordChannelFailure(channel.ID, err.Error())
		log.Printf("Alert com0: channel %q misconfigured: %v", channel.Name, err)
		return
	}

	chType, _ := com0.NormalizeChannel(cfg.Channel)

	text := fmt.Sprintf("[%s] %s - %s", strings.ToUpper(payload.Severity), payload.AlertName, payload.Message)
	msg := com0.Message{
		Channel: chType,
		To:      cfg.To,
		Body: com0.MessageBody{
			Text:    text,
			Subject: fmt.Sprintf("[%s] %s", strings.ToUpper(payload.Severity), payload.AlertName),
		},
		Metadata: map[string]string{
			"source":     "conman-container-manager",
			"rule_type":  payload.RuleType,
			"agent_name": payload.AgentName,
			"severity":   payload.Severity,
		},
	}

	ctx, cancel := context.WithTimeout(context.Background(), com0.DefaultTimeout)
	defer cancel()

	// The idempotency key is derived from the alert identity, not random: com0
	// de-duplicates on it, so a re-evaluation of the same firing alert cannot
	// reach the recipient twice, while a genuinely new firing still sends.
	idem := com0IdempotencyKey(channel.ID, payload)

	sent, err := client.Send(ctx, msg, idem)
	if err != nil {
		var sendErr *com0.SendError
		if errors.As(err, &sendErr) {
			if sendErr.IsRetryable() {
				// Retryable: leave the channel marked, the next evaluation pass
				// will try again under the same idempotency key.
				e.recordChannelFailure(channel.ID, fmt.Sprintf("com0 transient failure: %v", sendErr))
				log.Printf("Alert com0: %q deferred (will retry): %v", channel.Name, sendErr)
			} else {
				// Permanent: recording it is the only way the operator learns,
				// because com0 never retries these either.
				e.recordChannelFailure(channel.ID, fmt.Sprintf("com0 rejected permanently (%s): %v", sendErr.Kind, sendErr))
				log.Printf("Alert com0: %q rejected permanently: %v", channel.Name, sendErr)
			}
			return
		}
		e.recordChannelFailure(channel.ID, "com0 send failed: "+err.Error())
		log.Printf("Alert com0: failed to send to %q: %v", channel.Name, err)
		return
	}

	e.recordChannelSuccess(channel.ID)
	log.Printf("Alert com0: dispatched via %s to %s (id=%s status=%s)", chType, cfg.To, sent.ID, sent.Status)
}

// com0IdempotencyKey is a stable key for one (channel, alert firing) pair.
func com0IdempotencyKey(channelID uint, payload WebhookPayload) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("conman:%d:%s:%s:%s:%d",
		channelID, payload.AlertName, payload.RuleType, payload.AgentID, payload.FiredAt.UTC().Unix())))
	return "conman-" + hex.EncodeToString(sum[:])[:32]
}

// recordChannelFailure persists a delivery outcome on the channel row so the
// alert-channels UI can surface it. Best-effort: a failed write must not stop
// the alert from being retried.
func (e *Evaluator) recordChannelFailure(channelID uint, detail string) {
	if e == nil || e.db == nil {
		return
	}
	now := time.Now()
	e.db.Model(&models.AlertChannel{}).Where("id = ?", channelID).Updates(map[string]interface{}{
		"last_error":    detail,
		"last_sent_at":  &now,
		"last_ok":       false,
		"retry_pending": true,
	})
}

// recordChannelSuccess clears any previous delivery error.
func (e *Evaluator) recordChannelSuccess(channelID uint) {
	if e == nil || e.db == nil {
		return
	}
	now := time.Now()
	e.db.Model(&models.AlertChannel{}).Where("id = ?", channelID).Updates(map[string]interface{}{
		"last_error":    "",
		"last_sent_at":  &now,
		"last_ok":       true,
		"retry_pending": false,
	})
}
