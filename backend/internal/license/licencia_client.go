package license

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"conman-backend/internal/buildinfo"
)

// Licencia client for the v1 licensing API.
//
// The contract below was verified against the live production deployment
// (licencia.deziss.com) rather than taken from INTEGRATION.md -- that document
// advertises a `nextCheckIn` field that no response has ever contained, so the
// live service is the only trustworthy reference.
//
//	POST {base}/api/v1/licenses/validate     x-api-key   seat is consumed
//	POST {base}/api/v1/licenses/deactivate   x-api-key   releases the seat
//	POST {base}/api/v1/licenses/reactivate   x-api-key   move seat to new hardware
//	POST {base}/api/v1/licenses/actions/validate-key     anonymous, seat-free
//	GET  {base}/api/v1/tenants/{slug}/keys   public JWKS for signature checks
//
// Requests are signed responses, not signed requests: sending
// `Licencia-Accept-Signature: ed25519` makes Licencia answer with HTTP
// Message Signatures (RFC 9421 profile) in `Licencia-Signature` + `Digest`.
// Verifying them is what stops a network position from replaying a forged
// `{"valid":true}`, so it is on by default.

const (
	// licenciaSignatureHeader carries the HTTP Message Signature over the
	// response, covering (request-target) host date digest.
	licenciaSignatureHeader = "Licencia-Signature"
	licenciaDigestHeader    = "Digest"

	// acceptSignatureHeader asks Licencia to sign the response body.
	acceptSignatureHeader = "Licencia-Accept-Signature"

	jwksPathTemplate = "/api/v1/tenants/%s/keys"

	jwksRefreshInterval = 12 * time.Hour
)

// ErrSignatureInvalid means a signed Licencia response did not verify against
// the tenant's published key set. Callers must treat this as "unreachable",
// not "license invalid": the answer we could not authenticate says nothing
// about the licence.
var ErrSignatureInvalid = errors.New("licencia response signature did not verify")

// ValidateRequest is the v1 validate body. Every field name here is a stored
// column on the Licencia side, so appVersion/os actually mean something in the
// licence admin view instead of being decorative.
type ValidateRequest struct {
	Key        string `json:"key"`
	HardwareID string `json:"hardwareId"`
	DeviceName string `json:"deviceName"`
	OS         string `json:"os"`
	AppVersion string `json:"appVersion"`
	MacAddress string `json:"macAddress,omitempty"`
}

// Entitlements is Licencia's resolved entitlement set. `features`/`limits` are
// what a plan-backed licence actually returns; the legacy hand-written blob is
// merged over the top level, which is why Tier/MaxHosts are read separately.
type Entitlements struct {
	Product    string          `json:"product"`
	Tier       string          `json:"tier"`
	Features   map[string]bool `json:"features"`
	Limits     map[string]int  `json:"limits"`
	Metered    map[string]int  `json:"metered,omitempty"`
	SoftLimits []string        `json:"softLimits,omitempty"`

	// Legacy flat-blob keys, kept because licences issued before plan
	// resolution still return them verbatim.
	MaxHosts int `json:"max_hosts"`
	MaxUsers int `json:"max_users"`
}

// LicenciaResponse is the validate/reactivate response.
type LicenciaResponse struct {
	Valid             bool         `json:"valid"`
	LicenseID         string       `json:"licenseId"`
	Fingerprint       string       `json:"fingerprint"`
	Type              string       `json:"type"`
	ExpiresAt         *time.Time   `json:"expiresAt"`
	Product           string       `json:"product"`
	Entitlements      Entitlements `json:"entitlements"`
	LeaseToken        string       `json:"leaseToken"`
	LeaseExpiresAt    *time.Time   `json:"leaseExpiresAt"`
	CheckInInterval   int          `json:"checkInInterval"`
	OnlineGracePeriod int          `json:"onlineGracePeriod"`
	IsCommunity       bool         `json:"isCommunity"`
	Expired           bool         `json:"expired"`

	// Activation is the seat counter, filled in from the seat-free
	// validate-key call when we want to show "2 of 10 machines" without
	// burning an activation.
	Activation *ActivationState `json:"-"`
}

