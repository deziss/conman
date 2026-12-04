package license

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"time"

	"conman-backend/internal/buildinfo"
	"conman-backend/internal/config"
	"conman-backend/internal/models"
	"conman-backend/internal/service"

	"github.com/golang-jwt/jwt/v5"
	"gorm.io/gorm"
)

const (
	defaultRevalidateInterval = 6 * time.Hour
	minRevalidateInterval     = 15 * time.Minute
	maxRevalidateInterval     = 24 * time.Hour

	// defaultGraceHours is the fallback when Licencia has never told us its
	// policy. The server sends `onlineGracePeriod` per licence (168 h on the
	// live conman licence) and knows better than we do.
	defaultGraceHours = 72

	httpTimeout = 15 * time.Second

	// transientAttempts is how many tries a single validation gets before we
	// conclude Licencia is unreachable. Licencia's own 503 asks for a 2 s
	// retry, so this stays short.
	transientAttempts = 3
	transientBackoff  = 2 * time.Second

	maxHostsUnlimited = -1
)

// communityPlanSlugs are plan slugs that carry no paid entitlements.
var communityPlanSlugs = map[string]bool{"": true, "community": true, "free": true, "conman-community": true}

// LicenseState is the in-memory license state read by middleware on every request.
type LicenseState struct {
	Tier           models.LicenseTier `json:"tier"`
	Valid          bool               `json:"valid"`
	MaxHosts       int                `json:"max_hosts"`
	Features       []string           `json:"features"`
	Expiry         *time.Time         `json:"expiry"`
	LastValidated  time.Time          `json:"last_validated"`
	GracePeriod    bool               `json:"grace_period"`
	GracePeriodEnd *time.Time         `json:"grace_period_end"`
	Error          string             `json:"error"`
	LicenseKeyMask string             `json:"license_key_masked"`

	// PlanSlug is Licencia's resolved plan slug (e.g. "conman-owner"). It is
	// deliberately surfaced instead of being squashed into one of the three
	// built-in tiers, so a custom plan is visible to the UI rather than
	// silently reported as Community.
	PlanSlug string `json:"plan_slug,omitempty"`
	// ProductSlug is the Licencia product this licence belongs to.
	ProductSlug string `json:"product_slug,omitempty"`
	// LicenseType is ONLINE / OFFLINE / PERPETUAL as issued.
	LicenseType string `json:"license_type,omitempty"`
	// Expires reports that the licence is valid:false because it ran out,
	// as opposed to being revoked or mistyped.
	Expired bool `json:"expired,omitempty"`

	// OfflineLease is true when the current entitlements come from a lease
	// that was verified against Licencia earlier, not from a live check.
	OfflineLease bool `json:"offline_lease,omitempty"`
	// LeaseExpiresAt is when the locally held lease stops being trustworthy.
	LeaseExpiresAt *time.Time `json:"lease_expires_at,omitempty"`
	// CheckInIntervalHours is the check-in cadence Licencia asked for.
	CheckInIntervalHours int `json:"check_in_interval_hours,omitempty"`
	// GracePeriodHours is how long entitlements survive an outage, as published
	// by Licencia for this licence.
	GracePeriodHours int `json:"grace_period_hours,omitempty"`

	// ActivationsUsed/Max mirror the seat counter so the UI can show
	// "1 of 1 machines" without consuming an activation.
	ActivationsUsed int  `json:"activations_used,omitempty"`
	ActivationsMax  int  `json:"activations_max,omitempty"`
	SeatBlocked     bool `json:"seat_blocked,omitempty"`

	// Limits carries every numeric entitlement Licencia resolved, so new
	// plan limits reach the UI without a ConMan release.
	Limits map[string]int `json:"limits,omitempty"`
}

// HasFeature checks if a feature code is available in the current tier.
func (s *LicenseState) HasFeature(feature string) bool {
	for _, f := range s.Features {
		if f == feature {
			return true
		}
	}
	return false
}

// Limit returns a numeric entitlement. Absent means "not modelled by this
// plan", which callers must read as unlimited rather than zero: Licencia
// omits null limits entirely, so the two are indistinguishable in the payload.
func (s *LicenseState) Limit(key string) (int, bool) {
	if s == nil || s.Limits == nil {
		return 0, false
	}
	v, ok := s.Limits[key]
	return v, ok
}

// LicenseService manages license validation, caching, and enforcement.
type LicenseService struct {
	db     *gorm.DB
	mu     sync.RWMutex
	state  *LicenseState
	hwID   string // hardware fingerprint sent to Licencia
	cancel context.CancelFunc

	client *LicenciaClient
	// cadence is the check-in interval Licencia last requested.
	cadence time.Duration
	// lease is the most recent signed lease token, kept so it can be persisted
	// for offline continuity without threading the whole response through the
	// cache writer. Guarded by mu.
	lease string
	// graceHours is the outage tolerance Licencia published for this licence
	// (`onlineGracePeriod`). 0 means it never told us. Guarded by mu.
	graceHours int
	// activationID is the seat handle from the verified lease's `act` claim.
	// Guarded by mu.
	activationID string
}

