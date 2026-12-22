package api

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"conman-backend/internal/config"
	"conman-backend/pkg/protocol"

	"github.com/go-chi/chi/v5"
)

const (
	detailTestDigest = "sha256:d9e853e87e55526f6b2917df91a2115c36dd7c696a35be12163d44e6e2a4b6bc"
	detailTestName   = "docker.io/library/alpine:3.20"
)

func detailTestHandler(client *http.Client, images []protocol.Image) http.Handler {
	handler := &AgentHandler{
		agents: map[string]*AgentState{
			"agent-1": {
				ID:        "agent-1",
				Name:      "test-agent",
				ScrapeURL: "https://agent.example.test:5073",
				Images:    images,
			},
		},
		proxyHTTPClient: client,
	}
	r := chi.NewRouter()
	r.Get("/agents/{id}/images/{imageId}", handler.ProxyInspectImage)
	return r
}

// The Images list publishes each image's digest as its id and links the detail
// page with it, but the agent resolves images by name only, so a digest-keyed
// detail request always 404ed and the page rendered "Failed to Load Image
// Details". The backend holds the digest -> name mapping in the inventory the
// agent pushed and must use it.
func TestProxyInspectImageResolvesDigestToImageName(t *testing.T) {
	oldConfig := config.AppConfig
	config.AppConfig = &config.Config{
		AgentToken:           "strong-agent-psk-0123456789abcdef",
		AgentScrapeAllowlist: "agent.example.test",
	}
	defer func() { config.AppConfig = oldConfig }()

	var gotQuery string
	client := &http.Client{Transport: roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		gotQuery = r.URL.Query().Get("id")
		// Mirror the agent: names resolve, digests do not.
		if gotQuery != detailTestName {
			return &http.Response{
				StatusCode: http.StatusNotFound,
				Header:     http.Header{"Content-Type": []string{"text/plain"}},
				Body:       io.NopCloser(strings.NewReader("image " + gotQuery + ": not found\n")),
				Request:    r,
			}, nil
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"Id":"` + detailTestDigest + `","RepoTags":["` + detailTestName + `"],"Size":3641182}`)),
			Request:    r,
		}, nil
	})}

	images := []protocol.Image{{
		ID:          detailTestDigest,
		RepoTags:    []string{detailTestName},
		RepoDigests: []string{detailTestDigest},
		Size:        3641182,
	}}

	cases := []struct {
		name    string
		form    string
		encoded bool
	}{
		{"raw digest", detailTestDigest, false},
		{"percent-encoded digest", strings.ReplaceAll(detailTestDigest, ":", "%3A"), true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			detailTestHandler(client, images).ServeHTTP(rec, httptest.NewRequest("GET", "/agents/agent-1/images/"+tc.form, nil))

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
			}
			if gotQuery != detailTestName {
				t.Errorf("agent looked up %q, want the image name %q", gotQuery, detailTestName)
			}
			if body := rec.Body.String(); !strings.Contains(body, detailTestName) {
				t.Errorf("body = %s, want the inspected image", body)
			}
		})
	}
}

// An image the inventory knows nothing about must reach the agent untouched, so
// a genuinely absent image reports as absent rather than being rewritten into
// some other image.
func TestProxyInspectImagePassesUnknownReferenceThrough(t *testing.T) {
	oldConfig := config.AppConfig
	config.AppConfig = &config.Config{
		AgentToken:           "strong-agent-psk-0123456789abcdef",
		AgentScrapeAllowlist: "agent.example.test",
	}
	defer func() { config.AppConfig = oldConfig }()

	var gotQuery string
	client := &http.Client{Transport: roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		gotQuery = r.URL.Query().Get("id")
		return &http.Response{
			StatusCode: http.StatusNotFound,
			Header:     http.Header{"Content-Type": []string{"text/plain"}},
			Body:       io.NopCloser(strings.NewReader("image not found\n")),
			Request:    r,
		}, nil
	})}

	images := []protocol.Image{{
		ID:       "sha256:aaaa1111",
		RepoTags: []string{"docker.io/library/nginx:1.27"},
	}}

	rec := httptest.NewRecorder()
	detailTestHandler(client, images).ServeHTTP(rec, httptest.NewRequest("GET", "/agents/agent-1/images/sha256:bbbb2222", nil))

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
	if gotQuery != "sha256:bbbb2222" {
		t.Errorf("agent looked up %q, want the requested reference unchanged", gotQuery)
	}
}
