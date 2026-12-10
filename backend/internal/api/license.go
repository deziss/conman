package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"conman-backend/internal/config"
	"conman-backend/internal/license"
	"conman-backend/internal/service"

	"github.com/go-chi/chi/v5"
)

type LicenseHandler struct {
	Service *license.LicenseService
}

func NewLicenseHandler(svc *license.LicenseService) *LicenseHandler {
	return &LicenseHandler{Service: svc}
}

func (h *LicenseHandler) RegisterRoutes(r chi.Router, requirePermission func(obj, act string) func(http.Handler) http.Handler) {
	r.Group(func(r chi.Router) {
		r.Use(requirePermission("license", "read"))
		r.Get("/license", h.GetLicenseInfo)
		r.Get("/license/plans", h.GetPlans)
		r.Get("/license/seat", h.GetSeatStatus)
	})
	r.Group(func(r chi.Router) {
		r.Use(requirePermission("license", "write"))
		r.Post("/license/activate", h.ActivateLicense)
		r.Post("/license/deactivate", h.DeactivateLicense)
		r.Post("/license/validate", h.ValidateLicense)
		r.Post("/license/reactivate", h.ReactivateLicense)
	})
}

// licenseView is the wire shape for the current licence. It is derived from
// LicenseState in one place because the three endpoints that previously built
// this map by hand each returned a different subset of fields, so the settings
// page showed less after "Validate now" than it did on load.
type licenseView struct {
	Tier             string         `json:"tier"`
	Valid            bool           `json:"valid"`
	MaxHosts         int            `json:"max_hosts"`
	CurrentHosts     int            `json:"current_hosts"`
	Features         []string       `json:"features"`
	Expiry           *time.Time     `json:"expiry"`
	GracePeriod      bool           `json:"grace_period"`
	GracePeriodEnd   *time.Time     `json:"grace_period_end"`
	LastValidated    time.Time      `json:"last_validated"`
	Error            string         `json:"error"`
	LicenseKeyMasked string         `json:"license_key_masked"`
	PlanSlug         string         `json:"plan_slug,omitempty"`
	ProductSlug      string         `json:"product_slug,omitempty"`
	LicenseType      string         `json:"license_type,omitempty"`
	Expired          bool           `json:"expired,omitempty"`
	OfflineLease     bool           `json:"offline_lease,omitempty"`
	LeaseExpiresAt   *time.Time     `json:"lease_expires_at,omitempty"`
	CheckInInterval  int            `json:"check_in_interval_hours,omitempty"`
	GracePeriodHours int            `json:"grace_period_hours,omitempty"`
	ActivationsUsed  int            `json:"activations_used,omitempty"`
	ActivationsMax   int            `json:"activations_max,omitempty"`
	SeatBlocked      bool           `json:"seat_blocked,omitempty"`
	Limits           map[string]int `json:"limits,omitempty"`
	MaxUsers         int            `json:"max_users,omitempty"`
}

func (h *LicenseHandler) view(state *license.LicenseState) licenseView {
	out := licenseView{
		Tier:             string(state.Tier),
		Valid:            state.Valid,
		MaxHosts:         state.MaxHosts,
		CurrentHosts:     h.Service.GetHostCount(),
		Features:         state.Features,
		Expiry:           state.Expiry,
		GracePeriod:      state.GracePeriod,
		GracePeriodEnd:   state.GracePeriodEnd,
		LastValidated:    state.LastValidated,
		Error:            state.Error,
		LicenseKeyMasked: state.LicenseKeyMask,
		PlanSlug:         state.PlanSlug,
		ProductSlug:      state.ProductSlug,
		LicenseType:      state.LicenseType,
		Expired:          state.Expired,
		OfflineLease:     state.OfflineLease,
		LeaseExpiresAt:   state.LeaseExpiresAt,
		CheckInInterval:  state.CheckInIntervalHours,
		GracePeriodHours: state.GracePeriodHours,
		ActivationsUsed:  state.ActivationsUsed,
		ActivationsMax:   state.ActivationsMax,
		SeatBlocked:      state.SeatBlocked,
		Limits:           state.Limits,
	}
	if v, ok := state.Limit("max_users"); ok {
		out.MaxUsers = v
	}
	return out
}