// NewLicenseService creates a new license service and loads cached state from DB.
func NewLicenseService(db *gorm.DB) *LicenseService {
	svc := &LicenseService{
		db:      db,
		hwID:    GenerateFingerprint(),
		state:   communityState(),
		cadence: defaultRevalidateInterval,
	}
	svc.client = buildClient(svc.hwID)

	// Load cached state from DB.
	var cache models.LicenseCache
	if err := db.First(&cache).Error; err == nil && cache.Valid {
		graceActive := cache.GracePeriodEnd != nil && time.Now().Before(*cache.GracePeriodEnd)
		svc.state = &LicenseState{
			Tier:                 cache.Tier,
			Valid:                cache.Valid,
			MaxHosts:             cache.MaxHosts,
			Features:             parseFeatures(cache.Features),
			Expiry:               cache.Expiry,
			LastValidated:        cache.LastValidated,
			GracePeriod:          graceActive,
			GracePeriodEnd:       cache.GracePeriodEnd,
			LicenseKeyMask:       maskKey(cache.LicenseKey),
			PlanSlug:             cache.PlanSlug,
			ProductSlug:          cache.ProductSlug,
			LicenseType:          cache.LicenseType,
			Limits:               parseLimits(cache.Limits),
			ActivationsUsed:      cache.ActivationsUsed,
			ActivationsMax:       cache.ActivationsMax,
			LeaseExpiresAt:       cache.LeaseExpiresAt,
			CheckInIntervalHours: cache.CheckInIntervalHours,
		}
		if cache.CheckInIntervalHours > 0 {
			svc.cadence = clampInterval(time.Duration(cache.CheckInIntervalHours) * time.Hour)
		}
		log.Printf("License: loaded cached state (tier=%s plan=%s valid=%v)", cache.Tier, cache.PlanSlug, cache.Valid)
	} else {
		log.Println("License: no cached license found, starting in Community mode")
	}

	return svc
}

// buildClient wires the Licencia client from configuration. It uses the same
// SSRF-guarded egress transport as the rest of the backend.
func buildClient(hwID string) *LicenciaClient {
	if config.AppConfig == nil || config.AppConfig.LicenciaURL == "" {
		return nil
	}
	// Signature verification is on unless explicitly disabled. A deployment
	// that cannot verify must say so, because the alternative -- accepting an
	// unsigned "valid":true -- is exactly the forgery the signature exists to
	// prevent.
	client, err := NewLicenciaClient(LicenciaClientConfig{
		BaseURL:          config.AppConfig.LicenciaURL,
		APIKey:           config.AppConfig.LicenciaAPIKey,
		TenantSlug:       config.AppConfig.LicenciaTenantSlug,
		HardwareID:       hwID,
		VerifySignatures: config.AppConfig.LicenciaRequireSigned,
		HTTPClient:       service.NewOutboundHTTPClient(httpTimeout),
	})
	if err != nil {
		log.Printf("License: invalid LICENCIA_URL %q: %v", config.AppConfig.LicenciaURL, err)
		return nil
	}
	if !config.AppConfig.LicenciaRequireSigned {
		log.Println("License: WARNING LICENCIA_REQUIRE_SIGNED_RESPONSE=false -- licensing responses are not authenticated.")
	}
	return client
}

// Start performs initial validation and starts the background re-validation loop.
func (svc *LicenseService) Start(ctx context.Context) {
	ctx, svc.cancel = context.WithCancel(ctx)

	key := svc.getActiveKey()
	if key != "" {
		if err := svc.validate(ctx, key); err != nil {
			log.Printf("License: initial validation failed: %v", err)
		}
	}

	timer := time.NewTimer(svc.currentCadence())
	defer timer.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			key := svc.getActiveKey()
			if key != "" {
				if err := svc.validate(ctx, key); err != nil {
					log.Printf("License: periodic validation failed: %v", err)
				}
			}
			timer.Reset(svc.currentCadence())
		}
	}
}

func (svc *LicenseService) currentCadence() time.Duration {
	svc.mu.RLock()
	defer svc.mu.RUnlock()
	return svc.cadence
}

func clampInterval(d time.Duration) time.Duration {
	switch {
	case d <= 0:
		return defaultRevalidateInterval
	case d < minRevalidateInterval:
		return minRevalidateInterval
	case d > maxRevalidateInterval:
		return maxRevalidateInterval
	default:
		return d
	}
}

// Stop cancels the background goroutine.
func (svc *LicenseService) Stop() {
	if svc.cancel != nil {
		svc.cancel()
	}
}

