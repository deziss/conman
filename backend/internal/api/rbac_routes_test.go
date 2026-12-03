package api_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"conman-backend/internal/api"
	"conman-backend/internal/authz"
	"conman-backend/internal/license"
	"conman-backend/internal/middleware"
	"conman-backend/internal/models"
	"conman-backend/internal/service"

	"github.com/glebarez/sqlite"
	"github.com/go-chi/chi/v5"
	"gorm.io/gorm"
)

func sensitiveRoutesTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(
		&models.Environment{},
		&models.Stack{},
		&models.AlertRule{},
		&models.AlertChannel{},
		&models.AlertEvent{},
		&models.LicenseCache{},
	); err != nil {
		t.Fatal(err)
	}
	authz.InitCasbin(db)
	return db
}

func sensitiveRequest(router http.Handler, role, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	ctx := context.WithValue(req.Context(), models.RoleContextKey, role)
	ctx = context.WithValue(ctx, models.LicenseContextKey, &license.LicenseState{
		Tier:     models.TierEnterprise,
		Features: models.DefaultFeatures(models.TierEnterprise),
	})
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req.WithContext(ctx))
	return rec
}

func TestSensitiveRouteGroupsDenyViewerWritesAndKeepAdminAccess(t *testing.T) {
	db := sensitiveRoutesTestDB(t)
	mw := middleware.NewMiddleware(db)
	router := chi.NewRouter()

	api.NewEnvironmentHandler(db).RegisterRoutes(router, mw.RequirePermission)
	api.NewAlertHandler(db).RegisterRoutes(router, mw.RequirePermission)
	api.NewStackHandler(db).RegisterRoutes(router, mw.RequirePermission, func(string) func(http.Handler) http.Handler {
		return func(next http.Handler) http.Handler { return next }
	})
	api.NewScannerHandler().RegisterRoutes(router, mw.RequirePermission)
	api.NewLicenseHandler(license.NewLicenseService(db)).RegisterRoutes(router, mw.RequirePermission)

	viewerWrites := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodPost, "/environments/", `{"name":"prod"}`},
		{http.MethodDelete, "/environments/1", ""},
		{http.MethodPost, "/alerts/rules", `{"name":"rule","type":"test"}`},
		{http.MethodPost, "/alerts/channels", `{"name":"channel"}`},
		{http.MethodPost, "/stacks/", `{}`},
		{http.MethodPut, "/stacks/1", `{}`},
		{http.MethodPost, "/stacks/1/stop", ""},
		{http.MethodPost, "/scanner/trivy/start", ""},
		{http.MethodPost, "/scanner/trivy/stop", ""},
		{http.MethodPost, "/scanner/trivy/prune-cache", ""},
		{http.MethodPost, "/license/activate", `{}`},
		{http.MethodPost, "/license/deactivate", ""},
		{http.MethodPost, "/license/validate", ""},
	}
	for _, tc := range viewerWrites {
		t.Run("viewer denied "+tc.method+" "+tc.path, func(t *testing.T) {
			rec := sensitiveRequest(router, "viewer", tc.method, tc.path, tc.body)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("status = %d, want 403: %s", rec.Code, rec.Body.String())
			}
		})
	}

	// Admin wildcard access must remain intact. These requests reach their
	// handlers (or ordinary validation) rather than being denied by RBAC.
	if rec := sensitiveRequest(router, "admin", http.MethodPost, "/environments/", `{"name":"admin-env"}`); rec.Code != http.StatusCreated {
		t.Fatalf("admin environment write status = %d, want 201: %s", rec.Code, rec.Body.String())
	}
	if rec := sensitiveRequest(router, "admin", http.MethodPost, "/alerts/channels", `{"name":"admin-channel","config":{"api_key":"secret"}}`); rec.Code != http.StatusCreated {
		t.Fatalf("admin alert write status = %d, want 201: %s", rec.Code, rec.Body.String())
	}
	if rec := sensitiveRequest(router, "admin", http.MethodPost, "/stacks/", `{}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("admin stack write should reach request validation, got %d: %s", rec.Code, rec.Body.String())
	}
	if rec := sensitiveRequest(router, "admin", http.MethodPost, "/license/activate", `{}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("admin license write should reach request validation, got %d: %s", rec.Code, rec.Body.String())
	}
}

