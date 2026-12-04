package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"conman-backend/internal/config"
)

// plansPayload is the shape Licencia's GET /api/v1/plans returns today: a
// tenant-wide list (not product-filtered), string-encoded prices, and one
// entitlement row per feature with booleanValue/limitValue/meteredFree.
func plansPayload(plans ...map[string]any) string {
	b, _ := json.Marshal(map[string]any{"data": plans})
	return string(b)
}

var (
	ptrTrue  = true
	ptrFalse = false
)

func planEnt(key, typ string, booleanValue *bool, limitValue *int) map[string]any {
	return map[string]any{
		"booleanValue": booleanValue,
		"limitValue":   limitValue,
		"feature":      map[string]any{"key": key, "name": key, "type": typ},
	}
}

func granted(key string) map[string]any { return planEnt(key, "BOOLEAN", &ptrTrue, nil) }
func denied(key string) map[string]any  { return planEnt(key, "BOOLEAN", &ptrFalse, nil) }

func limit(key string, v int) map[string]any { return planEnt(key, "LIMIT", nil, &v) }

// useFakeLicencia points the plans client at a fake server with an API key set.
// A nil handler points it at a port nothing listens on, which is the transport
// failure a customer sees when Licencia is unreachable.
func useFakeLicencia(t *testing.T, handler http.HandlerFunc) string {
	t.Helper()
	var url string
	if handler != nil {
		srv := httptest.NewServer(handler)
		t.Cleanup(srv.Close)
		url = srv.URL
	} else {
		url = "http://127.0.0.1:1"
	}
	ResetPlansCache()
	t.Cleanup(ResetPlansCache)
	prev := config.AppConfig
	config.AppConfig = &config.Config{LicenciaAPIKey: "lic_test", LicenciaURL: url}
	t.Cleanup(func() { config.AppConfig = prev })
	return url
}

func TestFetchLivePlansMapsLicenciaCatalogue(t *testing.T) {
	url := useFakeLicencia(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/plans" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("x-api-key") != "lic_test" {
			http.Error(w, "no key", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, plansPayload(
			// Another tenant product: must be dropped, the endpoint is not
			// product-filtered.
			map[string]any{
				"slug": "llm-secure-owner", "status": "ACTIVE", "isPublic": true,
				"product": map[string]any{"name": "LLM Gateway"},
			},
			// Unpublished plan: not shown in the in-app pricing table.
			map[string]any{
				"slug": "secret-deal", "status": "ACTIVE", "isPublic": false,
				"product": map[string]any{"name": "ConMan"},
			},
			map[string]any{
				"id": "plan-pro", "slug": "pro", "name": "ConMan Pro",
				"description": "live description", "status": "ACTIVE", "isPublic": true,
				"billingCycle": "YEARLY", "currency": "INR", "basePrice": "1499.00",
				"product":      map[string]any{"name": "ConMan"},
				"entitlements": []map[string]any{granted("stacks"), denied("sso"), limit("max_hosts", 25)},
			},
			// Unknown slug: still published, with generic presentation.
			map[string]any{
				"id": "plan-team", "slug": "conman-team", "name": "ConMan Team",
				"status": "ACTIVE", "isPublic": true, "currency": "USD", "basePrice": "7",
				"product":      map[string]any{"name": "ConMan"},
				"entitlements": []map[string]any{granted("trivy")},
			},
		))
	})

	got, err := fetchLivePlans(context.Background(), url)
	if err != nil {
		t.Fatalf("fetchLivePlans: %v", err)
	}
	if got.Source != "licencia" {
		t.Errorf("Source = %q, want licencia", got.Source)
	}
	if len(got.Plans) != 2 {
		t.Fatalf("got %d plans, want 2 (unpublished and other-product plans excluded): %+v", len(got.Plans), got.Plans)
	}

	pro := got.Plans[0]
	if pro.Slug != "pro" || pro.ID != "plan-pro" {
		t.Errorf("plan 0 = %s/%s", pro.ID, pro.Slug)
	}
	if pro.MonthlyPriceUSD != 1499 {
		t.Errorf("MonthlyPriceUSD = %d, want 1499 from \"1499.00\"", pro.MonthlyPriceUSD)
	}
	if pro.Currency != "INR" || pro.BillingCycle != "YEARLY" {
		t.Errorf("currency/cycle = %s/%s, want INR/YEARLY from Licencia", pro.Currency, pro.BillingCycle)
	}
	if pro.Description != "live description" {
		t.Errorf("Description = %q, want the live text", pro.Description)
	}
	// Only granted booleans count as features.
	found := map[string]bool{}
	for _, f := range pro.Features {
		found[f] = true
	}
	if !found["stacks"] || found["sso"] {
		t.Errorf("Features = %v, want stacks granted and sso absent", pro.Features)
	}
	if pro.MaxHosts != 25 {
		t.Errorf("MaxHosts = %d, want the live limit of 25", pro.MaxHosts)
	}
	// The bundled marketing copy survives for a known slug.
	if pro.Badge == "" || len(pro.Benefits) == 0 {
		t.Errorf("bundled presentation lost for a known slug: %+v", pro)
	}

	team := got.Plans[1]
	if team.Tier != "team" {
		t.Errorf("unknown plan Tier = %q, want the conman- prefix stripped", team.Tier)
	}
	if team.Name != "ConMan Team" || team.CheckoutURL == "" {
		t.Errorf("unknown plan presentation = %+v", team)
	}
}