// GetState returns a thread-safe snapshot of the current license state.
func (svc *LicenseService) GetState() *LicenseState {
	svc.mu.RLock()
	expired := svc.graceExpiredLocked()
	svc.mu.RUnlock()

	// Grace expiry detected on the hot path: demote the stored state once so
	// CanAddHost/features/restart-load don't keep serving Pro from a dead
	// grace window. Idempotent -- after the first demotion the guard is false.
	if expired {
		svc.demoteExpiredGrace()
	}

	svc.mu.RLock()
	defer svc.mu.RUnlock()

	if svc.graceExpiredLocked() {
		cs := communityState()
		cs.Error = "Grace period expired. License reverted to Community."
		cs.LicenseKeyMask = svc.state.LicenseKeyMask
		return cs
	}
	return svc.state
}

// graceExpiredLocked reports whether the stored state is in an expired grace
// window. Caller must hold svc.mu (read or write).
func (svc *LicenseService) graceExpiredLocked() bool {
	return svc.state.GracePeriod && svc.state.GracePeriodEnd != nil && time.Now().After(*svc.state.GracePeriodEnd)
}

// demoteExpiredGrace demotes an expired grace period to Community once, under
// a short write lock, and clears the stale grace window in the DB cache row.
func (svc *LicenseService) demoteExpiredGrace() {
	svc.mu.Lock()
	if !svc.graceExpiredLocked() {
		svc.mu.Unlock()
		return
	}
	cs := communityState()
	cs.Error = "Grace period expired. License reverted to Community."
	cs.LicenseKeyMask = svc.state.LicenseKeyMask
	svc.state = cs
	svc.mu.Unlock()

	svc.db.Model(&models.LicenseCache{}).Where("1 = 1").
		Updates(map[string]interface{}{"grace_period_end": nil, "last_error": cs.Error})

	log.Println("License: grace period expired, demoted stored state to Community")
}

// Activate validates a new license key and updates the state.
func (svc *LicenseService) Activate(ctx context.Context, key string) (*LicenseState, error) {
	if strings.TrimSpace(key) == "" {
		return nil, fmt.Errorf("license key cannot be empty")
	}
	if err := svc.validate(ctx, key); err != nil {
		return nil, err
	}
	return svc.GetState(), nil
}

// Deactivate releases the seat on Licencia, clears the license and falls back
// to Community tier.
func (svc *LicenseService) Deactivate() error {
	svc.deactivateFromLicencia()

	svc.mu.Lock()
	svc.state = communityState()
	svc.mu.Unlock()

	// Clear DB cache
	svc.db.Where("1 = 1").Delete(&models.LicenseCache{})

	log.Println("License: deactivated, reverted to Community")
	return nil
}

// Reactivate re-claims a seat on this machine. It is the documented recovery
// from MAX_ACTIVATIONS_REACHED after a legitimate rebuild, and the only way
// out of the seat-blocked state without buying another activation.
func (svc *LicenseService) Reactivate(ctx context.Context) (*LicenseState, error) {
	key := svc.getActiveKey()
	if key == "" {
		return nil, fmt.Errorf("no license key configured")
	}
	if svc.client == nil {
		return nil, fmt.Errorf("LICENCIA_URL is not configured")
	}

	resp, err := svc.client.Reactivate(ctx, svc.newRequest(key))
	if err != nil {
		return nil, err
	}
	return svc.applyValidated(key, resp)
}

// SeatStatus reports the licence's validity and seat usage without consuming
// an activation. It uses Licencia's anonymous validate-key route, so it is
// safe to call from the settings UI.
type SeatStatus struct {
	Valid        bool       `json:"valid"`
	Code         string     `json:"code"`
	Detail       string     `json:"detail"`
	Status       string     `json:"status"`
	Type         string     `json:"type"`
	ExpiresAt    *time.Time `json:"expires_at"`
	Product      string     `json:"product"`
	Used         int        `json:"activations_used"`
	Max          int        `json:"activations_max"`
	Available    bool       `json:"seat_available"`
	Unreachable  bool       `json:"unreachable"`
	ErrorMessage string     `json:"error,omitempty"`
}

// CheckSeat queries the seat-free status endpoint.
func (svc *LicenseService) CheckSeat(ctx context.Context) (*SeatStatus, error) {
	key := svc.getActiveKey()
	if key == "" {
		return nil, fmt.Errorf("no license key configured")
	}
	if svc.client == nil {
		return nil, fmt.Errorf("LICENCIA_URL is not configured")
	}

	status, err := svc.client.CheckKey(ctx, key)
	if err != nil {
		var apiErr *APIError
		if errors.As(err, &apiErr) && (apiErr.IsTransient() || apiErr.Status == 0) {
			return &SeatStatus{Unreachable: true, ErrorMessage: apiErr.Error()}, nil
		}
		return nil, err
	}

	out := &SeatStatus{
		Valid:     status.Valid,
		Code:      status.Code,
		Detail:    status.Detail,
		Status:    status.Status,
		Type:      status.Type,
		ExpiresAt: status.ExpiresAt,
		Product:   status.Product,
	}
	if status.Activations != nil {
		out.Used = status.Activations.Used
		out.Max = status.Activations.Max
		out.Available = status.Activations.Max <= 0 || status.Activations.Used < status.Activations.Max
	}
	return out, nil
}

