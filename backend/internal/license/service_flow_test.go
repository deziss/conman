package license

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"conman-backend/internal/models"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

// These tests drive the service against a fake Licencia so the *state
// transitions* are pinned, not just the parsing. The distinction matters:
// every failure below logs the same "validation failed" line, but only some of
// them may cost a customer their features.

func newFlowTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(&models.LicenseCache{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return db
}

func newTestLicenseService(t *testing.T, url string) *LicenseService {
	t.Helper()
	svc := NewLicenseService(newFlowTestDB(t))

	client, err := NewLicenciaClient(LicenciaClientConfig{
		BaseURL:          url,
		APIKey:           "test-key",
		TenantSlug:       "deziss",
		HardwareID:       svc.hwID,
		VerifySignatures: false, // the signature paths have their own tests
	})
	if err != nil {
		t.Fatalf("client: %v", err)
	}
	svc.client = client
	return svc
}

func jsonHandler(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}
}

const validBody = `{"valid":true,"licenseId":"lic_1","type":"SUBSCRIPTION","expiresAt":"2030-01-01T00:00:00Z","product":"conman","entitlements":{"product":"conman","tier":"pro","features":{"stacks":true},"limits":{"max_hosts":5}}}`

func TestValidateTransientFailureEntersGrace(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		// Exactly what Licencia's TransientErrorInterceptor answers during
		// database contention.
		w.Header().Set("Retry-After", "0")
		jsonHandler(http.StatusServiceUnavailable, "Temporarily unavailable, retry shortly")(w, r)
	}))
	defer srv.Close()

	svc := newTestLicenseService(t, srv.URL)
	svc.state = &LicenseState{Tier: models.TierPro, Valid: true, MaxHosts: 5, Features: models.DefaultFeatures(models.TierPro)}

	if err := svc.validate(context.Background(), "LIC-PRO-KEY"); err == nil {
		t.Fatal("a 503 must surface as an error")
	}
	if calls < 2 {
		t.Errorf("expected the transient failure to be retried, saw %d requests", calls)
	}

	state := svc.GetState()
	if state.Tier != models.TierPro || !state.Valid {
		t.Errorf("an outage must not demote a paying customer: tier=%s valid=%v", state.Tier, state.Valid)
	}
	if !state.GracePeriod || state.GracePeriodEnd == nil {
		t.Error("an outage must open a grace window")
	}
}

func TestValidateUnreachableEntersGrace(t *testing.T) {
	srv := httptest.NewServer(jsonHandler(http.StatusOK, validBody))
	url := srv.URL
	srv.Close() // now nothing is listening

	svc := newTestLicenseService(t, url)
	svc.state = &LicenseState{Tier: models.TierEnterprise, Valid: true, MaxHosts: -1, Features: models.DefaultFeatures(models.TierEnterprise)}

	if err := svc.validate(context.Background(), "LIC-ENT"); err == nil {
		t.Fatal("expected an error when Licencia is down")
	}
	state := svc.GetState()
	if state.Tier != models.TierEnterprise || !state.GracePeriod {
		t.Errorf("unreachable Licencia must freeze entitlements in grace, got tier=%s grace=%v", state.Tier, state.GracePeriod)
	}
}

func TestValidateRevokedDemotesToCommunity(t *testing.T) {
	srv := httptest.NewServer(jsonHandler(http.StatusBadRequest, `{"message":"License has been revoked","code":"REVOKED"}`))
	defer srv.Close()

	svc := newTestLicenseService(t, srv.URL)
	svc.state = &LicenseState{Tier: models.TierPro, Valid: true, Features: models.DefaultFeatures(models.TierPro)}

	if err := svc.validate(context.Background(), "LIC-BAD"); err == nil {
		t.Fatal("a revocation must surface as an error")
	}
	state := svc.GetState()
	// `valid` stays true on Community: it means "ConMan may run", not "a
	// licence is present". The demotion is what matters.
	if state.Tier != models.TierCommunity {
		t.Errorf("a revocation is a real verdict and must demote: tier=%s", state.Tier)
	}
	if state.GracePeriod {
		t.Error("a revoked licence must not be kept alive by grace")
	}
	if !strings.Contains(state.Error, "revoked") {
		t.Errorf("error = %q, want it to name the reason", state.Error)
	}
}