// GetLicenseInfo returns the current license state.
// GET /api/v1/license
func (h *LicenseHandler) GetLicenseInfo(w http.ResponseWriter, r *http.Request) {
	WriteJSON(w, http.StatusOK, h.view(h.Service.GetState()))
}

// ActivateLicense validates and activates a new license key.
// POST /api/v1/license/activate
func (h *LicenseHandler) ActivateLicense(w http.ResponseWriter, r *http.Request) {
	var req struct {
		LicenseKey string `json:"license_key"`
	}
	if err := ReadJSON(w, r, &req); err != nil {
		ErrorJSON(w, http.StatusBadRequest, "Invalid request body")
		return
	}
	// An absent key is caller error, not a licensing verdict, so it stays 400
	// like every other malformed request. Only real validation failures get 403.
	if strings.TrimSpace(req.LicenseKey) == "" {
		ErrorJSON(w, http.StatusBadRequest, "license_key is required")
		return
	}

	state, err := h.Service.Activate(r.Context(), req.LicenseKey)
	if err != nil {
		// The state we are actually serving goes back too: a seat-limit or
		// outage failure leaves the licence fully entitled, and returning only
		// an error would make the UI render a Community tier the customer never
		// lost.
		WriteJSON(w, http.StatusForbidden, map[string]interface{}{
			"error":   err.Error(),
			"code":    activationErrorCode(err),
			"license": h.view(h.Service.GetState()),
		})
		return
	}

	WriteJSON(w, http.StatusOK, h.view(state))
}

// activationErrorCode maps a validation failure onto a stable machine-readable
// code so the UI can branch on the reason instead of matching error prose.
func activationErrorCode(err error) string {
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "seat limit"):
		return "SEAT_LIMIT_REACHED"
	case strings.Contains(msg, "signature"):
		return "LICENCIA_RESPONSE_UNTRUSTED"
	case strings.Contains(msg, "api key"):
		return "LICENCIA_API_KEY_REJECTED"
	case strings.Contains(msg, "revoked"):
		return "LICENSE_REVOKED"
	case strings.Contains(msg, "expired"):
		return "LICENSE_EXPIRED"
	case strings.Contains(msg, "not found"):
		return "LICENSE_NOT_FOUND"
	case strings.Contains(msg, "network"), strings.Contains(msg, "unavailable"):
		return "LICENCIA_UNREACHABLE"
	}
	return "LICENSE_VALIDATION_FAILED"
}

// DeactivateLicense removes the license and reverts to Community tier.
// POST /api/v1/license/deactivate
func (h *LicenseHandler) DeactivateLicense(w http.ResponseWriter, r *http.Request) {
	if err := h.Service.Deactivate(); err != nil {
		ErrorJSON(w, http.StatusInternalServerError, err.Error())
		return
	}

	WriteJSON(w, http.StatusOK, h.view(h.Service.GetState()))
}

// ValidateLicense forces an immediate re-validation against Licencia.
// POST /api/v1/license/validate
func (h *LicenseHandler) ValidateLicense(w http.ResponseWriter, r *http.Request) {
	err := h.Service.ForceValidate(r.Context())
	state := h.Service.GetState()

	// A failed re-validation is not a failed request. The state being served —
	// usually a grace period — is the useful answer, so it goes back with 200
	// and the reason inside it.
	body := h.view(state)
	if err != nil {
		body.Error = err.Error()
	}
	WriteJSON(w, http.StatusOK, body)
}

// ReactivateLicense moves the licence's seat onto this machine. It is the
// recovery path for MAX_ACTIVATIONS_REACHED after a rebuild or reinstall.
// POST /api/v1/license/reactivate
func (h *LicenseHandler) ReactivateLicense(w http.ResponseWriter, r *http.Request) {
	state, err := h.Service.Reactivate(r.Context())
	if err != nil {
		ErrorJSON(w, http.StatusBadRequest, err.Error())
		return
	}
	WriteJSON(w, http.StatusOK, h.view(state))
}

// GetSeatStatus reports licence validity and seat usage without consuming an
// activation.
// GET /api/v1/license/seat
func (h *LicenseHandler) GetSeatStatus(w http.ResponseWriter, r *http.Request) {
	status, err := h.Service.CheckSeat(r.Context())
	if err != nil {
		ErrorJSON(w, http.StatusBadRequest, err.Error())
		return
	}
	WriteJSON(w, http.StatusOK, status)
}

