package license

import (
	"context"
	"crypto/ed25519"
	"os"
	"testing"
	"time"

	"conman-backend/internal/service"
)

// Live smoke test against a real Licencia deployment. Skipped unless both
// LICENCIA_LIVE_URL and LICENCIA_LIVE_KEY are set, so `go test ./...` stays
// hermetic and offline.
//
// It is deliberately end-to-end rather than a recorded fixture: this client
// pins a contract (HTTP Message Signatures, the JWKS tenant slug, the lease
// claims) that has no other enforcement, and every assumption in it was
// discovered by probing the live service. A fixture would only prove the code
// agrees with itself.
//
// Note that Validate consumes a licence seat. The test releases it again.
//
//	LICENCIA_LIVE_URL=https://licencia.deziss.com \
//	LICENCIA_LIVE_KEY=LIC-... \
//	LICENCIA_LIVE_API_KEY=lic_live_... \
//	go test ./internal/license -run Live -v
func liveConfig(t *testing.T) (baseURL, key, apiKey string) {
	t.Helper()
	baseURL = os.Getenv("LICENCIA_LIVE_URL")
	key = os.Getenv("LICENCIA_LIVE_KEY")
	apiKey = os.Getenv("LICENCIA_LIVE_API_KEY")
	if baseURL == "" || key == "" || apiKey == "" {
		t.Skip("set LICENCIA_LIVE_URL, LICENCIA_LIVE_KEY and LICENCIA_LIVE_API_KEY to run live tests")
	}
	return baseURL, key, apiKey
}

func newLiveClient(t *testing.T, baseURL, apiKey, tenant string) *LicenciaClient {
	t.Helper()
	client, err := NewLicenciaClient(LicenciaClientConfig{
		BaseURL:          baseURL,
		APIKey:           apiKey,
		TenantSlug:       tenant,
		HardwareID:       GenerateFingerprint(),
		VerifySignatures: true,
		HTTPClient:       service.NewOutboundHTTPClient(20 * time.Second),
	})
	if err != nil {
		t.Fatalf("NewLicenciaClient: %v", err)
	}
	return client
}

func TestLiveCheckKeyIsSeatFree(t *testing.T) {
	baseURL, key, apiKey := liveConfig(t)
	client := newLiveClient(t, baseURL, apiKey, liveTenant(t))

	status, err := client.CheckKey(context.Background(), key)
	if err != nil {
		t.Fatalf("CheckKey: %v", err)
	}
	t.Logf("code=%s status=%s type=%s activations=%+v", status.Code, status.Status, status.Type, status.Activations)
	if !status.Valid {
		t.Errorf("expected the live test key to be valid, got code=%s detail=%s", status.Code, status.Detail)
	}
	if status.Activations == nil {
		t.Error("expected activations to be reported")
	}
}

func TestLiveValidateVerifiesSignature(t *testing.T) {
	baseURL, key, apiKey := liveConfig(t)
	client := newLiveClient(t, baseURL, apiKey, liveTenant(t))
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	resp, err := client.Validate(ctx, ValidateRequest{
		Key:        key,
		HardwareID: client.hardware,
		DeviceName: HostnameForLicense(),
		OS:         runtimeOS(),
		AppVersion: "livetest",
	})
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
	// Reaching this line at all means the response signature verified against
	// the tenant JWKS and the Digest header matched the body.
	t.Logf("valid=%v plan=%q product=%q lease=%v checkIn=%dh grace=%dh",
		resp.Valid, resp.Entitlements.Tier, resp.Product, resp.LeaseToken != "", resp.CheckInInterval, resp.OnlineGracePeriod)

	if !resp.Valid {
		t.Fatal("expected valid=true")
	}
	if resp.LeaseToken == "" {
		t.Error("expected a lease token for an online licence")
	}

	// Release the seat so the deployment under test can still activate; a
	// single-seat licence that this probe holds hostage breaks the real server.
	t.Cleanup(func() {
		cleanCtx, cancelClean := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancelClean()
		if err := client.Deactivate(cleanCtx, key); err != nil {
			t.Logf("cleanup Deactivate: %v", err)
		}
	})
}

func TestLiveTamperedSignatureIsRejected(t *testing.T) {
	baseURL, key, apiKey := liveConfig(t)
	client := newLiveClient(t, baseURL, apiKey, liveTenant(t))
	t.Cleanup(func() {
		cleanCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if err := client.Deactivate(cleanCtx, key); err != nil {
			t.Logf("cleanup Deactivate: %v", err)
		}
	})

	// Point the same client at the JWKS of a tenant that does not exist. The
	// response still arrives and still says valid:true; only verification can
	// stop it. This is the whole reason the feature is on by default.
	client.tenant = "conman-does-not-exist"
	client.keys = map[string]ed25519.PublicKey{}

	_, err := client.Validate(context.Background(), ValidateRequest{
		Key:        key,
		HardwareID: client.hardware,
		DeviceName: HostnameForLicense(),
		OS:         runtimeOS(),
		AppVersion: "livetest",
	})
	if err == nil {
		t.Fatal("expected verification to fail when the key cannot be resolved")
	}
	t.Logf("correctly rejected: %v", err)
}

func liveTenant(t *testing.T) string {
	t.Helper()
	if v := os.Getenv("LICENCIA_LIVE_TENANT"); v != "" {
		return v
	}
	return "deziss"
}