func TestValidateSeatExhaustedKeepsTier(t *testing.T) {
	srv := httptest.NewServer(jsonHandler(http.StatusBadRequest, `{"message":"Maximum activations reached","code":"MAX_ACTIVATIONS_REACHED"}`))
	defer srv.Close()

	svc := newTestLicenseService(t, srv.URL)
	svc.state = &LicenseState{Tier: models.TierPro, Valid: true, Features: models.DefaultFeatures(models.TierPro)}

	if err := svc.validate(context.Background(), "LIC-SEATED"); err == nil {
		t.Fatal("expected an error")
	}
	state := svc.GetState()
	// The licence is fine; this machine just could not take a seat. Demoting
	// here would punish a customer for having reinstalled.
	if state.Tier != models.TierPro || !state.SeatBlocked {
		t.Errorf("seat exhaustion must keep the tier and flag the seat: tier=%s seat_blocked=%v", state.Tier, state.SeatBlocked)
	}
	if state.GracePeriod {
		t.Error("seat blocking is not a grace period; the UI must offer Reactivate, not 'wait it out'")
	}
}

func TestValidateAPIKeyRejectedKeepsTier(t *testing.T) {
	srv := httptest.NewServer(jsonHandler(http.StatusUnauthorized, `{"message":"Invalid API key"}`))
	defer srv.Close()

	svc := newTestLicenseService(t, srv.URL)
	svc.state = &LicenseState{Tier: models.TierPro, Valid: true, Features: models.DefaultFeatures(models.TierPro)}

	_ = svc.validate(context.Background(), "LIC-PRO")
	// 401 is about the server's LICENCIA_API_KEY. The customer did nothing
	// wrong and must keep their features, and the operator must be told which
	// knob to turn.
	state := svc.GetState()
	if state.Tier != models.TierPro || !state.GracePeriod {
		t.Errorf("a server credential problem must not demote: tier=%s grace=%v", state.Tier, state.GracePeriod)
	}
	if !strings.Contains(state.Error, "LICENCIA_API_KEY") {
		t.Errorf("error = %q, want it to name LICENCIA_API_KEY", state.Error)
	}
}

func TestValidateSuccessAppliesPlanEntitlements(t *testing.T) {
	srv := httptest.NewServer(jsonHandler(http.StatusOK, validBody))
	defer srv.Close()

	svc := newTestLicenseService(t, srv.URL)
	if err := svc.validate(context.Background(), "LIC-PRO-KEY"); err != nil {
		t.Fatalf("validate: %v", err)
	}

	state := svc.GetState()
	if state.Tier != models.TierPro || !state.Valid {
		t.Fatalf("tier = %s valid = %v", state.Tier, state.Valid)
	}
	if state.MaxHosts != 5 {
		t.Errorf("max_hosts = %d, want the plan's 5", state.MaxHosts)
	}
	if !state.HasFeature("stacks") || !state.HasFeature("alerts") {
		t.Errorf("features = %v, want plan features plus the community baseline", state.Features)
	}
	if state.PlanSlug != "pro" {
		t.Errorf("plan_slug = %q", state.PlanSlug)
	}

	// The cache row is what survives a restart, so the plan must be persisted
	// rather than only held in memory.
	var cache models.LicenseCache
	if err := svc.db.First(&cache).Error; err != nil {
		t.Fatalf("cache not written: %v", err)
	}
	if cache.PlanSlug != "pro" || cache.MaxHosts != 5 {
		t.Errorf("cache = %+v", cache)
	}
}

