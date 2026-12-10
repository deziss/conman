package api_test

import (
	"net/http"
	"strings"
	"testing"

	"conman-backend/internal/models"
)

// Reports are a paid capability (feature "reports"); history is ungated and
// needs only reports:read. The gate runs before RBAC and the agent lookup, so a
// Community licence is refused on the reports routes even for an admin.

var reportsFeatureRoutes = []string{
	"/agents/missing-agent/reports/images",
	"/agents/missing-agent/reports/containers",
	"/agents/missing-agent/reports/containers/abc123/series",
	"/agents/missing-agent/reports/volumes",
}

func TestReportsRoutesRequireReportsFeature(t *testing.T) {
	router := stackRoutesTestHandler(t)
	community := models.DefaultFeatures(models.TierCommunity)

	for _, path := range reportsFeatureRoutes {
		t.Run(path, func(t *testing.T) {
			rec := stackRoutesRequest(router, "admin", community, http.MethodGet, path)
			if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "license_required") {
				t.Fatalf("status = %d, want 403 license_required: %s", rec.Code, rec.Body.String())
			}
			if !strings.Contains(rec.Body.String(), "reports") {
				t.Errorf("refusal should name the missing feature, got %s", rec.Body.String())
			}

			pro := models.DefaultFeatures(models.TierPro)
			rec = stackRoutesRequest(router, "admin", pro, http.MethodGet, path)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("status = %d, want 404 from the agent lookup: %s", rec.Code, rec.Body.String())
			}
		})
	}
}

func TestHistoryIsNotFeatureGated(t *testing.T) {
	router := stackRoutesTestHandler(t)
	community := models.DefaultFeatures(models.TierCommunity)

	rec := stackRoutesRequest(router, "admin", community, http.MethodGet, "/agents/missing-agent/history")
	if rec.Code == http.StatusForbidden {
		t.Fatalf("history must not be licence-gated, got 403: %s", rec.Body.String())
	}
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 from the agent lookup: %s", rec.Code, rec.Body.String())
	}
}

func TestReportsRoutesViewerAndRoleChecks(t *testing.T) {
	router := stackRoutesTestHandler(t)
	// RBAC only activates on Enterprise (rbac feature), so use its feature set.
	enterprise := models.DefaultFeatures(models.TierEnterprise)

	// The viewer role carries reports:read, so it reaches the agent lookup (404).
	viewerPaths := append([]string{"/agents/missing-agent/history"}, reportsFeatureRoutes...)
	for _, path := range viewerPaths {
		t.Run("viewer may read "+path, func(t *testing.T) {
			rec := stackRoutesRequest(router, "viewer", enterprise, http.MethodGet, path)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("status = %d, want 404 (permitted, agent missing): %s", rec.Code, rec.Body.String())
			}
		})
	}

	// Roles without reports:read are refused on history and on every report.
	for _, role := range []string{"operator", "some-made-up-role"} {
		for _, path := range viewerPaths {
			t.Run(role+" denied "+path, func(t *testing.T) {
				rec := stackRoutesRequest(router, role, enterprise, http.MethodGet, path)
				if rec.Code != http.StatusForbidden {
					t.Fatalf("status = %d, want 403: %s", rec.Code, rec.Body.String())
				}
			})
		}
	}
}