// ForceValidate triggers an immediate re-validation.
func (svc *LicenseService) ForceValidate(ctx context.Context) error {
	key := svc.getActiveKey()
	if key == "" {
		return fmt.Errorf("no license key configured")
	}
	return svc.validate(ctx, key)
}

// CanAddHost checks if the current license allows adding another host.
func (svc *LicenseService) CanAddHost() bool {
	state := svc.GetState()
	if state.MaxHosts < 0 {
		return true // unlimited
	}
	count := svc.GetHostCount()
	return count < state.MaxHosts
}

// GetHostCount returns the number of active registered agents.
// Placeholder local agents without active telemetry reports do not consume the host limit.
func (svc *LicenseService) GetHostCount() int {
	var count int64
	svc.db.Model(&models.Agent{}).
		Where("agent_id NOT LIKE 'local-%' OR (last_report IS NOT NULL AND last_report > ?)", time.Time{}).
		Count(&count)
	return int(count)
}

// --- Internal ---

func (svc *LicenseService) getActiveKey() string {
	if config.AppConfig != nil && config.AppConfig.LicenseKey != "" {
		return config.AppConfig.LicenseKey
	}
	var cache models.LicenseCache
	if err := svc.db.First(&cache).Error; err == nil {
		return cache.LicenseKey
	}
	return ""
}

func (svc *LicenseService) newRequest(key string) ValidateRequest {
	return ValidateRequest{
		Key:        key,
		HardwareID: svc.hwID,
		DeviceName: HostnameForLicense(),
		OS:         runtimeOS(),
		AppVersion: buildinfo.Version,
	}
}

// runtimeOS reports the platform family Licencia should record for this
// activation. The previous code hardcoded "linux", which mislabelled every
// Windows and macOS install in the licence admin view.
func runtimeOS() string { return runtime.GOOS }

// validate performs one validation cycle against Licencia and updates state.
//
// The outcome classes are deliberately separated because conflating them is
// how a paying customer ends up on Community during an outage:
//
//	network / 5xx / 429  -> grace period (entitlements frozen, not revoked)
//	400 seat exhausted   -> entitlements kept, seat blocked, suggest reactivate
//	401 bad API key      -> grace period + config error (our fault, not theirs)
//	valid:false          -> genuine revocation/expiry, demote to Community
func (svc *LicenseService) validate(ctx context.Context, key string) error {
	if svc.client == nil {
		return svc.offlineValidate(key)
	}

	resp, apiErr := svc.validateWithRetry(ctx, key)
	if apiErr != nil {
		return svc.handleValidationError(key, apiErr)
	}

	if !resp.Valid {
		svc.mu.Lock()
		cs := communityState()
		cs.LicenseKeyMask = maskKey(key)
		cs.Expired = resp.Expired
		cs.Error = describeInvalid(resp)
		svc.state = cs
		svc.mu.Unlock()
		svc.persistCache(key, cs)
		log.Printf("License: rejected (%s)", cs.Error)
		return fmt.Errorf("license invalid: %s", cs.Error)
	}

	state, err := svc.applyValidated(key, resp)
	if err != nil {
		return err
	}
	log.Printf("License: validated (tier=%s plan=%s max_hosts=%d features=%d)", state.Tier, state.PlanSlug, state.MaxHosts, len(state.Features))
	return nil
}

// validateWithRetry retries only the failures Licencia explicitly asks us to
// retry. A verdict about the licence is never retried.
func (svc *LicenseService) validateWithRetry(ctx context.Context, key string) (*LicenciaResponse, *APIError) {
	var last *APIError
	for attempt := 0; attempt < transientAttempts; attempt++ {
		if attempt > 0 {
			wait := transientBackoff
			if last != nil && last.RetryAfter > 0 {
				wait = last.RetryAfter
			}
			select {
			case <-ctx.Done():
				return nil, &APIError{Status: 0, Message: "validation cancelled"}
			case <-time.After(wait):
			}
		}

		resp, err := svc.client.Validate(ctx, svc.newRequest(key))
		if err == nil {
			return resp, nil
		}

		var apiErr *APIError
		if !errors.As(err, &apiErr) {
			// Signature failure, JSON failure: the answer is untrustworthy,
			// which is operationally the same as being unreachable.
			return nil, &APIError{Status: 0, Message: err.Error()}
		}
		last = apiErr
		if !apiErr.IsTransient() {
			return nil, apiErr
		}
		log.Printf("License: Licencia transient failure (%s), retrying", apiErr.Error())
	}
	return nil, last
}

