package api_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"conman-backend/internal/api"
	"conman-backend/internal/authz"
	"conman-backend/internal/config"
	"conman-backend/internal/license"
	"conman-backend/internal/middleware"
	"conman-backend/internal/models"

	"github.com/glebarez/sqlite"
	"github.com/go-chi/chi/v5"
	"gorm.io/gorm"
)

func swarmRouteConfig(t *testing.T) {
	t.Helper()
	old := config.AppConfig
	config.AppConfig = &config.Config{
		AgentToken:           "strong-agent-psk-0123456789abcdef",
		AgentScrapeAllowlist: "m1.example.test,m2.example.test",
	}
	t.Cleanup(func() { config.AppConfig = old })
}

func TestSwarmRoutesGatedByFeatureAndRBAC(t *testing.T) {
	swarmRouteConfig(t)
	router := swarmRoutesTestHandler(t)

	community := models.DefaultFeatures(models.TierCommunity)
	rec := swarmRoutesRequest(router, "admin", community, http.MethodGet, "/swarm/clusters")
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "swarm") {
		t.Fatalf("community: status = %d body = %s, want 403 naming swarm", rec.Code, rec.Body.String())
	}

	enterprise := models.DefaultFeatures(models.TierEnterprise)
	if rec := swarmRoutesRequest(router, "viewer", enterprise, http.MethodGet, "/swarm/clusters"); rec.Code != http.StatusOK {
		t.Fatalf("viewer read: status = %d body = %s", rec.Code, rec.Body.String())
	}
	if rec := swarmRoutesRequest(router, "viewer", enterprise, http.MethodPost, "/swarm/clusters/cl-1/services/s1/scale"); rec.Code != http.StatusForbidden {
		t.Fatalf("viewer write: status = %d, want 403", rec.Code)
	}
	// An operator may write; with no such cluster the request reaches routing and gets 404.
	if rec := swarmRoutesRequest(router, "operator", enterprise, http.MethodPost, "/swarm/clusters/cl-1/services/s1/scale"); rec.Code == http.StatusForbidden {
		t.Fatalf("operator write was refused: %s", rec.Body.String())
	}
}

func swarmRoutesTestHandler(t *testing.T) http.Handler {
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
	api.NewSwarmHandler(agentHandler).RegisterRoutes(router, mw.RequirePermission, middleware.RequireFeature)
	return router
}

func swarmRoutesRequest(router http.Handler, role string, features []string, method, path string) *httptest.ResponseRecorder {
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