func TestFetchLivePlansHostsLimitSemantics(t *testing.T) {
	cases := []struct {
		name string
		ents []map[string]any
		want int
	}{
		{
			name: "explicit limit",
			ents: []map[string]any{limit("max_hosts", 3)},
			want: 3,
		},
		{
			name: "zero limit is unlimited",
			ents: []map[string]any{limit("max_hosts", 0)},
			want: -1,
		},
		{
			name: "negative limit is unlimited",
			ents: []map[string]any{limit("max_hosts", -1)},
			want: -1,
		},
		{
			name: "omitted limit is unlimited",
			ents: []map[string]any{granted("stacks")},
			want: -1,
		},
		{
			name: "no entitlement rows keeps the bundled number",
			ents: nil,
			want: 10, // bundled "pro" default
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			url := useFakeLicencia(t, func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprint(w, plansPayload(map[string]any{
					"slug": "pro", "status": "ACTIVE", "isPublic": true,
					"product":      map[string]any{"name": "ConMan"},
					"entitlements": tc.ents,
				}))
			})
			got, err := fetchLivePlans(context.Background(), url)
			if err != nil {
				t.Fatalf("fetchLivePlans: %v", err)
			}
			if got.Plans[0].MaxHosts != tc.want {
				t.Errorf("MaxHosts = %d, want %d", got.Plans[0].MaxHosts, tc.want)
			}
		})
	}
}

func TestFetchLivePlansErrors(t *testing.T) {
	t.Run("no api key", func(t *testing.T) {
		prev := config.AppConfig
		config.AppConfig = nil
		t.Cleanup(func() { config.AppConfig = prev })
		if _, err := fetchLivePlans(context.Background(), "https://licencia.example"); err != errNoAPIKey {
			t.Errorf("err = %v, want errNoAPIKey", err)
		}
	})

	t.Run("no conman plans", func(t *testing.T) {
		url := useFakeLicencia(t, func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, plansPayload(map[string]any{
				"slug": "modushi-enterprise", "status": "ACTIVE", "isPublic": true,
				"product": map[string]any{"name": "Modushi"},
			}))
		})
		if _, err := fetchLivePlans(context.Background(), url); err != errNoConmanPlans {
			t.Errorf("err = %v, want errNoConmanPlans", err)
		}
	})

	t.Run("inactive plans are skipped", func(t *testing.T) {
		url := useFakeLicencia(t, func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, plansPayload(map[string]any{
				"slug": "pro", "status": "ARCHIVED", "isPublic": true,
				"product": map[string]any{"name": "ConMan"},
			}))
		})
		if _, err := fetchLivePlans(context.Background(), url); err != errNoConmanPlans {
			t.Errorf("err = %v, want errNoConmanPlans for an archived plan", err)
		}
	})

	t.Run("http error", func(t *testing.T) {
		url := useFakeLicencia(t, func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "boom", http.StatusBadGateway)
		})
		if _, err := fetchLivePlans(context.Background(), url); err == nil {
			t.Error("want an error on a 5xx")
		}
	})

	t.Run("malformed body", func(t *testing.T) {
		url := useFakeLicencia(t, func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, "<html>not json</html>")
		})
		if _, err := fetchLivePlans(context.Background(), url); err == nil {
			t.Error("want an error on a non-JSON body")
		}
	})
}