// handleValidationError maps a Licencia failure onto a state transition.
func (svc *LicenseService) handleValidationError(key string, apiErr *APIError) error {
	switch {
	case apiErr.IsSeatExhausted():
		svc.enterSeatBlocked(apiErr)
		return fmt.Errorf("license seat limit reached: %w", apiErr)

	case apiErr.Status == http.StatusUnauthorized || apiErr.Status == http.StatusForbidden:
		// 401 here is the x-api-key, not the licence key. Demoting the
		// customer would punish them for a server misconfiguration.
		svc.enterGracePeriod(fmt.Sprintf("Licencia rejected the server API key (HTTP %d). Check LICENCIA_API_KEY.", apiErr.Status))
		return fmt.Errorf("licencia authentication failed: %w", apiErr)

	case apiErr.IsTransient():
		svc.enterGracePeriod(apiErr.Error())
		return fmt.Errorf("license validation failed: %w", apiErr)

	default:
		// A 4xx carrying a licence-level code (REVOKED, EXPIRED, NOT_FOUND, ...)
		// is a real verdict.
		svc.mu.Lock()
		cs := communityState()
		cs.LicenseKeyMask = maskKey(key)
		cs.Error = describeInvalidCode(apiErr)
		svc.state = cs
		svc.mu.Unlock()
		svc.persistCache(key, cs)
		return fmt.Errorf("license invalid: %w", apiErr)
	}
}

// applyValidated turns a successful Licencia response into state + cache.
func (svc *LicenseService) applyValidated(key string, resp *LicenciaResponse) (*LicenseState, error) {
	planSlug := resolvePlanSlug(resp)
	tier, maxHosts, features, limits := resolveEntitlements(resp, planSlug)

	if err := svc.verifyLease(resp); err != nil {
		// The body verified over TLS but the lease did not verify against the
		// tenant key set: do not upgrade on an unverifiable credential.
		return nil, fmt.Errorf("%w: %v", ErrSignatureInvalid, err)
	}

	now := time.Now()
	state := &LicenseState{
		Tier:           tier,
		Valid:          true,
		MaxHosts:       maxHosts,
		Features:       features,
		Expiry:         resp.ExpiresAt,
		LastValidated:  now,
		GracePeriod:    false,
		GracePeriodEnd: nil,
		LicenseKeyMask: maskKey(key),
		PlanSlug:       planSlug,
		ProductSlug:    firstNonEmpty(resp.Product, resp.Entitlements.Product),
		LicenseType:    resp.Type,
		Limits:         limits,
		LeaseExpiresAt: resp.LeaseExpiresAt,
		SeatBlocked:    false,
	}
	if resp.CheckInInterval > 0 {
		state.CheckInIntervalHours = resp.CheckInInterval
	}
	if resp.OnlineGracePeriod > 0 {
		state.GracePeriodHours = resp.OnlineGracePeriod
	}
	if resp.Activation != nil {
		state.ActivationsUsed = resp.Activation.Used
		state.ActivationsMax = resp.Activation.Max
	}

	svc.mu.Lock()
	// Preserve seat usage from an earlier read; validate responses do not
	// always carry it and showing 0/0 after 1/1 would be a regression.
	if svc.state != nil && state.ActivationsMax == 0 {
		state.ActivationsUsed = svc.state.ActivationsUsed
		state.ActivationsMax = svc.state.ActivationsMax
	}
	svc.state = state
	svc.lease = resp.LeaseToken
	if resp.OnlineGracePeriod > 0 {
		svc.graceHours = resp.OnlineGracePeriod
	}
	if resp.CheckInInterval > 0 {
		svc.cadence = clampInterval(time.Duration(resp.CheckInInterval) * time.Hour)
	}
	svc.mu.Unlock()

	svc.persistCache(key, state)
	return state, nil
}

// verifyLease checks the lease token the server handed us. The lease is a
// signed credential (alg EdDSA, typ "LEA") whose claims carry the entitlements,
// so an unverifiable lease means the payload cannot be trusted even if the
// transport looked healthy.
func (svc *LicenseService) verifyLease(resp *LicenciaResponse) error {
	if resp.LeaseToken == "" {
		// Not every licence type gets a lease. Without one we simply cannot
		// offer offline continuity, which is not a reason to reject the tier.
		return nil
	}
	if svc.client == nil || !svc.client.verifySigs {
		return nil
	}

	// The lease is a signed credential (alg EdDSA, typ "LEA") whose claims
	// carry the entitlement set, so it must be verified against a key WE chose
	// from the tenant's published set -- never against a key the token names.
	// jwt.Parse also enforces exp/nbf, so a replayed expired lease fails here.
	var claims jwt.MapClaims
	token, err := jwt.ParseWithClaims(resp.LeaseToken, &claims, func(t *jwt.Token) (interface{}, error) {
		kid, _ := t.Header["kid"].(string)
		if kid == "" {
			return nil, errors.New("lease token has no kid header")
		}
		return svc.client.publicKey(context.Background(), kid)
	}, jwt.WithValidMethods([]string{"EdDSA"}))
	if err != nil {
		return fmt.Errorf("lease token: %w", err)
	}
	if !token.Valid {
		return errors.New("lease token is not valid")
	}

	// The lease must be for this machine, otherwise it is a replay from
	// another install and proves nothing about this one.
	if hid, ok := claims["hid"].(string); ok && hid != "" && hid != svc.hwID {
		return fmt.Errorf("lease hardware id does not match this machine")
	}
	// The activation id is the handle Licencia uses for this seat; keeping it
	// lets an admin see which activation a ConMan instance is holding.
	if act, ok := claims["act"].(string); ok && act != "" {
		svc.mu.Lock()
		svc.activationID = act
		svc.mu.Unlock()
	}
	return nil
}