type PlanInfo struct {
	ID              string   `json:"id"`
	Slug            string   `json:"slug"`
	Name            string   `json:"name"`
	Tier            string   `json:"tier"`
	Badge           string   `json:"badge,omitempty"`
	Description     string   `json:"description"`
	MonthlyPriceUSD int      `json:"monthly_price_usd"`
	YearlyPriceUSD  int      `json:"yearly_price_usd"`
	Currency        string   `json:"currency"`
	BillingCycle    string   `json:"billing_cycle"`
	MaxHosts        int      `json:"max_hosts"` // -1 for unlimited
	Popular         bool     `json:"popular"`
	Features        []string `json:"features"`
	Benefits        []string `json:"benefits"`
	CheckoutURL     string   `json:"checkout_url"`
}

// planCatalogue is the offline fallback for the plans screen. It mirrors
// licencia/conman-plans.json and is used only when Licencia cannot be reached:
// a pricing page that renders nothing during a licensing outage would look like
// ConMan has no paid tiers at all.
func planCatalogue(licenciaURL string) []PlanInfo {
	// Licencia's marketing site has no per-plan checkout route; the URL the
	// previous build pointed at (`/checkout/conman?plan=pro`) returned 404, so
	// every purchase button in the subscription modal was dead.
	pricing := strings.TrimRight(licenciaURL, "/") + "/pricing"
	return []PlanInfo{
		{
			ID:              "plan_community",
			Slug:            "community",
			Name:            "Community Edition",
			Tier:            "community",
			Badge:           "Open Source",
			Description:     "Ideal for single-host homelabs and individual developer workstations.",
			MonthlyPriceUSD: 0,
			YearlyPriceUSD:  0,
			Currency:        "USD",
			BillingCycle:    "MONTHLY",
			MaxHosts:        1,
			Popular:         false,
			Features:        []string{"alerts", "trivy", "com0_alerts", "workloads"},
			Benefits: []string{
				"Single Host Node (Local Docker Daemon)",
				"Real-time Container & Spec Monitoring",
				"Interactive Web Terminal & Live Log Streaming",
				"Aqua Security Trivy Vulnerability Scanner",
				"Standard Webhook & Com0 Notifications",
				"Community Forum Support",
			},
			CheckoutURL: "",
		},
		{
			ID:              "plan_pro",
			Slug:            "pro",
			Name:            "Pro Edition",
			Tier:            "pro",
			Badge:           "Most Popular",
			Description:     "Engineered for DevOps teams, agile engineering squads, and multi-server clusters.",
			MonthlyPriceUSD: 19,
			YearlyPriceUSD:  190, // Save 20%
			Currency:        "USD",
			BillingCycle:    "MONTHLY",
			MaxHosts:        10,
			Popular:         true,
			Features:        []string{"stacks", "alerts", "multi_host", "update_check", "api", "com0_alerts", "trivy", "volume_sizes", "file_download", "live_tuning", "workloads", "log_aggregation", "swarm", "replica_groups", "reports"},
			Benefits: []string{
				"Up to 10 Remote Host Nodes & Fleet Agents (mTLS)",
				"Volume Size Reporting, File Downloads & Live Resource Tuning",
				"Docker Compose Stack Orchestration & In-Browser Editor",
				"Automatic Image Vulnerability & Update Checking",
				"Multi-channel Com0 Alerts (WhatsApp, SMS, Email, Push)",
				"Self-Service API Keys for Automation & CI",
				"Priority Email & Discord Support",
			},
			CheckoutURL: pricing,
		},
		{
			ID:              "plan_enterprise",
			Slug:            "enterprise",
			Name:            "Enterprise Edition",
			Tier:            "enterprise",
			Badge:           "Full Fleet Control",
			Description:     "Mission-critical infrastructure with strict governance, compliance, and custom deployments.",
			MonthlyPriceUSD: 79,
			YearlyPriceUSD:  790, // Save 20%
			Currency:        "USD",
			BillingCycle:    "MONTHLY",
			MaxHosts:        -1, // Unlimited
			Popular:         false,
			Features:        []string{"stacks", "alerts", "multi_host", "update_check", "api", "rbac", "audit_logs", "com0_alerts", "trivy", "air_gapped", "volume_sizes", "file_download", "live_tuning", "workloads", "log_aggregation", "swarm", "replica_groups", "reports"},
			Benefits: []string{
				"Unlimited Host Nodes & Distributed Fleets",
				"Volume Size Reporting, File Downloads & Live Resource Tuning",
				"Granular Role-Based Access Control (RBAC)",
				"Tamper-Evident Security Audit Logs & Compliance Export",
				"Air-gapped & Offline Licencia Key Provisioning",
				"Dedicated 24/7 SLA Guarantee & Technical Account Lead",
			},
			CheckoutURL: pricing,
		},
	}
}

