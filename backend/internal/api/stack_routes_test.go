package api_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"conman-backend/internal/api"
	"conman-backend/internal/authz"
	"conman-backend/internal/license"
	"conman-backend/internal/middleware"
	"conman-backend/internal/models"

	"github.com/glebarez/sqlite"
	"github.com/go-chi/chi/v5"
	"gorm.io/gorm"
)

// Import/export is a newly added surface and its authorization is the part most
// likely to regress: seven routes sit behind stacks:write, and all three
// agent-proxied stack groups are expected to be licence-gated. A route added into
// the wrong group silently inherits the wrong policy, so this pins the decision
// for every one of them.

type stackRouteCase struct {
	method string
	path   string
}

func stackRoutesTestHandler(t *testing.T) http.Handler {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&models.Agent{}, &models.AgentSnapshot{}, &models.LicenseCache{}); err != nil {
		t.Fatal(err)
	}
	authz.InitCasbin(db)

	mw := middleware.NewMiddleware(db)
	agentHandler := api.NewAgentHandler(db, nil, nil, nil)
	t.Cleanup(func() { _ = agentHandler.Close(context.Background()) })

	router := chi.NewRouter()
	agentHandler.RegisterRoutes(router, mw.RequirePermission, middleware.RequireFeature)
	return router
}

func stackRoutesRequest(router http.Handler, role string, features []string, method, path string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader("{}"))
	ctx := context.WithValue(req.Context(), models.RoleContextKey, role)
	ctx = context.WithValue(ctx, models.LicenseContextKey, &license.LicenseState{
		Tier:     models.TierEnterprise,
		Features: features,
	})
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req.WithContext(ctx))
	return rec
}

func stackImportExportRoutes() []stackRouteCase {
	const base = "/agents/missing-agent/stacks"
	return []stackRouteCase{
		{http.MethodPost, base + "/import/archive"},
		{http.MethodPost, base + "/import/directory"},
		{http.MethodPost, base + "/import/git"},
		{http.MethodPost, base + "/import/commit"},
		{http.MethodGet, base + "/demo/export/summary"},
		{http.MethodGet, base + "/demo/export/archive"},
		{http.MethodPost, base + "/demo/export/git"},
	}
}

func TestStackImportExportRoutesDenyViewer(t *testing.T) {
	router := stackRoutesTestHandler(t)
	features := models.DefaultFeatures(models.TierEnterprise)

	for _, rt := range stackImportExportRoutes() {
		t.Run(rt.method+" "+rt.path, func(t *testing.T) {
			rec := stackRoutesRequest(router, "viewer", features, rt.method, rt.path)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("status = %d, want 403: %s", rec.Code, rec.Body.String())
			}
		})
	}
}

func TestStackImportExportRoutesRequireStacksFeature(t *testing.T) {
	router := stackRoutesTestHandler(t)
	// An admin on a plan without the stacks feature must be refused by the licence
	// gate before RBAC or the agent lookup runs. This is the gate the proxied
	// stack routes used to be missing entirely.
	community := models.DefaultFeatures(models.TierCommunity)
	for _, f := range community {
		if f == "stacks" {
			t.Fatal("expected the community plan to lack the stacks feature")
		}
	}

	for _, rt := range stackImportExportRoutes() {
		t.Run(rt.method+" "+rt.path, func(t *testing.T) {
			rec := stackRoutesRequest(router, "admin", community, rt.method, rt.path)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("status = %d, want 403: %s", rec.Code, rec.Body.String())
			}
			if !strings.Contains(rec.Body.String(), "license_required") {
				t.Errorf("refusal should be a licence error, got %s", rec.Body.String())
			}
		})
	}
}

func TestStackImportExportRoutesReachHandlerForAdmin(t *testing.T) {
	router := stackRoutesTestHandler(t)
	features := models.DefaultFeatures(models.TierEnterprise)

	// The agent does not exist, so a permitted request must fail at the agent
	// lookup (404 "Agent not found") rather than at a gate (403) or as an
	// unregistered route (405).
	for _, rt := range stackImportExportRoutes() {
		t.Run(rt.method+" "+rt.path, func(t *testing.T) {
			rec := stackRoutesRequest(router, "admin", features, rt.method, rt.path)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("status = %d, want 404 from the agent lookup: %s", rec.Code, rec.Body.String())
			}
			if !strings.Contains(rec.Body.String(), "Agent not found") {
				t.Errorf("expected the agent lookup to answer, got %s", rec.Body.String())
			}
		})
	}
}

func TestProxiedStackRoutesRequireStacksFeature(t *testing.T) {
	router := stackRoutesTestHandler(t)
	community := models.DefaultFeatures(models.TierCommunity)

	// Reading stacks is the easiest gate to miss: the list and config endpoints
	// live in their own groups.
	for _, rt := range []stackRouteCase{
		{http.MethodGet, "/agents/missing-agent/stacks"},
		{http.MethodGet, "/agents/missing-agent/stacks/demo/config"},
		{http.MethodPost, "/agents/missing-agent/stacks"},
		{http.MethodPost, "/agents/missing-agent/stacks/demo/up"},
		{http.MethodDelete, "/agents/missing-agent/stacks/demo"},
		{http.MethodPost, "/agents/missing-agent/stacks/demo/scale"},
	} {
		t.Run(rt.method+" "+rt.path, func(t *testing.T) {
			rec := stackRoutesRequest(router, "admin", community, rt.method, rt.path)
			if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "license_required") {
				t.Fatalf("status = %d, want 403 license_required: %s", rec.Code, rec.Body.String())
			}
		})
	}
}

// Scale is a write inside the stacks feature group: a viewer must be refused by
// RBAC, a Community licence by the feature gate, and a permitted admin must reach
// the handler (the agent lookup answers 404 for an unknown agent).
func TestProxyScaleStackRoute(t *testing.T) {
	router := stackRoutesTestHandler(t)
	enterprise := models.DefaultFeatures(models.TierEnterprise)
	community := models.DefaultFeatures(models.TierCommunity)
	const path = "/agents/missing-agent/stacks/demo/scale"

	t.Run("viewer denied", func(t *testing.T) {
		rec := stackRoutesRequest(router, "viewer", enterprise, http.MethodPost, path)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403: %s", rec.Code, rec.Body.String())
		}
	})
	t.Run("community licence refused", func(t *testing.T) {
		rec := stackRoutesRequest(router, "admin", community, http.MethodPost, path)
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "license_required") {
			t.Fatalf("status = %d, want 403 license_required: %s", rec.Code, rec.Body.String())
		}
	})
	t.Run("admin reaches handler", func(t *testing.T) {
		rec := stackRoutesRequest(router, "admin", enterprise, http.MethodPost, path)
		if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "Agent not found") {
			t.Fatalf("status = %d, want 404 from agent lookup: %s", rec.Code, rec.Body.String())
		}
	})
}