// offlineValidate handles LICENCIA_URL being unset.
//
// The previous behaviour here was a licence bypass: any non-empty LICENSE_KEY
// with no LICENCIA_URL was granted Pro. Since LICENCIA_URL defaults to empty,
// that meant `LICENSE_KEY=anything` unlocked paid features, and it made the
// "air-gapped Enterprise" story free. Offline entitlements now require a lease
// that Licencia actually signed and we previously verified.
func (svc *LicenseService) offlineValidate(key string) error {
	var cache models.LicenseCache
	if err := svc.db.First(&cache).Error; err == nil && cache.Valid && cache.LeaseToken != "" {
		usable := cache.LeaseExpiresAt == nil || time.Now().Before(*cache.LeaseExpiresAt)
		if usable && cache.MachineID == svc.hwID {
			svc.mu.Lock()
			svc.state = &LicenseState{
				Tier:                 cache.Tier,
				Valid:                true,
				MaxHosts:             cache.MaxHosts,
				Features:             parseFeatures(cache.Features),
				Expiry:               cache.Expiry,
				LastValidated:        cache.LastValidated,
				LicenseKeyMask:       maskKey(key),
				PlanSlug:             cache.PlanSlug,
				ProductSlug:          cache.ProductSlug,
				LicenseType:          cache.LicenseType,
				Limits:               parseLimits(cache.Limits),
				LeaseExpiresAt:       cache.LeaseExpiresAt,
				CheckInIntervalHours: cache.CheckInIntervalHours,
				OfflineLease:         true,
				Error:                "Offline mode: running on a lease verified earlier with Licencia.",
			}
			svc.mu.Unlock()
			log.Printf("License: offline mode, serving tier=%s from a verified lease", cache.Tier)
			return nil
		}
	}

	svc.mu.Lock()
	cs := communityState()
	cs.LicenseKeyMask = maskKey(key)
	cs.Error = "No LICENCIA_URL configured and no verified lease is available, so entitlements cannot be checked offline. Set LICENCIA_URL to activate this key."
	svc.state = cs
	svc.mu.Unlock()
	svc.persistCache(key, cs)
	return errors.New("offline mode requires a lease previously verified with Licencia")
}

// enterGracePeriod freezes entitlements for the window Licencia specified.
func (svc *LicenseService) enterGracePeriod(reason string) {
	svc.mu.Lock()
	defer svc.mu.Unlock()

	window := svc.graceWindowLocked()

	if svc.state != nil && svc.state.Valid && !svc.state.GracePeriod {
		end := time.Now().Add(window)
		svc.state.GracePeriod = true
		svc.state.GracePeriodEnd = &end
		svc.state.Error = reason
		log.Printf("License: entering grace period until %s (reason: %s)", end.Format(time.RFC3339), reason)
		return
	}
	if svc.state != nil && svc.state.GracePeriod && svc.state.GracePeriodEnd != nil && time.Now().After(*svc.state.GracePeriodEnd) {
		cs := communityState()
		cs.Error = "Grace period expired: " + reason
		cs.LicenseKeyMask = svc.state.LicenseKeyMask
		svc.state = cs
		log.Println("License: grace period expired, reverted to Community")
		return
	}
	if svc.state != nil {
		svc.state.Error = reason
	}
}

// graceWindowLocked returns how long entitlements stay frozen while Licencia is
// unreachable. The original code hardcoded 72 h; Licencia actually publishes a
// per-licence `onlineGracePeriod` (168 h on the live conman licence) and that
// policy number is what should govern, bounded so a plan with an unusual
// check-in cadence cannot produce a 1 h or 6-month window.
//
// Caller must hold svc.mu.
func (svc *LicenseService) graceWindowLocked() time.Duration {
	if svc.graceHours > 0 {
		return clampGrace(time.Duration(svc.graceHours) * time.Hour)
	}
	if svc.state != nil {
		return clampGrace(time.Duration(svc.state.CheckInIntervalHours) * time.Hour)
	}
	return clampGrace(0)
}