// ActivationState is the seat usage reported by the anonymous validate-key
// route.
type ActivationState struct {
	Used int `json:"used"`
	Max  int `json:"max"`
}

// APIError is a structured Licencia failure. Code is contractual and stable;
// Message is free text that Licencia explicitly reserves the right to change.
type APIError struct {
	Status     int
	Code       string
	Message    string
	RequestID  string
	RetryAfter time.Duration
}

func (e *APIError) Error() string {
	if e.Code != "" {
		return fmt.Sprintf("licencia: %s (%d, code %s)", e.Message, e.Status, e.Code)
	}
	return fmt.Sprintf("licencia: %s (status %d)", e.Message, e.Status)
}

// IsTransient reports whether this failure is Licencia telling us to try
// again rather than a verdict about the licence.
//
// Licencia's TransientErrorInterceptor converts database-level contention
// into `503 + Retry-After: 2` with the body "Temporarily unavailable, retry
// shortly" and deliberately no `code`. Its comment names conman as an expected
// consumer, and the wording is chosen so clients do NOT read it as a revocation.
// Treating it as a denial is what flips paying customers to Community during a
// database blip, so this predicate drives the retry path instead.
func (e *APIError) IsTransient() bool {
	// Status 0 is not an HTTP status at all: it is a transport failure or a
	// response we refused to trust (bad signature). The licence status is
	// unknown, which is exactly the case grace exists for.
	if e.Status == 0 {
		return true
	}
	if e.Status == http.StatusTooManyRequests || e.Status >= 500 {
		return true
	}
	// A 429/5xx with Retry-After is explicit; 503 without it is still transient.
	return e.Status == http.StatusServiceUnavailable
}

// IsSeatExhausted reports the one 4xx that must not demote the tier: the
// licence is fine, this machine just could not take a seat.
func (e *APIError) IsSeatExhausted() bool {
	return e.Code == "MAX_ACTIVATIONS_REACHED"
}

// LicenciaClient talks to the licensing server. It is safe for concurrent use.
type LicenciaClient struct {
	baseURL    string
	apiKey     string
	tenant     string
	hardware   string
	client     *http.Client
	verifySigs bool

	// keyCache holds the tenant's pinned Ed25519 keys.
	mu       sync.Mutex
	keys     map[string]ed25519.PublicKey
	keysAt   time.Time
	keysFrom string // where the pinned set came from, for status reporting
}

// LicenciaClientConfig configures a client.
type LicenciaClientConfig struct {
	BaseURL    string
	APIKey     string
	TenantSlug string
	HardwareID string
	// VerifySignatures refuses responses that are not signed by a pinned
	// tenant key. Only disable it for a local Licencia without a signing key.
	VerifySignatures bool
	HTTPClient       *http.Client
}

// NewLicenciaClient builds a client. BaseURL must be absolute http(s).
func NewLicenciaClient(cfg LicenciaClientConfig) (*LicenciaClient, error) {
	if cfg.BaseURL == "" {
		return nil, errors.New("licencia: base URL is required")
	}
	u, err := url.Parse(strings.TrimRight(cfg.BaseURL, "/"))
	if err != nil {
		return nil, fmt.Errorf("licencia: invalid base URL: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("licencia: unsupported URL scheme %q", u.Scheme)
	}
	if u.Host == "" {
		return nil, errors.New("licencia: base URL has no host")
	}
	httpClient := cfg.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 15 * time.Second}
	}
	return &LicenciaClient{
		baseURL:    u.String(),
		apiKey:     cfg.APIKey,
		tenant:     strings.TrimSpace(cfg.TenantSlug),
		hardware:   cfg.HardwareID,
		client:     httpClient,
		verifySigs: cfg.VerifySignatures,
		keys:       map[string]ed25519.PublicKey{},
	}, nil
}

// Validate claims a seat for hardwareID and returns the resolved entitlements.
// A seat is consumed, so call this on startup and on the check-in interval,
// not on every page load.
func (c *LicenciaClient) Validate(ctx context.Context, req ValidateRequest) (*LicenciaResponse, error) {
	return c.postLicence(ctx, "/api/v1/licenses/validate", req, &req)
}