// TestAuditTrailRequiresReadPermission pins the /activities authorization gate
// exactly as cmd/server/main.go wires it: the Enterprise audit_logs feature
// alone must not expose the audit trail, a role also needs activities:read.
func TestAuditTrailRequiresReadPermission(t *testing.T) {
	db := sensitiveRoutesTestDB(t)
	if err := db.AutoMigrate(&models.Activity{}); err != nil {
		t.Fatal(err)
	}
	mw := middleware.NewMiddleware(db)
	router := chi.NewRouter()
	activityHandler := api.NewActivityHandler(service.NewActivityService(db))
	router.Route("/activities", func(r chi.Router) {
		r.Use(middleware.RequireFeature("audit_logs"))
		r.Use(mw.RequirePermission("activities", "read"))
		r.Get("/", activityHandler.ListActivities)
		r.Get("/stats", activityHandler.GetStats)
	})

	// API keys inherit their owner's role, so viewer/operator below also cover
	// key-authenticated callers.
	for _, role := range []string{"viewer", "operator", "some-made-up-role"} {
		for _, path := range []string{"/activities", "/activities/stats"} {
			t.Run(role+" denied "+path, func(t *testing.T) {
				if rec := sensitiveRequest(router, role, http.MethodGet, path, ""); rec.Code != http.StatusForbidden {
					t.Fatalf("status = %d, want 403: %s", rec.Code, rec.Body.String())
				}
			})
		}
	}

	for _, path := range []string{"/activities", "/activities/stats"} {
		if rec := sensitiveRequest(router, "admin", http.MethodGet, path, ""); rec.Code != http.StatusOK {
			t.Fatalf("admin %s status = %d, want 200: %s", path, rec.Code, rec.Body.String())
		}
	}

	// The license gate still applies on top of the permission: an admin on a
	// non-Enterprise license is refused before RBAC is consulted.
	req := httptest.NewRequest(http.MethodGet, "/activities", nil)
	ctx := context.WithValue(req.Context(), models.RoleContextKey, "admin")
	ctx = context.WithValue(ctx, models.LicenseContextKey, &license.LicenseState{
		Tier:     models.TierCommunity,
		Features: models.DefaultFeatures(models.TierCommunity),
	})
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req.WithContext(ctx))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("community-tier admin status = %d, want 403", rec.Code)
	}
}

func TestStackEnvironmentRequiresDedicatedSecretPermission(t *testing.T) {
	db := sensitiveRoutesTestDB(t)
	stack := models.Stack{Name: "sensitive-stack", EnvContent: "TOKEN=stack-secret-canary"}
	if err := db.Create(&stack).Error; err != nil {
		t.Fatal(err)
	}
	mw := middleware.NewMiddleware(db)
	router := chi.NewRouter()
	api.NewStackHandler(db).RegisterRoutes(router, mw.RequirePermission, func(string) func(http.Handler) http.Handler {
		return func(next http.Handler) http.Handler { return next }
	})

	path := "/stacks/" + strconv.FormatUint(uint64(stack.ID), 10) + "/environment"
	if rec := sensitiveRequest(router, "viewer", http.MethodGet, path, ""); rec.Code != http.StatusForbidden {
		t.Fatalf("viewer secret endpoint status = %d, want 403", rec.Code)
	}
	rec := sensitiveRequest(router, "admin", http.MethodGet, path, "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "stack-secret-canary") {
		t.Fatalf("admin secret endpoint status/body = %d/%s", rec.Code, rec.Body.String())
	}
}
