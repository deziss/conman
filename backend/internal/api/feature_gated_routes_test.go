package api_test

import (
	"net/http"
	"strings"
	"testing"

	"conman-backend/internal/models"
)

// Three agent-proxied routes carry paid capabilities that Community must not
// even trigger server-side: /system/df runs an expensive du/inspect scan for
// volume sizes (volume_sizes), files/download exfiltrates container files
// (file_download), and /update mutates a running container's limits
// (live_tuning). The UI hides these affordances, but the proxy must refuse on
// its own or a Community licence bypasses the gate by calling the API directly.

func TestSystemDFRequiresVolumeSizesFeature(t *testing.T) {
	router := stackRoutesTestHandler(t)
	community := models.DefaultFeatures(models.TierCommunity)

	rec := stackRoutesRequest(router, "admin", community, http.MethodGet, "/agents/missing-agent/system/df")
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "license_required") {
		t.Fatalf("status = %d, want 403 license_required: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "volume_sizes") {
		t.Errorf("refusal should name the missing feature, got %s", rec.Body.String())
	}

	// With the entitlement the licence gate passes; the missing agent answers 404.
	features := models.DefaultFeatures(models.TierPro)
	rec = stackRoutesRequest(router, "admin", features, http.MethodGet, "/agents/missing-agent/system/df")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 from the agent lookup: %s", rec.Code, rec.Body.String())
	}
}

func TestProxyDownloadFileRequiresFileDownloadFeature(t *testing.T) {
	router := stackRoutesTestHandler(t)
	community := models.DefaultFeatures(models.TierCommunity)
	const path = "/agents/missing-agent/containers/whatever/files/download"

	rec := stackRoutesRequest(router, "admin", community, http.MethodGet, path)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "license_required") {
		t.Fatalf("status = %d, want 403 license_required: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "file_download") {
		t.Errorf("refusal should name the missing feature, got %s", rec.Body.String())
	}

	features := models.DefaultFeatures(models.TierPro)
	rec = stackRoutesRequest(router, "admin", features, http.MethodGet, path)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 from the agent lookup: %s", rec.Code, rec.Body.String())
	}
}

func TestProxyUpdateContainerRequiresLiveTuningFeature(t *testing.T) {
	router := stackRoutesTestHandler(t)
	community := models.DefaultFeatures(models.TierCommunity)
	const path = "/agents/missing-agent/containers/whatever/update"

	rec := stackRoutesRequest(router, "admin", community, http.MethodPost, path)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "license_required") {
		t.Fatalf("status = %d, want 403 license_required: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "live_tuning") {
		t.Errorf("refusal should name the missing feature, got %s", rec.Body.String())
	}

	features := models.DefaultFeatures(models.TierPro)
	rec = stackRoutesRequest(router, "admin", features, http.MethodPost, path)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 from the agent lookup: %s", rec.Code, rec.Body.String())
	}
}