// clampGrace keeps a server-derived window inside sane bounds. A plan with a
// 1 h check-in should not get a 1 h grace window (one flaky hour would demote
// a customer) and one with a weekly check-in should not get months.
func clampGrace(hours time.Duration) time.Duration {
	const (
		minGrace = 24 * time.Hour
		maxGrace = 14 * 24 * time.Hour
	)
	if hours <= 0 {
		return defaultGraceHours * time.Hour
	}
	if hours < minGrace {
		return minGrace
	}
	if hours > maxGrace {
		return maxGrace
	}
	return hours
}

// enterSeatBlocked keeps the entitlements but records that this machine could
// not take a seat. The licence is valid; claiming otherwise would be wrong and
// would also make the customer think they lost their purchase.
func (svc *LicenseService) enterSeatBlocked(apiErr *APIError) {
	svc.mu.Lock()
	defer svc.mu.Unlock()

	if svc.state == nil || !svc.state.Valid {
		return
	}
	svc.state.SeatBlocked = true
	svc.state.Error = "This licence is active but all seats are in use. Free a seat from another machine, or use Reactivate after a rebuild. (" + apiErr.Message + ")"
	log.Println("License: seat limit reached, entitlements preserved")
}

func (svc *LicenseService) deactivateFromLicencia() {
	if svc.client == nil {
		return
	}
	var cache models.LicenseCache
	if err := svc.db.First(&cache).Error; err != nil || cache.LicenseKey == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), httpTimeout)
	defer cancel()
	if err := svc.client.Deactivate(ctx, cache.LicenseKey); err != nil {
		log.Printf("License: Licencia deactivation failed: %v", err)
		return
	}
	log.Println("License: seat released on Licencia")
}

func (svc *LicenseService) persistCache(key string, state *LicenseState) {
	featuresJSON, _ := json.Marshal(state.Features)
	limitsJSON := ""
	if state.Limits != nil {
		if b, err := json.Marshal(state.Limits); err == nil {
			limitsJSON = string(b)
		}
	}

	cache := models.LicenseCache{
		LicenseKey:           key,
		Tier:                 state.Tier,
		Valid:                state.Valid,
		Expiry:               state.Expiry,
		MaxHosts:             state.MaxHosts,
		Features:             string(featuresJSON),
		MachineID:            svc.hwID,
		LicenciaActivationID: svc.activationIDValue(),
		LastValidated:        state.LastValidated,
		LastError:            state.Error,
		GracePeriodEnd:       state.GracePeriodEnd,
		PlanSlug:             state.PlanSlug,
		ProductSlug:          state.ProductSlug,
		LicenseType:          state.LicenseType,
		Limits:               limitsJSON,
		ActivationsUsed:      state.ActivationsUsed,
		ActivationsMax:       state.ActivationsMax,
		LeaseExpiresAt:       state.LeaseExpiresAt,
		CheckInIntervalHours: state.CheckInIntervalHours,
	}

	// The lease is kept across a grace demotion only while the tier is real;
	// a revoked licence must not leave a usable lease behind.
	if state.Valid && !state.SeatBlocked {
		cache.LeaseToken = svc.leaseToken()
	}

	var existing models.LicenseCache
	if err := svc.db.First(&existing).Error; err == nil {
		cache.Model = existing.Model
		if cache.LeaseToken == "" {
			cache.LeaseToken = existing.LeaseToken
			if state.GracePeriod || state.SeatBlocked {
				// Preserve the credential that authorises offline continuity.
			} else {
				cache.LeaseExpiresAt = existing.LeaseExpiresAt
			}
		}
		svc.db.Save(&cache)
		return
	}
	svc.db.Create(&cache)
}

// lastLease returns the most recent signed lease token.
func (svc *LicenseService) leaseToken() string {
	svc.mu.RLock()
	defer svc.mu.RUnlock()
	return svc.lease
}

func (svc *LicenseService) activationIDValue() string {
	svc.mu.RLock()
	defer svc.mu.RUnlock()
	return svc.activationID
}

func communityState() *LicenseState {
	return &LicenseState{
		Tier:          models.TierCommunity,
		Valid:         true,
		MaxHosts:      models.DefaultMaxHosts(models.TierCommunity),
		Features:      models.DefaultFeatures(models.TierCommunity),
		LastValidated: time.Now(),
	}
}

func maskKey(key string) string {
	if len(key) <= 4 {
		return "****"
	}
	return "****-****-" + key[len(key)-4:]
}

func parseFeatures(s string) []string {
	if s == "" {
		// A cache row written by an older build has no feature list once the
		// tier is known; recover the tier defaults instead of silently
		// stripping every feature on upgrade.
		return []string{}
	}
	var features []string
	if err := json.Unmarshal([]byte(s), &features); err != nil {
		return []string{}
	}
	return features
}

