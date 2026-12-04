package api

import (
	"encoding/json"
	"io"
	"log"
	"net/http"
	"time"

	"conman-backend/internal/com0"
	"conman-backend/internal/config"
	"conman-backend/internal/models"

	"github.com/go-chi/chi/v5"
	"gorm.io/gorm"
)

// Com0WebhookHandler receives com0 delivery-status callbacks.
//
// com0 has no message read or status API for API keys, so a webhook is the only
// way ConMan can learn whether an alert was actually delivered or bounced after
// being queued. Registering a webhook is a control-plane (JWT) operation on the
// com0 side, so verification lives here while registration stays an operator
// step; when no secret is configured the endpoint is not mounted at all rather
// than mounted open.
type Com0WebhookHandler struct {
	DB     *gorm.DB
	Secret string
}

// NewCom0WebhookHandler builds the receiver from configuration.
func NewCom0WebhookHandler(db *gorm.DB) *Com0WebhookHandler {
	secret := ""
	if config.AppConfig != nil {
		secret = config.AppConfig.Com0WebhookSecret
	}
	return &Com0WebhookHandler{DB: db, Secret: secret}
}

// Enabled reports whether a signing secret is present. Without one there is no
// way to authenticate deliveries, so the route must not exist.
func (h *Com0WebhookHandler) Enabled() bool { return h.Secret != "" }

// RegisterRoutes mounts the receiver. It is called outside the authenticated
// group because com0 cannot present a ConMan session; authentication is entirely
// by HMAC signature.
func (h *Com0WebhookHandler) RegisterRoutes(r chi.Router) {
	r.Post("/webhooks/com0", h.HandleDelivery)
}

// HandleDelivery verifies the signature and records the delivery event.
// POST /api/v1/webhooks/com0
func (h *Com0WebhookHandler) HandleDelivery(w http.ResponseWriter, r *http.Request) {
	// Bound the body before verifying: the HMAC is computed over the raw bytes,
	// so reading an unbounded request would let a caller make us buffer an
	// arbitrarily large payload before we reject it.
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		ErrorJSON(w, http.StatusBadRequest, "Unable to read request body")
		return
	}

	if err := com0.VerifyWebhook(h.Secret, r.Header, raw, com0.DefaultTolerance); err != nil {
		log.Printf("com0 webhook: rejected delivery: %v", err)
		ErrorJSON(w, http.StatusUnauthorized, "Invalid signature")
		return
	}

	var event struct {
		Type      string `json:"type"`
		Event     string `json:"event"`
		MessageID string `json:"messageId"`
		ID        string `json:"id"`
		Status    string `json:"status"`
		Channel   string `json:"channel"`
		To        string `json:"to"`
		Detail    string `json:"detail"`
		Error     string `json:"error"`
	}
	// The signature already proves authenticity, so a body we cannot interpret
	// is recorded rather than refused: com0 would retry an unparseable delivery
	// forever.
	if err := json.Unmarshal(raw, &event); err != nil {
		log.Printf("com0 webhook: signature valid but payload unparseable: %v", err)
	}

	messageID := firstNonEmptyStr(event.MessageID, event.ID)
	topic := r.Header.Get(com0.TopicHeader)
	deliveryID := r.Header.Get(com0.DeliveryHeader)
	status := firstNonEmptyStr(event.Status, event.Type, event.Event)

	record := models.Com0Delivery{
		MessageID:  messageID,
		DeliveryID: deliveryID,
		Topic:      topic,
		Status:     status,
		Channel:    event.Channel,
		Recipient:  event.To,
		Detail:     firstNonEmptyStr(event.Detail, event.Error),
		ReceivedAt: time.Now(),
	}
	if h.DB != nil && deliveryID != "" {
		// com0 retries deliveries and may replay them. Keying on the delivery id
		// makes a replay an update instead of a second row.
		var existing models.Com0Delivery
		lookup := h.DB.Where("delivery_id = ?", deliveryID).First(&existing).Error
		switch lookup {
		case nil:
			record.ID = existing.ID
			record.CreatedAt = existing.CreatedAt
			if err := h.DB.Save(&record).Error; err != nil {
				log.Printf("com0 webhook: failed to update delivery %s: %v", deliveryID, err)
			}
		case gorm.ErrRecordNotFound:
			if err := h.DB.Create(&record).Error; err != nil {
				log.Printf("com0 webhook: failed to record delivery %s: %v", deliveryID, err)
			}
		default:
			log.Printf("com0 webhook: delivery lookup failed: %v", lookup)
		}
	}

	// A terminal failure must reach the channel row: it is the only place the
	// operator looks when an alert never arrives.
	if h.DB != nil && isTerminalFailure(status) {
		h.DB.Model(&models.AlertChannel{}).
			Where("type = ?", "com0").
			Updates(map[string]interface{}{
				"last_ok":       false,
				"last_error":    "com0 reported " + status + " for a delivered alert",
				"retry_pending": false,
			})
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{"received":true}`))
}

// isTerminalFailure reports a com0 status that will never become a delivery.
func isTerminalFailure(status string) bool {
	switch status {
	case "FAILED", "BOUNCED", "REJECTED", "DND", "SUPPRESSED", "UNSUBSCRIBED":
		return true
	}
	return false
}

// HandleListDeliveries returns recorded com0 delivery events, newest first.
// GET /api/v1/com0/deliveries
func (h *Com0WebhookHandler) HandleListDeliveries(w http.ResponseWriter, r *http.Request) {
	if h.DB == nil {
		ErrorJSON(w, http.StatusInternalServerError, "database unavailable")
		return
	}
	var rows []models.Com0Delivery
	if err := h.DB.Order("received_at desc").Limit(100).Find(&rows).Error; err != nil {
		ErrorJSON(w, http.StatusInternalServerError, err.Error())
		return
	}
	WriteJSON(w, http.StatusOK, map[string]interface{}{
		"deliveries": rows,
		"configured": h.Enabled(),
	})
}

func firstNonEmptyStr(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
