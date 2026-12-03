package agent

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"conman-agent/pkg/protocol"
)

func newTestBuffer(t *testing.T) *ReportBuffer {
	t.Helper()
	dir := t.TempDir()
	return &ReportBuffer{path: filepath.Join(dir, "report-buffer.jsonl")}
}

func TestReportBufferEnqueueDrainRoundTrip(t *testing.T) {
	b := newTestBuffer(t)

	b.Enqueue(protocol.AgentReport{AgentID: "a"})
	b.Enqueue(protocol.AgentReport{AgentID: "b"})
	b.Enqueue(protocol.AgentReport{AgentID: "c"})

	if got := b.Size(); got != 3 {
		t.Fatalf("Size() = %d, want 3", got)
	}

	reports := b.Drain()
	if len(reports) != 3 {
		t.Fatalf("Drain() returned %d reports, want 3", len(reports))
	}
	for i, want := range []string{"a", "b", "c"} {
		if reports[i].AgentID != want {
			t.Errorf("reports[%d].AgentID = %q, want %q", i, reports[i].AgentID, want)
		}
	}
	if got := b.Size(); got != 0 {
		t.Errorf("Size() after Drain = %d, want 0", got)
	}
}

func TestReportBufferCountsLinesOverScannerDefaultLimit(t *testing.T) {
	b := newTestBuffer(t)

	big := make([]byte, 200*1024)
	for i := range big {
		big[i] = 'x'
	}
	line := `{"agent_id":"` + string(big) + `"}`
	if err := os.WriteFile(b.path, []byte(line+"\n"+line+"\n"), 0644); err != nil {
		t.Fatal(err)
	}

	// A >64KB line must still be counted, otherwise maxBufferSize is never enforced.
	if got := b.Size(); got != 2 {
		t.Fatalf("Size() = %d, want 2 (large lines must be counted)", got)
	}
}

func TestDrainBufferReenqueuesAllRemainingOnFailure(t *testing.T) {
	// ServerURL is empty so every POST fails immediately; the failed AND all
	// remaining untried reports must be re-buffered in order.
	a := &Agent{
		cfg:    &Config{AgentID: "test"},
		buffer: newTestBuffer(t),
	}

	a.buffer.Enqueue(protocol.AgentReport{AgentID: "r1"})
	a.buffer.Enqueue(protocol.AgentReport{AgentID: "r2"})
	a.buffer.Enqueue(protocol.AgentReport{AgentID: "r3"})

	a.drainBuffer(context.Background())

	if got := a.buffer.Size(); got != 3 {
		t.Fatalf("buffer size after failed drain = %d, want 3 (no reports may be dropped)", got)
	}
	remaining := a.buffer.Drain()
	for i, want := range []string{"r1", "r2", "r3"} {
		if remaining[i].AgentID != want {
			t.Errorf("order preserved: remaining[%d] = %q, want %q", i, remaining[i].AgentID, want)
		}
	}
}

func TestDrainBufferRetainsTransientRejectionsAndRemainingReports(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "temporarily unavailable", http.StatusTooManyRequests)
	}))
	defer server.Close()

	a := &Agent{
		cfg:    &Config{AgentID: "test", ServerURL: server.URL},
		buffer: newTestBuffer(t),
	}
	a.buffer.Enqueue(protocol.AgentReport{AgentID: "r1"})
	a.buffer.Enqueue(protocol.AgentReport{AgentID: "r2"})
	a.buffer.Enqueue(protocol.AgentReport{AgentID: "r3"})

	a.drainBuffer(context.Background())

	if got := a.buffer.Size(); got != 3 {
		t.Fatalf("buffer size after 429 = %d, want 3", got)
	}
	remaining := a.buffer.Drain()
	for i, want := range []string{"r1", "r2", "r3"} {
		if i >= len(remaining) || remaining[i].AgentID != want {
			t.Fatalf("remaining[%d] = %v, want %q", i, remaining, want)
		}
	}
}

func TestDrainBufferDropsPermanentValidationRejections(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "invalid report", http.StatusUnprocessableEntity)
	}))
	defer server.Close()

	a := &Agent{
		cfg:    &Config{AgentID: "test", ServerURL: server.URL},
		buffer: newTestBuffer(t),
	}
	a.buffer.Enqueue(protocol.AgentReport{AgentID: "r1"})
	a.buffer.Enqueue(protocol.AgentReport{AgentID: "r2"})

	a.drainBuffer(context.Background())

	if got := a.buffer.Size(); got != 0 {
		t.Fatalf("buffer size after permanent 422 rejections = %d, want 0", got)
	}
}

func TestScrapeURLScheme(t *testing.T) {
	if got := scrapeURLScheme(&Config{}); got != "http" {
		t.Fatalf("plain listener scheme = %q, want http", got)
	}
	if got := scrapeURLScheme(&Config{TLSCert: "cert.pem", TLSKey: "key.pem"}); got != "https" {
		t.Fatalf("TLS listener scheme = %q, want https", got)
	}
}

func TestHealthStatusLocked(t *testing.T) {
	newAgent := func() *Agent {
		return &Agent{cfg: &Config{}, buffer: newTestBuffer(t)}
	}

	tests := []struct {
		name  string
		setup func(a *Agent)
		want  string
	}{
		{"healthy by default", func(a *Agent) {}, "healthy"},
		{"degraded on push failure", func(a *Agent) { a.pushFailures = 1 }, "degraded"},
		{"degraded on heartbeat failure", func(a *Agent) { a.heartbeatFailures = 1 }, "degraded"},
		{"degraded on register failure", func(a *Agent) { a.registerFailed = true }, "degraded"},
		{"degraded with buffered reports", func(a *Agent) { a.buffer.Enqueue(protocol.AgentReport{}) }, "degraded"},
		{"unhealthy when unregistered and repeated failures", func(a *Agent) {
			a.registered = false
			a.pushFailures = 3
		}, "unhealthy"},
		{"degraded when registered with failures", func(a *Agent) {
			a.registered = true
			a.pushFailures = 5
		}, "degraded"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := newAgent()
			tt.setup(a)
			if got := a.healthStatusLocked(); got != tt.want {
				t.Errorf("healthStatusLocked() = %q, want %q", got, tt.want)
			}
		})
	}
}