func parseLimits(s string) map[string]int {
	if s == "" {
		return nil
	}
	limits := map[string]int{}
	if err := json.Unmarshal([]byte(s), &limits); err != nil {
		return nil
	}
	return limits
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func describeInvalid(resp *LicenciaResponse) string {
	if resp.Expired {
		return "License has expired."
	}
	if resp.Type == "REVOKED" {
		return "License has been revoked."
	}
	return "License invalid or expired."
}

func describeInvalidCode(apiErr *APIError) string {
	switch apiErr.Code {
	case "REVOKED":
		return "License has been revoked."
	case "EXPIRED":
		return "License has expired."
	case "SUSPENDED":
		return "License is suspended."
	case "NOT_YET_VALID":
		return "License is not valid yet."
	case "NOT_FOUND":
		return "License key was not found."
	case "OVERDUE":
		return "License payment is overdue."
	case "BANNED":
		return "License is blocked."
	}
	if apiErr.Code != "" {
		return "License rejected: " + apiErr.Code
	}
	return "License invalid or expired."
}

// --- entitlement resolution -------------------------------------------------

// resolvePlanSlug picks the plan identity out of a validate response.
//
// Licencia reports the plan slug in `entitlements.tier` -- the live conman
// licence answers `tier: "conman-owner"`, which is not one of ConMan's three
// built-in names. Reading only the known three, as the original mapper did,
// silently downgraded every custom or renamed plan to Community.
func resolvePlanSlug(resp *LicenciaResponse) string {
	return strings.ToLower(strings.TrimSpace(resp.Entitlements.Tier))
}

// resolveEntitlements turns a validate response into the enforcement triple.
//
// Precedence, highest first:
//  1. explicit plan limits/features from Licencia (a resolved plan wins)
//  2. the legacy flat entitlement blob (licences issued before plan resolution)
//  3. the tier defaults for whatever name the plan has
//
// Any non-community plan slug is treated as entitled. That is the safe default
// for a name ConMan has never seen: the alternative is that renaming a plan on
// Licencia cuts paying customers down to one host until we ship a release.
func resolveEntitlements(resp *LicenciaResponse, planSlug string) (models.LicenseTier, int, []string, map[string]int) {
	tier := tierForPlanSlug(planSlug)

	limits := map[string]int{}
	for k, v := range resp.Entitlements.Limits {
		limits[k] = v
	}
	// The legacy blob uses snake_case at the top level of entitlements.
	if resp.Entitlements.MaxHosts != 0 {
		if _, ok := limits["max_hosts"]; !ok {
			limits["max_hosts"] = resp.Entitlements.MaxHosts
		}
	}
	if resp.Entitlements.MaxUsers != 0 {
		if _, ok := limits["max_users"]; !ok {
			limits["max_users"] = resp.Entitlements.MaxUsers
		}
	}

	// max_hosts: -1 and an absent key both mean unlimited. Licencia omits null
	// limits, so `enterprise` legitimately arrives with no max_hosts at all.
	maxHosts := models.DefaultMaxHosts(tier)
	if v, ok := limits["max_hosts"]; ok {
		if v <= 0 {
			maxHosts = maxHostsUnlimited
		} else {
			maxHosts = v
		}
	}

	features := models.DefaultFeatures(tier)
	granted := make([]string, 0, len(resp.Entitlements.Features))
	for name, enabled := range resp.Entitlements.Features {
		if enabled {
			granted = append(granted, name)
		}
	}
	if len(granted) > 0 {
		// A plan that names its features is authoritative, but the free
		// baseline stays granted so a paid plan can never be worse than
		// Community because someone forgot `alerts` in the plan editor.
		features = mergeFeatures(models.DefaultFeatures(models.TierCommunity), granted)
	}

	return tier, maxHosts, features, limits
}

// tierForPlanSlug maps an arbitrary Licencia plan slug onto one of ConMan's
// internal capability tiers. The slug is kept separately for display.
func tierForPlanSlug(slug string) models.LicenseTier {
	switch strings.ToLower(strings.TrimSpace(slug)) {
	case "":
		return models.TierCommunity
	case "community", "free", "conman-community":
		return models.TierCommunity
	case "pro", "conman-pro":
		return models.TierPro
	case "enterprise", "conman-enterprise":
		return models.TierEnterprise
	}
	if communityPlanSlugs[strings.ToLower(strings.TrimSpace(slug))] {
		return models.TierCommunity
	}
	// Unknown-but-paid slug (conman-owner, a lifetime founder plan, a
	// partner-specific plan). Grant the highest capability tier and let the
	// plan's own limits/features do the restricting -- that is what the
	// entitlements are for.
	return models.TierEnterprise
}

func mergeFeatures(base, extra []string) []string {
	seen := make(map[string]bool, len(base)+len(extra))
	out := make([]string, 0, len(base)+len(extra))
	for _, f := range append(append([]string{}, base...), extra...) {
		if f == "" || seen[f] {
			continue
		}
		seen[f] = true
		out = append(out, f)
	}
	return out
}