// Reactivate moves the licence's seat to hardwareID. It takes the same body as
// Validate and is the documented recovery from MAX_ACTIVATIONS_REACHED when
// the machine was legitimately rebuilt.
func (c *LicenciaClient) Reactivate(ctx context.Context, req ValidateRequest) (*LicenciaResponse, error) {
	return c.postLicence(ctx, "/api/v1/licenses/reactivate", req, &req)
}

// Deactivate releases the seat so another machine can take it. Licencia
// answers `200 {"message":"Deactivated"}`; "already deactivated" is reported
// as a non-error so an uninstall stays idempotent.
func (c *LicenciaClient) Deactivate(ctx context.Context, key string) error {
	body := map[string]string{"key": key, "hardwareId": c.hardware}
	payload, _ := json.Marshal(body)

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/api/v1/licenses/deactivate", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	c.decorate(httpReq)

	resp, err := c.client.Do(httpReq)
	if err != nil {
		return &APIError{Status: 0, Message: "network error: " + err.Error()}
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 400 {
		apiErr := parseAPIError(resp, respBody)
		// Already released counts as done.
		if apiErr.Status == http.StatusNotFound || strings.Contains(strings.ToLower(apiErr.Message), "already deactivated") {
			return nil
		}
		return apiErr
	}
	return nil
}

// KeyStatus is the seat-free verdict from the anonymous validate-key route.
type KeyStatus struct {
	Valid       bool             `json:"valid"`
	Code        string           `json:"code"`
	Detail      string           `json:"detail"`
	Expired     bool             `json:"expired"`
	Activations *ActivationState `json:"activations,omitempty"`
	Status      string           `json:"status"`
	Type        string           `json:"type"`
	ExpiresAt   *time.Time       `json:"expiresAt"`
	Product     string           `json:"product"`
}

type validateKeyResponse struct {
	Valid   bool   `json:"valid"`
	Code    string `json:"code"`
	Detail  string `json:"detail"`
	Expired bool   `json:"expired"`
	License *struct {
		Status      string     `json:"status"`
		Type        string     `json:"type"`
		ExpiresAt   *time.Time `json:"expiresAt"`
		ValidFrom   *time.Time `json:"validFrom"`
		Product     string     `json:"product"`
		Activations struct {
			Used int `json:"used"`
			Max  int `json:"max"`
		} `json:"activations"`
	} `json:"license"`
}

// CheckKey answers "is this key good right now?" without consuming a seat and
// without an API key. The proof of possession is sha256(key) truncated to 16
// hex characters; the route is throttled per IP, so treat it as a UI ping, not
// a per-request gate. It carries no entitlements by design -- use Validate for
// those.
func (c *LicenciaClient) CheckKey(ctx context.Context, key string) (*KeyStatus, error) {
	payload, _ := json.Marshal(map[string]interface{}{
		"key":         key,
		"fingerprint": validateKeyFingerprint(key),
		"scope":       map[string]string{"fingerprint": c.hardware},
	})

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/api/v1/licenses/actions/validate-key", bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	if c.verifySigs {
		httpReq.Header.Set(acceptSignatureHeader, "ed25519")
	}

	resp, err := c.client.Do(httpReq)
	if err != nil {
		return nil, &APIError{Status: 0, Message: "network error"}
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 400 {
		return nil, parseAPIError(resp, respBody)
	}
	if err := c.verifyResponse(httpReq, resp, respBody); err != nil {
		return nil, err
	}

	var parsed validateKeyResponse
	if err := json.Unmarshal(respBody, &parsed); err != nil {
		return nil, fmt.Errorf("licencia: unmarshal validate-key: %w", err)
	}

	status := &KeyStatus{Valid: parsed.Valid, Code: parsed.Code, Detail: parsed.Detail, Expired: parsed.Expired}
	if parsed.License != nil {
		status.Status = parsed.License.Status
		status.Type = parsed.License.Type
		status.ExpiresAt = parsed.License.ExpiresAt
		status.Product = parsed.License.Product
		status.Activations = &ActivationState{
			Used: parsed.License.Activations.Used,
			Max:  parsed.License.Activations.Max,
		}
	}
	return status, nil
}

func (c *LicenciaClient) postLicence(ctx context.Context, path string, req ValidateRequest, _ *ValidateRequest) (*LicenciaResponse, error) {
	payload, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	c.decorate(httpReq)
	if c.verifySigs {
		httpReq.Header.Set(acceptSignatureHeader, "ed25519")
	}

	resp, err := c.client.Do(httpReq)
	if err != nil {
		// A transport failure is transient by definition: the licence status
		// is unknown, not false.
		return nil, &APIError{Status: 0, Message: "network error: " + err.Error()}
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 400 {
		return nil, parseAPIError(resp, respBody)
	}
	if err := c.verifyResponse(httpReq, resp, respBody); err != nil {
		return nil, err
	}

	var out LicenciaResponse
	if err := json.Unmarshal(respBody, &out); err != nil {
		return nil, fmt.Errorf("licencia: unmarshal response: %w", err)
	}
	return &out, nil
}

func (c *LicenciaClient) decorate(req *http.Request) {
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if c.apiKey != "" {
		req.Header.Set("x-api-key", c.apiKey)
	}
	req.Header.Set("User-Agent", buildinfo.AppName+"/"+buildinfo.Version)
}

// --- signature verification -------------------------------------------------

// verifyResponse checks the HTTP Message Signature over the response body.
//
// Verification is skipped entirely only when the client was configured without
// it. When enabled, an unsigned response is a failure: silently accepting it
// would mean a MITM that strips the header also strips the verification.
func (c *LicenciaClient) verifyResponse(req *http.Request, resp *http.Response, body []byte) error {
	if !c.verifySigs {
		return nil
	}
	sigHeader := resp.Header.Get(licenciaSignatureHeader)
	if sigHeader == "" {
		return fmt.Errorf("%w: response carried no %s header", ErrSignatureInvalid, licenciaSignatureHeader)
	}

	params := parseSignatureParams(sigHeader)
	keyID := params["keyid"]
	sigB64 := params["signature"]
	algorithm := strings.ToLower(params["algorithm"])
	covered := params["headers"]
	if keyID == "" || sigB64 == "" {
		return fmt.Errorf("%w: signature header is missing keyid or signature", ErrSignatureInvalid)
	}
	if algorithm != "ed25519" {
		return fmt.Errorf("%w: unsupported algorithm %q", ErrSignatureInvalid, algorithm)
	}

	pub, err := c.publicKey(ctxOr(req.Context()), keyID)
	if err != nil {
		return err
	}

	// The signature covers the Digest header value, so the header itself is
	// only trustworthy once it matches the bytes we are about to trust.
	if err := verifyBodyDigestValue(resp.Header.Get(licenciaDigestHeader), body); err != nil {
		return err
	}

	signingString, err := buildSigningString(covered, req, resp, body)
	if err != nil {
		return err
	}

	sig, err := base64.StdEncoding.DecodeString(sigB64)
	if err != nil {
		return fmt.Errorf("%w: signature is not base64: %v", ErrSignatureInvalid, err)
	}
	if !ed25519.Verify(pub, []byte(signingString), sig) {
		return fmt.Errorf("%w: signature over the response did not validate", ErrSignatureInvalid)
	}
	return nil
}

func ctxOr(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

// buildSigningString assembles the RFC 9421 signature base, in the exact order
// Licencia signed, one `name: value` line per covered component.
func buildSigningString(covered string, req *http.Request, resp *http.Response, body []byte) (string, error) {
	if covered == "" {
		covered = "(request-target) host date digest"
	}
	var b strings.Builder
	for i, name := range strings.Fields(covered) {
		if i > 0 {
			b.WriteByte('\n')
		}
		switch strings.ToLower(name) {
		case "(request-target)":
			b.WriteString("(request-target): ")
			b.WriteString(strings.ToLower(req.Method))
			b.WriteByte(' ')
			b.WriteString(req.URL.RequestURI())
		case "host":
			b.WriteString("host: ")
			b.WriteString(req.URL.Host)
		case "date":
			b.WriteString("date: ")
			b.WriteString(resp.Header.Get("Date"))
		case "digest":
			value := resp.Header.Get(licenciaDigestHeader)
			if value == "" {
				return "", fmt.Errorf("%w: digest was covered but no Digest header was sent", ErrSignatureInvalid)
			}
			if err := verifyBodyDigestValue(value, body); err != nil {
				return "", err
			}
			b.WriteString("digest: ")
			b.WriteString(value)
		default:
			b.WriteString(strings.ToLower(name))
			b.WriteString(": ")
			b.WriteString(resp.Header.Get(name))
		}
	}
	return b.String(), nil
}

func sha256Sum(b []byte) []byte {
	sum := sha256.Sum256(b)
	return sum[:]
}

// verifyBodyDigestValue checks a `sha-256=<base64>` Digest header against the
// payload we are about to trust. The signature covers the header value, so
// without this check an attacker who can set headers could sign-over a digest
// of their choosing for a different body.
func verifyBodyDigestValue(header string, body []byte) error {
	if header == "" {
		return fmt.Errorf("%w: no Digest header", ErrSignatureInvalid)
	}
	const prefix = "sha-256="
	if !strings.HasPrefix(strings.ToLower(header), prefix) {
		return fmt.Errorf("%w: unsupported digest algorithm in %q", ErrSignatureInvalid, header)
	}
	want, err := base64.StdEncoding.DecodeString(strings.TrimSpace(header[len(prefix):]))
	if err != nil {
		return fmt.Errorf("%w: digest is not base64: %v", ErrSignatureInvalid, err)
	}
	if !bytes.Equal(want, sha256Sum(body)) {
		return fmt.Errorf("%w: Digest header does not match the payload", ErrSignatureInvalid)
	}
	return nil
}

// parseSignatureParams reads the Structured-Field-ish parameter list Licencia
// emits: keyId="...",algorithm="ed25519",headers="(...) host date digest",signature="...".
func parseSignatureParams(header string) map[string]string {
	out := map[string]string{}
	rest := strings.TrimSpace(header)
	for len(rest) > 0 {
		rest = strings.TrimLeft(rest, ", ")
		if rest == "" {
			break
		}
		eq := strings.Index(rest, "=")
		if eq < 0 {
			break
		}
		key := strings.ToLower(strings.TrimSpace(rest[:eq]))
		rest = strings.TrimSpace(rest[eq+1:])
		var value string
		if strings.HasPrefix(rest, "\"") {
			end := strings.Index(rest[1:], "\"")
			if end < 0 {
				value = rest[1:]
				rest = ""
			} else {
				value = rest[1 : 1+end]
				rest = strings.TrimSpace(rest[1+end+1:])
			}
		} else {
			comma := strings.Index(rest, ",")
			if comma < 0 {
				value = rest
				rest = ""
			} else {
				value = rest[:comma]
				rest = strings.TrimSpace(rest[comma+1:])
			}
		}
		out[key] = value
	}
	return out
}

// publicKey resolves a key id from the pinned tenant key set, refreshing the
// set at most once per interval.
func (c *LicenciaClient) publicKey(ctx context.Context, keyID string) (ed25519.PublicKey, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if key, ok := c.keys[keyID]; ok && time.Since(c.keysAt) < jwksRefreshInterval {
		return key, nil
	}
	if err := c.refreshKeysLocked(ctx); err != nil {
		return nil, err
	}
	key, ok := c.keys[keyID]
	if !ok {
		return nil, fmt.Errorf("%w: key %q is not in the pinned set for tenant %q", ErrSignatureInvalid, keyID, c.tenant)
	}
	return key, nil
}

// refreshKeysLocked fetches the tenant JWKS. Caller holds c.mu.
func (c *LicenciaClient) refreshKeysLocked(ctx context.Context) error {
	if c.tenant == "" {
		return errors.New("licencia: LICENCIA_TENANT_SLUG is required to verify response signatures")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+fmt.Sprintf(jwksPathTemplate, url.PathEscape(c.tenant)), nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")

	resp, err := c.client.Do(req)
	if err != nil {
		return fmt.Errorf("licencia: fetch JWKS: %w", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 400 {
		return fmt.Errorf("licencia: fetch JWKS returned HTTP %d", resp.StatusCode)
	}

	var jwks struct {
		Keys []struct {
			Kid    string `json:"kid"`
			Kty    string `json:"kty"`
			Crv    string `json:"crv"`
			X      string `json:"x"`
			PEM    string `json:"pem"`
			Status string `json:"status"`
		} `json:"keys"`
	}
	if err := json.Unmarshal(body, &jwks); err != nil {
		return fmt.Errorf("licencia: unmarshal JWKS: %w", err)
	}

	fetched := make(map[string]ed25519.PublicKey, len(jwks.Keys))
	for _, k := range jwks.Keys {
		pub, err := ed25519FromJWK(k.X, k.PEM, k.Kty, k.Crv)
		if err != nil {
			continue // one unusable entry must not discard the whole set
		}
		if k.Kid != "" {
			fetched[k.Kid] = pub
		}
	}
	if len(fetched) == 0 {
		return errors.New("licencia: JWKS contained no usable Ed25519 keys")
	}

	c.keys = fetched
	c.keysAt = time.Now()
	c.keysFrom = c.baseURL + fmt.Sprintf(jwksPathTemplate, c.tenant)
	return nil
}

// PinKeys installs a trusted key set out of band, for air-gapped installs that
// can never reach the JWKS endpoint.
func (c *LicenciaClient) PinKeys(keys map[string]ed25519.PublicKey, source string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.keys = keys
	c.keysAt = time.Now()
	c.keysFrom = source
}

func ed25519FromJWK(x, pemBlock, kty, crv string) (ed25519.PublicKey, error) {
	if strings.EqualFold(kty, "OKP") && strings.EqualFold(crv, "Ed25519") && x != "" {
		raw, err := base64.RawURLEncoding.DecodeString(x)
		if err == nil && len(raw) == ed25519.PublicKeySize {
			return ed25519.PublicKey(raw), nil
		}
	}
	if pemBlock != "" {
		block, _ := pem.Decode([]byte(pemBlock))
		if block == nil {
			return nil, errors.New("no PEM block")
		}
		key, err := x509.ParsePKIXPublicKey(block.Bytes)
		if err != nil {
			return nil, err
		}
		if ed, ok := key.(ed25519.PublicKey); ok {
			return ed, nil
		}
		return nil, errors.New("PEM is not an Ed25519 key")
	}
	return nil, errors.New("no usable key material")
}

// --- error parsing ----------------------------------------------------------

// validateKeyFingerprint derives the proof of possession the anonymous
// validate-key route requires: the first 8 bytes of sha256(key), hex encoded.
// It is deliberately not the hardware id -- the route answers "is this key
// valid" for whoever can prove knowledge of it.
func validateKeyFingerprint(key string) string {
	sum := sha256.Sum256([]byte(key))
	return fmt.Sprintf("%x", sum[:8])
}

func parseAPIError(resp *http.Response, body []byte) *APIError {
	out := &APIError{Status: resp.StatusCode, RequestID: resp.Header.Get("X-Request-Id")}

	var doc struct {
		StatusCode int         `json:"statusCode"`
		Error      string      `json:"error"`
		Code       string      `json:"code"`
		Message    interface{} `json:"message"`
	}
	if err := json.Unmarshal(body, &doc); err == nil {
		out.Code = doc.Code
		switch v := doc.Message.(type) {
		case string:
			out.Message = v
		case []interface{}:
			// Validation failures arrive as an array of constraint strings.
			parts := make([]string, 0, len(v))
			for _, item := range v {
				if s, ok := item.(string); ok {
					parts = append(parts, s)
				}
			}
			out.Message = strings.Join(parts, "; ")
		}
	}
	if out.Message == "" {
		out.Message = http.StatusText(resp.StatusCode)
	}
	if ra := resp.Header.Get("Retry-After"); ra != "" {
		if secs, err := strconv.ParseFloat(ra, 64); err == nil && secs > 0 {
			out.RetryAfter = time.Duration(secs * float64(time.Second))
		}
	}
	return out
}
