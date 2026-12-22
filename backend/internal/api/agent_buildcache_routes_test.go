package api_test

import (
	"net/http"
	"testing"

	"conman-backend/internal/models"
)

// Clear build cache is a destructive host mutation: it sits in the same
// containers:write group as the system-wide prune. A route dropped into the
// read group by mistake would let a viewer delete host state, so the write gate
// is pinned here the same way the stack routes pin theirs.

func TestBuildCachePruneRouteDeniesViewer(t *testing.T) {
	router := stackRoutesTestHandler(t)
	features := models.DefaultFeatures(models.TierEnterprise)

	rec := stackRoutesRequest(router, "viewer", features, http.MethodPost, "/agents/missing-agent/system/build-cache/prune")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403: %s", rec.Code, rec.Body.String())
	}
}

func TestBuildCachePruneRouteReachesAgentLookupForWriter(t *testing.T) {
	router := stackRoutesTestHandler(t)
	features := models.DefaultFeatures(models.TierEnterprise)

	// The write gate passes, so the request proceeds to the agent lookup, which
	// answers 404 for an unknown host. Anything else (403/405) means the route is
	// not registered in the group the prune lives in.
	rec := stackRoutesRequest(router, "admin", features, http.MethodPost, "/agents/missing-agent/system/build-cache/prune")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 from the agent lookup: %s", rec.Code, rec.Body.String())
	}
}