// --- live plan catalogue ----------------------------------------------------

type plansResponse struct {
	Provider    string     `json:"provider"`
	LicenciaURL string     `json:"licencia_url"`
	Plans       []PlanInfo `json:"plans"`
	// Source is "licencia" or "bundled", so the UI can say whether the prices
	// on screen are live.
	Source string `json:"source"`
}

var (
	plansCacheMu  sync.Mutex
	plansCache    *plansResponse
	plansCacheAt  time.Time
	plansCacheTTL = 15 * time.Minute
)

// GetPlans returns the list of available subscription tiers, pricing, and
// benefits.
// GET /api/v1/license/plans
//
// Prices and entitlements come from Licencia so a plan edit there shows up
// without a ConMan release. The bundled catalogue is the fallback and never the
// primary source, because two hand-maintained copies of one pricing table
// always drift.
func (h *LicenseHandler) GetPlans(w http.ResponseWriter, r *http.Request) {
	licenciaURL := "https://licencia.deziss.com"
	if config.AppConfig != nil && config.AppConfig.LicenciaURL != "" {
		licenciaURL = config.AppConfig.LicenciaURL
	}

	if cached := cachedPlans(); cached != nil {
		WriteJSON(w, http.StatusOK, cached)
		return
	}

	fallback := &plansResponse{
		Provider:    "Licencia by Deziss",
		LicenciaURL: licenciaURL,
		Plans:       planCatalogue(licenciaURL),
		Source:      "bundled",
	}

	live, err := fetchLivePlans(r.Context(), licenciaURL)
	if err != nil {
		log.Printf("License: serving bundled plan catalogue: %v", err)
		WriteJSON(w, http.StatusOK, fallback)
		return
	}

	storePlans(live)
	WriteJSON(w, http.StatusOK, live)
}

func cachedPlans() *plansResponse {
	plansCacheMu.Lock()
	defer plansCacheMu.Unlock()
	if plansCache != nil && time.Since(plansCacheAt) < plansCacheTTL {
		return plansCache
	}
	return nil
}

func storePlans(p *plansResponse) {
	plansCacheMu.Lock()
	defer plansCacheMu.Unlock()
	plansCache = p
	plansCacheAt = time.Now()
}

// ResetPlansCache clears the cached catalogue. Used after the Licencia
// configuration changes and by tests.
func ResetPlansCache() {
	plansCacheMu.Lock()
	defer plansCacheMu.Unlock()
	plansCache = nil
	plansCacheAt = time.Time{}
}

