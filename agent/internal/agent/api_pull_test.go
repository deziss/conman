package agent

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	conmanruntime "conman-agent/internal/runtime"
)

// pullRuntime is a runtime whose pull behaviour the test sets. Everything else
// refuses, as in unsupportedRuntime.
type pullRuntime struct {
	unsupportedRuntime
	stream    func() (io.ReadCloser, error)
	pull      func() error
	pullCalls int
}

func (p *pullRuntime) PullImageStream(context.Context, string) (io.ReadCloser, error) {
	return p.stream()
}

func (p *pullRuntime) PullImage(context.Context, string) error {
	p.pullCalls++
	return p.pull()
}

func postPull(t *testing.T, rt conmanruntime.ContainerRuntime) *httptest.ResponseRecorder {
	t.Helper()
	a := newRouteTestAgent(t)
	a.runtime = rt
	req := httptest.NewRequest("POST", "/api/images/pull", strings.NewReader(`{"image":"alpine:3"}`))
	req.Header.Set("X-Agent-Token", testServerToken)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	a.scrapeHandler().ServeHTTP(rec, req)
	return rec
}

// containerd reports image.pull as supported but cannot stream progress. The
// pull endpoint must fall back to a blocking pull instead of answering 501, or
// the replica controller can never pull on a containerd host.
func TestPullImageFallsBackWhenStreamingIsUnsupported(t *testing.T) {
	rt := &pullRuntime{
		stream: func() (io.ReadCloser, error) { return nil, conmanruntime.ErrNotSupported },
		pull:   func() error { return nil },
	}
	rec := postPull(t, rt)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%q", rec.Code, rec.Body.String())
	}
	if rt.pullCalls != 1 {
		t.Fatalf("PullImage calls = %d, want 1", rt.pullCalls)
	}
	if !strings.Contains(rec.Body.String(), "alpine:3") {
		t.Fatalf("body %q does not name the pulled image", rec.Body.String())
	}
}

func TestPullImageFallbackReportsFailure(t *testing.T) {
	rt := &pullRuntime{
		stream: func() (io.ReadCloser, error) { return nil, conmanruntime.ErrNotSupported },
		pull:   func() error { return errors.New("manifest unknown") },
	}
	rec := postPull(t, rt)
	if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), "manifest unknown") {
		t.Fatalf("status = %d body=%q, want 500 carrying the pull error", rec.Code, rec.Body.String())
	}
}

func TestPullImageUnsupportedEverywhereStays501(t *testing.T) {
	rt := &pullRuntime{
		stream: func() (io.ReadCloser, error) { return nil, conmanruntime.ErrNotSupported },
		pull:   func() error { return conmanruntime.ErrNotSupported },
	}
	if rec := postPull(t, rt); rec.Code != http.StatusNotImplemented {
		t.Fatalf("status = %d, want 501", rec.Code)
	}
}

// A runtime that can stream is unchanged: the stream is copied through and the
// blocking pull is not used.
func TestPullImageStreamsWhenSupported(t *testing.T) {
	rt := &pullRuntime{
		stream: func() (io.ReadCloser, error) {
			return io.NopCloser(strings.NewReader(`{"status":"Pulling"}` + "\n")), nil
		},
		pull: func() error { t.Error("PullImage must not run when streaming works"); return nil },
	}
	rec := postPull(t, rt)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Pulling") {
		t.Fatalf("status = %d body=%q, want the streamed progress", rec.Code, rec.Body.String())
	}
}