func TestValidateNotLicensedResponseDemotes(t *testing.T) {
	srv := httptest.NewServer(jsonHandler(http.StatusOK, `{"valid":false,"code":"NOT_FOUND","message":"License not found"}`))
	defer srv.Close()

	svc := newTestLicenseService(t, srv.URL)
	svc.state = &LicenseState{Tier: models.TierPro, Valid: true, Features: models.DefaultFeatures(models.TierPro)}

	if err := svc.validate(context.Background(), "LIC-NOPE"); err == nil {
		t.Fatal("expected an error for a valid=false answer")
	}
	if state := svc.GetState(); state.Tier != models.TierCommunity || state.GracePeriod {
		t.Errorf("a not-found licence must demote without grace: tier=%s grace=%v", state.Tier, state.GracePeriod)
	}
}

func TestCheckSeatDoesNotConsumeActivation(t *testing.T) {
	var seen map[string]interface{}
	var gotAPIKey string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/licenses/actions/validate-key" {
			t.Errorf("unexpected path %q -- the seat read must not call /licenses/validate, which would take the seat", r.URL.Path)
		}
		gotAPIKey = r.Header.Get("x-api-key")
		_ = json.NewDecoder(r.Body).Decode(&seen)
		jsonHandler(http.StatusOK, `{"valid":true,"status":"ACTIVE","license":{"activations":{"used":1,"max":1}}}`)(w, r)
	}))
	defer srv.Close()

	svc := newTestLicenseService(t, srv.URL)
	if err := svc.db.Create(&models.LicenseCache{LicenseKey: "LIC-SEAT", Tier: models.TierPro}).Error; err != nil {
		t.Fatal(err)
	}

	seat, err := svc.CheckSeat(context.Background())
	if err != nil {
		t.Fatalf("CheckSeat: %v", err)
	}
	if seen["key"] != "LIC-SEAT" {
		t.Errorf("request key = %v", seen["key"])
	}
	// The route derives its own proof of possession from the key.
	if fp, _ := seen["fingerprint"].(string); len(fp) != 16 {
		t.Errorf("fingerprint = %v, want the 16 hex character derivation", seen["fingerprint"])
	}
	// The route is anonymous by design: putting the server's API key on a
	// request that does not need it is needless credential exposure.
	if gotAPIKey != "" {
		t.Errorf("x-api-key = %q, want it omitted for the anonymous route", gotAPIKey)
	}
	if seat.Used != 1 || seat.Max != 1 {
		t.Errorf("seat = %+v", seat)
	}
	if seat.Available {
		t.Error("1/1 seats used means no seat is available")
	}
	if !seat.Valid {
		t.Error("the licence reported valid, so the seat status must be valid")
	}
}

func TestOfflineValidateRefusesUnverifiedKey(t *testing.T) {
	svc := NewLicenseService(newFlowTestDB(t))
	svc.client = nil // LICENCIA_URL unset

	// The old code granted Pro to any non-empty key here, which made every
	// paid feature free. Offline entitlements require a previously verified
	// lease.
	if err := svc.offlineValidate("ANYTHING"); err == nil {
		t.Fatal("offline mode must refuse a key it has never verified")
	}
	if state := svc.GetState(); state.Tier != models.TierCommunity {
		// Valid stays true because ConMan still runs, this time as Community.
		t.Errorf("tier = %s, want community", state.Tier)
	}
}

