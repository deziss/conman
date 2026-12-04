package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"conman-backend/internal/com0"
	"conman-backend/internal/models"

	"github.com/glebarez/sqlite"
	"github.com/go-chi/chi/v5"
	"gorm.io/gorm"
)

func com0WebhookTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(&models.Com0Delivery{}, &models.AlertChannel{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return db
}

func postWebhook(h *Com0WebhookHandler, _ string, body string, signature string, deliveryID string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/webhooks/com0", strings.NewReader(body))
	if signature != "" {
		req.Header.Set(com0.SignatureHeader, signature)
	}
	req.Header.Set(com0.TopicHeader, "message.delivery")
	if deliveryID != "" {
		req.Header.Set(com0.DeliveryHeader, deliveryID)
	}
	// Serve through the real router so the route wiring is exercised too.
	r := chi.NewRouter()
	h.RegisterRoutes(r)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func TestCom0WebhookRejectsUnsignedAndTampered(t *testing.T) {
	db := com0WebhookTestDB(t)
	h := &Com0WebhookHandler{DB: db, Secret: "whsec_test"}
	const body = `{"type":"message.delivered","messageId":"msg_1","status":"DELIVERED","channel":"SMS","to":"+15551234567"}`

	t.Run("no signature", func(t *testing.T) {
		rec := postWebhook(h, "whsec_test", body, "", "del_1")
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
	})

	t.Run("wrong secret", func(t *testing.T) {
		sig := com0.SignWebhook("whsec_other", time.Now(), []byte(body))
		rec := postWebhook(h, "whsec_test", body, sig, "del_1")
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
	})

	t.Run("tampered body", func(t *testing.T) {
		sig := com0.SignWebhook("whsec_test", time.Now(), []byte(body))
		rec := postWebhook(h, "whsec_test", strings.Replace(body, "DELIVERED", "BOUNCED", 1), sig, "del_1")
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
	})

	t.Run("stale timestamp", func(t *testing.T) {
		sig := com0.SignWebhook("whsec_test", time.Now().Add(-time.Hour), []byte(body))
		rec := postWebhook(h, "whsec_test", body, sig, "del_1")
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401; replay protection must bound the timestamp", rec.Code)
		}
	})

	var count int64
	db.Model(&models.Com0Delivery{}).Count(&count)
	if count != 0 {
		t.Fatalf("rejected deliveries must not be persisted, found %d rows", count)
	}
}

func TestCom0WebhookRecordsDeliveryAndDeduplicatesReplays(t *testing.T) {
	db := com0WebhookTestDB(t)
	h := &Com0WebhookHandler{DB: db, Secret: "whsec_test"}
	const body = `{"type":"message.delivery.status","messageId":"msg_42","status":"DELIVERED","channel":"WHATSAPP","to":"+15551234567"}`

	for i := 0; i < 2; i++ {
		sig := com0.SignWebhook("whsec_test", time.Now(), []byte(body))
		rec := postWebhook(h, "whsec_test", body, sig, "del_42")
		if rec.Code != http.StatusOK {
			t.Fatalf("attempt %d: status = %d, want 200: %s", i, rec.Code, rec.Body.String())
		}
	}

	var rows []models.Com0Delivery
	if err := db.Find(&rows).Error; err != nil {
		t.Fatal(err)
	}
	// com0 retries deliveries; the delivery id is the idempotency key, so a
	// replay updates the row instead of growing the table unboundedly.
	if len(rows) != 1 {
		t.Fatalf("recorded %d deliveries, want 1", len(rows))
	}
	if rows[0].MessageID != "msg_42" || rows[0].Status != "DELIVERED" || rows[0].Channel != "WHATSAPP" {
		t.Errorf("stored row = %+v", rows[0])
	}
}

func TestCom0WebhookTerminalFailureMarksChannel(t *testing.T) {
	db := com0WebhookTestDB(t)
	h := &Com0WebhookHandler{DB: db, Secret: "whsec_test"}

	channel := models.AlertChannel{Name: "ops-sms", Type: "com0", Config: []byte(`{"channel":"SMS"}`), LastOK: true}
	if err := db.Create(&channel).Error; err != nil {
		t.Fatal(err)
	}

	const body = `{"type":"message.delivery.status","messageId":"msg_9","status":"BOUNCED","channel":"SMS","to":"+15551234567","error":"recipient opted out"}`
	sig := com0.SignWebhook("whsec_test", time.Now(), []byte(body))
	if rec := postWebhook(h, "whsec_test", body, sig, "del_9"); rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}

	var stored models.AlertChannel
	if err := db.First(&stored, channel.ID).Error; err != nil {
		t.Fatal(err)
	}
	// The channel row is the only place the operator looks when an alert never
	// arrives, so a bounce has to land there.
	if stored.LastOK {
		t.Error("a bounced delivery must clear last_ok")
	}
	if !strings.Contains(stored.LastError, "BOUNCED") {
		t.Errorf("last_error = %q, want it to name the status", stored.LastError)
	}
}

func TestCom0WebhookDisabledWithoutSecret(t *testing.T) {
	h := &Com0WebhookHandler{DB: com0WebhookTestDB(t)}
	if h.Enabled() {
		t.Fatal("the receiver must be disabled with no signing secret")
	}
	// main.go mounts the route only when Enabled(); assert the gate, not the
	// router, so a deployment without a secret gets no endpoint rather than an
	// unauthenticated one.
}

func TestCom0WebhookAcceptsUnparseableButSignedBody(t *testing.T) {
	db := com0WebhookTestDB(t)
	h := &Com0WebhookHandler{DB: db, Secret: "whsec_test"}
	body := `not json`

	sig := com0.SignWebhook("whsec_test", time.Now(), []byte(body))
	rec := postWebhook(h, "whsec_test", body, sig, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; refusing a signed body would make com0 retry forever", rec.Code)
	}
	var count int64
	db.Model(&models.Com0Delivery{}).Count(&count)
	if count != 0 {
		t.Errorf("a body with no delivery id should not be stored, got %d rows", count)
	}
}

func TestListDeliveriesReportsConfiguration(t *testing.T) {
	db := com0WebhookTestDB(t)
	h := &Com0WebhookHandler{DB: db, Secret: "whsec_test"}

	rec := httptest.NewRecorder()
	h.HandleListDeliveries(rec, httptest.NewRequest(http.MethodGet, "/com0/deliveries", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	var out struct {
		Deliveries []models.Com0Delivery `json:"deliveries"`
		Configured bool                  `json:"configured"`
	}
	if err := json.NewDecoder(bytes.NewReader(rec.Body.Bytes())).Decode(&out); err != nil {
		t.Fatalf("decode: %v (body=%s)", err, rec.Body.String())
	}
	if !out.Configured {
		t.Error("configured must be true when a secret is set, so the UI can explain an empty list")
	}
}
