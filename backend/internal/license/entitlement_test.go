package license

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"conman-backend/internal/models"
)

// Entitlement resolution is the revenue model. These cases pin the two
// decisions that were wrong before and are invisible in a code review:
// an unknown-but-paid plan slug must NOT collapse to Community, and an absent
// max_hosts limit must read as unlimited rather than zero.

func TestTierForPlanSlug(t *testing.T) {
	cases := []struct {
		slug string
		want models.LicenseTier
	}{
		{"", models.TierCommunity},
		{"community", models.TierCommunity},
		{"free", models.TierCommunity},
		{"conman-community", models.TierCommunity},
		{"pro", models.TierPro},
		{"conman-pro", models.TierPro},
		{"PRO", models.TierPro},
		{" enterprise ", models.TierEnterprise},
		// The live conman licence reports tier "conman-owner". The old mapper
		// only matched "pro"/"enterprise" and silently downgraded it.
		{"conman-owner", models.TierEnterprise},
		{"acme-partner-2026", models.TierEnterprise},
		{"lifetime-founder", models.TierEnterprise},
	}
	for _, tc := range cases {
		if got := tierForPlanSlug(tc.slug); got != tc.want {
			t.Errorf("tierForPlanSlug(%q) = %s, want %s", tc.slug, got, tc.want)
		}
	}
}

func TestResolveEntitlementsPrecedence(t *testing.T) {
	t.Run("plan limits override tier defaults", func(t *testing.T) {
		resp := &LicenciaResponse{Entitlements: Entitlements{
			Tier:   "pro",
			Limits: map[string]int{"max_hosts": 25, "max_users": 50},
		}}
		tier, maxHosts, _, limits := resolveEntitlements(resp, "pro")
		if tier != models.TierPro {
			t.Errorf("tier = %s", tier)
		}
		if maxHosts != 25 {
			t.Errorf("max_hosts = %d, want 25 (plan limit beats the tier default of 10)", maxHosts)
		}
		if limits["max_users"] != 50 {
			t.Errorf("max_users = %d, want 50", limits["max_users"])
		}
	})

	t.Run("absent max_hosts means unlimited", func(t *testing.T) {
		// Licencia omits null limits entirely, so enterprise arrives with no
		// max_hosts key. Reading that as 0 would lock a paying customer out of
		// adding a second host.
		resp := &LicenciaResponse{Entitlements: Entitlements{Tier: "enterprise"}}
		_, maxHosts, _, _ := resolveEntitlements(resp, "enterprise")
		if maxHosts != -1 {
			t.Errorf("max_hosts = %d, want -1 (unlimited)", maxHosts)
		}
	})

	t.Run("explicit zero is unlimited", func(t *testing.T) {
		resp := &LicenciaResponse{Entitlements: Entitlements{
			Tier:   "conman-owner",
			Limits: map[string]int{"max_hosts": 0},
		}}
		_, maxHosts, _, _ := resolveEntitlements(resp, "conman-owner")
		if maxHosts != -1 {
			t.Errorf("max_hosts = %d, want -1 (0 is how Licencia encodes unlimited)", maxHosts)
		}
	})

	t.Run("legacy flat blob is honoured", func(t *testing.T) {
		resp := &LicenciaResponse{Entitlements: Entitlements{
			Tier:     "pro",
			MaxHosts: 3,
		}}
		_, maxHosts, _, _ := resolveEntitlements(resp, "pro")
		if maxHosts != 3 {
			t.Errorf("max_hosts = %d, want 3", maxHosts)
		}
	})

	t.Run("plan features win but the free baseline survives", func(t *testing.T) {
		// A plan editor that forgets `alerts` must not leave a paid customer
		// unable to receive an alert at all.
		resp := &LicenciaResponse{Entitlements: Entitlements{
			Tier:     "pro",
			Features: map[string]bool{"sso": true, "audit_logs": false, "stacks": true},
		}}
		_, _, features, _ := resolveEntitlements(resp, "pro")
		if !hasFeatureList(features, "sso") || !hasFeatureList(features, "stacks") {
			t.Errorf("granted plan features missing: %v", features)
		}
		if hasFeatureList(features, "audit_logs") {
			t.Errorf("a feature explicitly set false must not be granted: %v", features)
		}
		if !hasFeatureList(features, "alerts") {
			t.Errorf("community baseline must remain granted: %v", features)
		}
	})

	t.Run("empty feature map falls back to tier defaults", func(t *testing.T) {
		// The live conman-owner licence currently returns features:{} because
		// its plan has no entitlement rows. Treating that as "no features" would
		// strip every capability from a working licence.
		resp := &LicenciaResponse{Entitlements: Entitlements{Tier: "enterprise", Features: map[string]bool{}}}
		_, _, features, _ := resolveEntitlements(resp, "enterprise")
		if !hasFeatureList(features, "rbac") {
			t.Errorf("tier defaults should apply when the plan names no features, got %v", features)
		}
	})
}