func decodePlans(t *testing.T, h *LicenseHandler) *plansResponse {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/license/plans", nil)
	rec := httptest.NewRecorder()
	h.GetPlans(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var body plansResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v (%s)", err, rec.Body.String())
	}
	return &body
}

func TestGetPlansCachesLiveCatalogue(t *testing.T) {
	calls := 0
	url := useFakeLicencia(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		fmt.Fprint(w, plansPayload(map[string]any{
			"slug": "community", "status": "ACTIVE", "isPublic": true,
			"product":      map[string]any{"name": "ConMan"},
			"entitlements": []map[string]any{granted("trivy")},
		}))
	})

	h := &LicenseHandler{}
	first := decodePlans(t, h)
	if first.Source != "licencia" || len(first.Plans) != 1 {
		t.Fatalf("first = %+v", first)
	}
	if first.LicenciaURL != url || first.Provider == "" {
		t.Errorf("response lost provider/licencia_url: %+v", first)
	}
	second := decodePlans(t, h)
	if calls != 1 {
		t.Errorf("Licencia called %d times, want the cache to serve the second request", calls)
	}
	if second.Source != "licencia" {
		t.Errorf("cached Source = %q", second.Source)
	}
}

func TestGetPlansFallsBackToBundledWhenLicenciaIsDown(t *testing.T) {
	// An unreachable Licencia must still return the bundled catalogue rather
	// than an error, so the pricing modal never blanks out.
	useFakeLicencia(t, nil)
	fallback := decodePlans(t, &LicenseHandler{})
	if fallback.Source != "bundled" {
		t.Errorf("Source = %q, want bundled when Licencia is down", fallback.Source)
	}
	if len(fallback.Plans) == 0 {
		t.Fatal("bundled catalogue is empty")
	}
	for _, p := range fallback.Plans {
		if p.Slug == "" || p.Name == "" || len(p.Features) == 0 {
			t.Errorf("bundled plan is unusable: %+v", p)
		}
	}
}

func TestParseMoney(t *testing.T) {
	cases := []struct {
		in   string
		want int
		ok   bool
	}{
		{"19", 19, true},
		{"19.00", 19, true},
		{"19.50", 19, true},
		{"19.5", 19, true},
		{"0", 0, true},
		{"0.00", 0, true},
		{"", 0, false},
		{"abc", 0, false},
		{"$1,499.00", 1499, true},
		{"1.234", 1, true},
	}
	for _, tc := range cases {
		got, ok := parseMoney(tc.in)
		if ok != tc.ok || got != tc.want {
			t.Errorf("parseMoney(%q) = %d,%v want %d,%v", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

func TestPlanCatalogueSlugsMatchLicencia(t *testing.T) {
	// The bundled catalogue doubles as the presentation layer for live plans,
	// and the merge is by slug, so its slugs must be the ones Licencia uses.
	slugs := map[string]bool{}
	for _, p := range planCatalogue("https://licencia.example") {
		slugs[p.Slug] = true
	}
	for _, want := range []string{"community", "pro", "enterprise"} {
		if !slugs[want] {
			t.Errorf("bundled catalogue missing slug %q; Licencia plans are merged by slug", want)
		}
	}
}

func TestPlanCatalogueCheckoutURL(t *testing.T) {
	plans := planCatalogue("https://licencia.example/")
	for _, p := range plans {
		want := "https://licencia.example/pricing"
		if p.MonthlyPriceUSD == 0 {
			// A free plan has nothing to check out.
			want = ""
		}
		if p.CheckoutURL != want {
			t.Errorf("%s CheckoutURL = %q, want %q", p.Slug, p.CheckoutURL, want)
		}
	}
}