type licPlan struct {
	ID           string `json:"id"`
	Slug         string `json:"slug"`
	Name         string `json:"name"`
	Description  string `json:"description"`
	Status       string `json:"status"`
	BillingCycle string `json:"billingCycle"`
	Currency     string `json:"currency"`
	BasePrice    string `json:"basePrice"`
	TrialDays    int    `json:"trialDays"`
	IsPublic     bool   `json:"isPublic"`
	Product      struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"product"`
	Entitlements []struct {
		BooleanValue *bool `json:"booleanValue"`
		LimitValue   *int  `json:"limitValue"`
		SoftLimit    bool  `json:"softLimit"`
		Feature      struct {
			Key  string `json:"key"`
			Name string `json:"name"`
			Type string `json:"type"`
		} `json:"feature"`
	} `json:"entitlements"`
}

// fetchLivePlans reads the tenant's plans from Licencia and keeps the conman
// ones. The endpoint is not product-filtered, so the filter happens here.
func fetchLivePlans(ctx context.Context, baseURL string) (*plansResponse, error) {
	if config.AppConfig == nil || config.AppConfig.LicenciaAPIKey == "" {
		return nil, errNoAPIKey
	}

	reqCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, strings.TrimRight(baseURL, "/")+"/api/v1/plans", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("x-api-key", config.AppConfig.LicenciaAPIKey)

	// Same SSRF-guarded transport as every other outbound call. The API key
	// only travels to the configured Licencia host.
	resp, err := service.NewOutboundHTTPClient(10 * time.Second).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		return nil, &httpStatusError{status: resp.StatusCode}
	}

	var doc struct {
		Data []licPlan `json:"data"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil, err
	}

	bundled := planCatalogue(baseURL)
	bySlug := make(map[string]PlanInfo, len(bundled))
	for _, p := range bundled {
		bySlug[p.Slug] = p
	}

	out := &plansResponse{
		Provider:    "Licencia by Deziss",
		LicenciaURL: baseURL,
		Source:      "licencia",
		Plans:       []PlanInfo{},
	}

	for _, lp := range doc.Data {
		if !strings.EqualFold(lp.Product.Name, "ConMan") && !strings.HasPrefix(lp.Slug, "conman") {
			continue
		}
		if lp.Status != "ACTIVE" || !lp.IsPublic {
			continue
		}

		features := make([]string, 0, len(lp.Entitlements))
		hostsLimit := -1
		seenHosts := false
		for _, e := range lp.Entitlements {
			if e.BooleanValue != nil && *e.BooleanValue {
				features = append(features, e.Feature.Key)
			}
			if e.LimitValue != nil && e.Feature.Key == "max_hosts" {
				seenHosts = true
				if *e.LimitValue <= 0 {
					hostsLimit = -1
				} else {
					hostsLimit = *e.LimitValue
				}
			}
		}

		// Merge the live data over the bundled presentation for the matching
		// slug. A plan that exists only on Licencia still shows up, just with
		// generic copy — which is correct, since the pricing decision was made
		// there.
		info, ok := bySlug[lp.Slug]
		if !ok {
			info = PlanInfo{
				Slug:        lp.Slug,
				Name:        lp.Name,
				Tier:        strings.TrimPrefix(lp.Slug, "conman-"),
				Description: lp.Description,
				MaxHosts:    -1,
				CheckoutURL: strings.TrimRight(baseURL, "/") + "/pricing",
			}
		}
		info.ID = lp.ID
		if lp.Name != "" {
			info.Name = lp.Name
		}
		if lp.Description != "" {
			info.Description = lp.Description
		}
		if lp.Currency != "" {
			info.Currency = lp.Currency
		}
		if lp.BillingCycle != "" {
			info.BillingCycle = lp.BillingCycle
		}
		if price, ok := parseMoney(lp.BasePrice); ok {
			info.MonthlyPriceUSD = price
		}
		// An omitted max_hosts limit means unlimited, matching how the licence
		// itself is enforced. A plan with no entitlement rows at all carries no
		// limits to trust, so the bundled number stays.
		if len(lp.Entitlements) > 0 {
			info.MaxHosts = hostsLimit
			if !seenHosts {
				info.MaxHosts = -1
			}
		}
		if len(features) > 0 {
			info.Features = features
		}
		out.Plans = append(out.Plans, info)
	}

	if len(out.Plans) == 0 {
		return nil, errNoConmanPlans
	}
	return out, nil
}

type httpStatusError struct{ status int }

func (e *httpStatusError) Error() string {
	return "licencia plans endpoint returned HTTP " + strconv.Itoa(e.status)
}

var (
	errNoAPIKey      = errors.New("LICENCIA_API_KEY is not configured")
	errNoConmanPlans = errors.New("Licencia published no public conman plans")
)

// parseMoney converts Licencia's string-encoded price into whole currency
// units, tolerating both "19" and "19.00".
func parseMoney(s string) (int, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, false
	}
	var total int
	fracDigits := 0
	seenDot := false
	sawDigit := false
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9':
			sawDigit = true
			total = total*10 + int(r-'0')
			if seenDot {
				fracDigits++
			}
		case r == '.':
			seenDot = true
		default:
			continue
		}
	}
	if !sawDigit {
		return 0, false
	}
	if seenDot {
		for i := fracDigits; i < 2; i++ {
			total *= 10
		}
		for i := fracDigits; i > 2; i-- {
			total /= 10
		}
		return total / 100, true
	}
	return total, true
}