func hasFeatureList(list []string, want string) bool {
	for _, f := range list {
		if f == want {
			return true
		}
	}
	return false
}

func TestParseSignatureParams(t *testing.T) {
	// Captured verbatim from the live service. The leading comma between
	// parameters is what a naive parser gets wrong: every key after the first
	// arrives as ",algorithm" and lookup silently fails.
	header := `keyId="ef3f706f-639e-43ae-9a2a-5afef59cf607",algorithm="ed25519",headers="(request-target) host date digest",signature="zNo/SluN53FmYxcIvM1Yt4KjNxDZ41RnxRrIEshtrRN2vynGcZa+uRmhD8Si9U1Ri0QNsVBtBIo0sLXR7od4Bg=="`

	params := parseSignatureParams(header)
	if params["keyid"] != "ef3f706f-639e-43ae-9a2a-5afef59cf607" {
		t.Errorf("keyid = %q", params["keyid"])
	}
	if params["algorithm"] != "ed25519" {
		t.Errorf("algorithm = %q (leading comma must be stripped)", params["algorithm"])
	}
	if params["headers"] != "(request-target) host date digest" {
		t.Errorf("headers = %q", params["headers"])
	}
	if params["signature"] == "" || params["signature"][0] != 'z' {
		t.Errorf("signature = %q", params["signature"])
	}
}

func TestEd25519FromJWK(t *testing.T) {
	// The live JWKS publishes both `x` (base64url) and `pem`.
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	fromX, err := ed25519FromJWK(base64RawURL(pub), "", "OKP", "Ed25519")
	if err != nil {
		t.Fatalf("x claim: %v", err)
	}
	if !fromX.Equal(pub) {
		t.Error("x claim did not decode to the same key")
	}

	pemBlock := pemEncode(pub)
	fromPEM, err := ed25519FromJWK("", pemBlock, "OKP", "Ed25519")
	if err != nil {
		t.Fatalf("pem: %v", err)
	}
	if !fromPEM.Equal(pub) {
		t.Error("pem did not decode to the same key")
	}

	if _, err := ed25519FromJWK("!!!", "", "OKP", "Ed25519"); err == nil {
		t.Error("garbage x must fail")
	}
	if _, err := ed25519FromJWK("", "not pem", "OKP", "Ed25519"); err == nil {
		t.Error("garbage pem must fail")
	}
}

func TestAPIErrorClassification(t *testing.T) {
	cases := []struct {
		name      string
		err       APIError
		transient bool
		seat      bool
	}{
		{name: "503 with retry-after", err: APIError{Status: 503, RetryAfter: 2 * time.Second}, transient: true},
		{name: "500", err: APIError{Status: 500}, transient: true},
		{name: "429", err: APIError{Status: 429}, transient: true},
		{name: "transport failure", err: APIError{Status: 0}, transient: true},
		{name: "seat exhausted", err: APIError{Status: 400, Code: "MAX_ACTIVATIONS_REACHED"}, seat: true},
		{name: "revoked", err: APIError{Status: 404, Code: "REVOKED"}},
		{name: "bad api key", err: APIError{Status: 401}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.err.IsTransient(); got != tc.transient {
				t.Errorf("IsTransient = %v, want %v", got, tc.transient)
			}
			if got := tc.err.IsSeatExhausted(); got != tc.seat {
				t.Errorf("IsSeatExhausted = %v, want %v", got, tc.seat)
			}
		})
	}
}

func TestParseAPIError(t *testing.T) {
	t.Run("validation array", func(t *testing.T) {
		resp := &http.Response{StatusCode: 400, Header: http.Header{"X-Request-Id": []string{"req_1"}}}
		err := parseAPIError(resp, []byte(`{"statusCode":400,"message":["key must be a string","hardwareId is required"]}`))
		if err.Message != "key must be a string; hardwareId is required" {
			t.Errorf("message = %q", err.Message)
		}
		if err.RequestID != "req_1" {
			t.Errorf("request id should be captured for correlation with Licencia, got %q", err.RequestID)
		}
	})

	t.Run("structured code and retry-after", func(t *testing.T) {
		resp := &http.Response{StatusCode: 400, Header: http.Header{}}
		err := parseAPIError(resp, []byte(`{"message":"Maximum activations reached","code":"MAX_ACTIVATIONS_REACHED"}`))
		if err.Code != "MAX_ACTIVATIONS_REACHED" {
			t.Errorf("code = %q", err.Code)
		}
		if !err.IsSeatExhausted() {
			t.Error("seat exhaustion must be recognised from the code, not the message")
		}
	})

	t.Run("empty body", func(t *testing.T) {
		// Deactivate with an unknown hardwareId answers 400 with no body at all.
		resp := &http.Response{StatusCode: 400, Header: http.Header{}}
		err := parseAPIError(resp, nil)
		if err.Message == "" {
			t.Error("a status fallback is required so logs are not blank")
		}
	})
}