func TestOfflineValidateServesVerifiedLease(t *testing.T) {
	svc := NewLicenseService(newFlowTestDB(t))
	svc.client = nil

	features, _ := json.Marshal(models.DefaultFeatures(models.TierPro))
	leaseEnds := time.Now().Add(24 * time.Hour)
	if err := svc.db.Create(&models.LicenseCache{
		LicenseKey:     "LIC-PRO",
		Tier:           models.TierPro,
		Valid:          true,
		MaxHosts:       10,
		Features:       string(features),
		MachineID:      svc.hwID,
		PlanSlug:       "pro",
		LeaseToken:     "signed-earlier",
		LeaseExpiresAt: &leaseEnds,
		LastValidated:  time.Now(),
	}).Error; err != nil {
		t.Fatal(err)
	}

	if err := svc.offlineValidate("LIC-PRO"); err != nil {
		t.Fatalf("a lease verified earlier must keep entitlements: %v", err)
	}
	state := svc.GetState()
	if state.Tier != models.TierPro || !state.OfflineLease {
		t.Errorf("tier = %s offline_lease = %v", state.Tier, state.OfflineLease)
	}
}

func TestOfflineValidateRejectsForeignMachineLease(t *testing.T) {
	svc := NewLicenseService(newFlowTestDB(t))
	svc.client = nil

	leaseEnds := time.Now().Add(24 * time.Hour)
	if err := svc.db.Create(&models.LicenseCache{
		LicenseKey:     "LIC-PRO",
		Tier:           models.TierPro,
		Valid:          true,
		MachineID:      "some-other-machine",
		LeaseExpiresAt: &leaseEnds,
		Features:       `["stacks"]`,
	}).Error; err != nil {
		t.Fatal(err)
	}

	if err := svc.offlineValidate("LIC-PRO"); err == nil {
		t.Fatal("a lease copied from another install must not unlock features here")
	}
	if state := svc.GetState(); state.Tier != models.TierCommunity {
		t.Errorf("tier = %s, want community", state.Tier)
	}
}

func TestOfflineValidateRejectsExpiredLease(t *testing.T) {
	svc := NewLicenseService(newFlowTestDB(t))
	svc.client = nil

	leaseEnds := time.Now().Add(-time.Hour)
	if err := svc.db.Create(&models.LicenseCache{
		LicenseKey:     "LIC-PRO",
		Tier:           models.TierPro,
		Valid:          true,
		MachineID:      svc.hwID,
		LeaseExpiresAt: &leaseEnds,
		Features:       `["stacks"]`,
	}).Error; err != nil {
		t.Fatal(err)
	}

	if err := svc.offlineValidate("LIC-PRO"); err == nil {
		t.Fatal("an expired lease must not keep entitlements alive indefinitely")
	}
}

func TestGraceExpiryDemotesOnce(t *testing.T) {
	svc := NewLicenseService(newFlowTestDB(t))
	end := time.Now().Add(-time.Minute)
	svc.mu.Lock()
	svc.state = &LicenseState{Tier: models.TierPro, Valid: true, GracePeriod: true, GracePeriodEnd: &end, Features: models.DefaultFeatures(models.TierPro)}
	svc.mu.Unlock()

	svc.demoteExpiredGrace()
	if state := svc.GetState(); state.Tier != models.TierCommunity || state.GracePeriod {
		t.Errorf("expired grace must demote: tier=%s grace=%v", state.Tier, state.GracePeriod)
	}
	// Idempotent: a second pass must not resurrect anything.
	svc.demoteExpiredGrace()
	if state := svc.GetState(); state.Tier != models.TierCommunity {
		t.Errorf("tier = %s after a second demotion pass", state.Tier)
	}
}