func TestDescribeInvalidCode(t *testing.T) {
	for code, want := range map[string]string{
		"REVOKED":       "License has been revoked.",
		"EXPIRED":       "License has expired.",
		"SUSPENDED":     "License is suspended.",
		"NOT_YET_VALID": "License is not valid yet.",
		"OVERDUE":       "License payment is overdue.",
	} {
		if got := describeInvalidCode(&APIError{Status: 400, Code: code}); got != want {
			t.Errorf("%s -> %q, want %q", code, got, want)
		}
	}
}

func TestParseFeaturesAndLimits(t *testing.T) {
	if got := parseFeatures(`["a","b"]`); len(got) != 2 {
		t.Errorf("parseFeatures = %v", got)
	}
	if got := parseFeatures("garbage"); len(got) != 0 {
		t.Errorf("corrupt cache must degrade to no features, not panic: %v", got)
	}
	limits := parseLimits(`{"max_hosts":5}`)
	if limits["max_hosts"] != 5 {
		t.Errorf("parseLimits = %v", limits)
	}
	if parseLimits("") != nil {
		t.Error("empty limits should be nil, meaning 'no numeric entitlements'")
	}
}

func TestMergeFeaturesDeduplicates(t *testing.T) {
	got := mergeFeatures([]string{"alerts", "api"}, []string{"api", "sso", ""})
	if len(got) != 3 {
		t.Errorf("mergeFeatures = %v, want 3 unique entries", got)
	}
	for _, f := range got {
		if f == "" {
			t.Error("empty feature must be dropped")
		}
	}
}

func TestClampGrace(t *testing.T) {
	cases := []struct{ hours, want time.Duration }{
		{0, defaultGraceHours * time.Hour}, // never told -> the documented default
		{1, 24 * time.Hour},                // a 1 h window would demote on one flaky hour
		{168, 168 * time.Hour},             // the live conman licence's value passes through
		{24 * 30, 14 * 24 * time.Hour},     // capped at two weeks
	}
	for _, tc := range cases {
		if got := clampGrace(tc.hours * time.Hour); got != tc.want {
			t.Errorf("clampGrace(%dh) = %v, want %v", tc.hours, got, tc.want)
		}
	}
}

func TestClampInterval(t *testing.T) {
	if got := clampInterval(0); got != defaultRevalidateInterval {
		t.Errorf("zero interval = %v, want the default", got)
	}
	if got := clampInterval(time.Minute); got != minRevalidateInterval {
		t.Errorf("1m = %v, want the floor", got)
	}
	if got := clampInterval(30 * 24 * time.Hour); got != maxRevalidateInterval {
		t.Errorf("30d = %v, want the ceiling", got)
	}
}

// TestValidateKeyFingerprint pins the proof-of-possession derivation. The live
// route rejects any other value, and it is easy to get wrong (wrong length,
// wrong encoding).
func TestValidateKeyFingerprint(t *testing.T) {
	// sha256 of the key, first 8 bytes hex = 16 characters.
	if got := validateKeyFingerprint("test"); got != "9f86d081884c7d65" {
		t.Errorf("fingerprint = %q", got)
	}
	if len(validateKeyFingerprint("anything")) != 16 {
		t.Errorf("fingerprint must be 16 hex characters")
	}
}

// TestJWKSKidResolution drives the real keyset fetch so the JWKS path, the
// tenant slug and the kid lookup are exercised together.
func TestJWKSKidResolution(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/tenants/deziss/keys" {
			t.Errorf("unexpected JWKS path %q — the tenant slug is not derivable from the product slug", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"keys": []map[string]interface{}{{
				"kid": "kid-1", "kty": "OKP", "crv": "Ed25519",
				"x": base64RawURL(pub), "alg": "EdDSA", "use": "sig", "status": "ACTIVE",
			}},
		})
	}))
	defer srv.Close()

	client, err := NewLicenciaClient(LicenciaClientConfig{
		BaseURL: srv.URL, APIKey: "k", TenantSlug: "deziss", VerifySignatures: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	got, err := client.publicKey(t.Context(), "kid-1")
	if err != nil {
		t.Fatalf("publicKey: %v", err)
	}
	if !got.Equal(pub) {
		t.Error("resolved key mismatch")
	}

	if _, err := client.publicKey(t.Context(), "unknown-kid"); err == nil {
		t.Error("an unpinned kid must be refused, not trusted")
	}
}

func TestPinKeysOverridesFetch(t *testing.T) {
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	client, _ := NewLicenciaClient(LicenciaClientConfig{BaseURL: "http://127.0.0.1:1", TenantSlug: "x", VerifySignatures: true})
	client.PinKeys(map[string]ed25519.PublicKey{"pinned": pub}, "test")

	got, err := client.publicKey(t.Context(), "pinned")
	if err != nil {
		t.Fatalf("pinned key should be usable without any network: %v", err)
	}
	if !got.Equal(pub) {
		t.Error("pinned key mismatch")
	}
}