func TestUnsignedResponseRefusedWhenVerificationEnabled(t *testing.T) {
	// With verification on, a missing signature is a failure rather than a
	// pass: otherwise stripping the header also strips the check.
	srv := httptest.NewServer(jsonHandler(http.StatusOK, validBody))
	defer srv.Close()

	client, err := NewLicenciaClient(LicenciaClientConfig{
		BaseURL:          srv.URL,
		APIKey:           "k",
		TenantSlug:       "deziss",
		HardwareID:       "hw",
		VerifySignatures: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.Validate(context.Background(), ValidateRequest{Key: "LIC"})
	if err == nil {
		t.Fatal("an unsigned response must be refused")
	}
	if !strings.Contains(err.Error(), "signature") {
		t.Errorf("err = %v, want it to name the signature", err)
	}
}

// TestTamperedSignedResponseRefused signs one body and delivers another. This
// is the case a naive implementation misses by trusting the Digest header
// instead of recomputing it over the bytes it actually received.
func TestTamperedSignedResponseRefused(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	const kid = "test-kid"
	const signedBody = `{"valid":true,"entitlements":{"tier":"community"}}`
	const servedBody = `{"valid":true,"entitlements":{"tier":"enterprise"}}`

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/v1/tenants/") {
			jsonHandler(http.StatusOK, `{"keys":[{"kid":"`+kid+`","kty":"OKP","crv":"Ed25519","x":"`+
				base64.RawURLEncoding.EncodeToString(pub)+`","alg":"EdDSA","use":"sig","status":"ACTIVE"}]}`)(w, r)
			return
		}

		date := time.Now().UTC().Format(http.TimeFormat)
		sum := sha256Sum([]byte(signedBody))
		digest := "sha-256=" + base64.StdEncoding.EncodeToString(sum)

		signingString := "(request-target): post /api/v1/licenses/validate\nhost: " + r.Host +
			"\ndate: " + date + "\ndigest: " + digest
		sig := ed25519.Sign(priv, []byte(signingString))

		w.Header().Set("Date", date)
		w.Header().Set(licenciaDigestHeader, digest)
		w.Header().Set(licenciaSignatureHeader, `keyId="`+kid+`",algorithm="ed25519",`+
			`headers="(request-target) host date digest",signature="`+
			base64.StdEncoding.EncodeToString(sig)+`"`)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(servedBody))
	}))
	defer srv.Close()

	client, err := NewLicenciaClient(LicenciaClientConfig{
		BaseURL:          srv.URL,
		APIKey:           "k",
		TenantSlug:       "deziss",
		HardwareID:       "hw",
		VerifySignatures: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.Validate(context.Background(), ValidateRequest{Key: "LIC"}); err == nil {
		t.Fatal("a body that does not match its signature must be refused")
	}
}

// TestCorrectlySignedResponseAccepted is the control for the test above: the
// same machinery must accept a genuine signature, otherwise the tamper test
// passes for the wrong reason.
func TestCorrectlySignedResponseAccepted(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	const kid = "test-kid"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/v1/tenants/") {
			jsonHandler(http.StatusOK, `{"keys":[{"kid":"`+kid+`","kty":"OKP","crv":"Ed25519","x":"`+
				base64.RawURLEncoding.EncodeToString(pub)+`","alg":"EdDSA","use":"sig","status":"ACTIVE"}]}`)(w, r)
			return
		}

		body := []byte(validBody)
		date := time.Now().UTC().Format(http.TimeFormat)
		digest := "sha-256=" + base64.StdEncoding.EncodeToString(sha256Sum(body))

		signingString := "(request-target): post /api/v1/licenses/validate\nhost: " + r.Host +
			"\ndate: " + date + "\ndigest: " + digest
		sig := ed25519.Sign(priv, []byte(signingString))

		w.Header().Set("Date", date)
		w.Header().Set(licenciaDigestHeader, digest)
		w.Header().Set(licenciaSignatureHeader, `keyId="`+kid+`",algorithm="ed25519",`+
			`headers="(request-target) host date digest",signature="`+
			base64.StdEncoding.EncodeToString(sig)+`"`)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	}))
	defer srv.Close()

	client, err := NewLicenciaClient(LicenciaClientConfig{
		BaseURL:          srv.URL,
		APIKey:           "k",
		TenantSlug:       "deziss",
		HardwareID:       "hw",
		VerifySignatures: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.Validate(context.Background(), ValidateRequest{Key: "LIC"})
	if err != nil {
		t.Fatalf("a genuine signature must be accepted: %v", err)
	}
	if !resp.Valid || resp.Entitlements.Tier != "pro" {
		t.Errorf("resp = %+v", resp)
	}
}
