package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"conman-backend/internal/tsdb"
	"conman-backend/internal/tsdb/sqlstore"
	"conman-backend/pkg/protocol"

	"github.com/go-chi/chi/v5"
)

func TestParseReportRange(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

	t.Run("preset 1h", func(t *testing.T) {
		r, err := parseReportRange(url.Values{"range": {"1h"}}, now)
		if err != nil {
			t.Fatal(err)
		}
		if r.To.Sub(r.From) != time.Hour || !r.To.Equal(now) {
			t.Fatalf("got %v..%v, want 1h ending now", r.From, r.To)
		}
	})

	t.Run("default is 24h", func(t *testing.T) {
		r, err := parseReportRange(url.Values{}, now)
		if err != nil {
			t.Fatal(err)
		}
		if r.To.Sub(r.From) != 24*time.Hour {
			t.Fatalf("span = %v, want 24h", r.To.Sub(r.From))
		}
	})

	t.Run("from and to", func(t *testing.T) {
		r, err := parseReportRange(url.Values{
			"from": {"2026-12-09T00:00:00+02:00"},
			"to":   {"2026-12-09T06:00:00Z"},
		}, now)
		if err != nil {
			t.Fatal(err)
		}
		if r.From.Location() != time.UTC || r.From.Hour() != 22 {
			t.Fatalf("from = %v, want UTC 22:00 of the previous day", r.From)
		}
		if r.To.Sub(r.From) != 8*time.Hour {
			t.Fatalf("span = %v, want 8h", r.To.Sub(r.From))
		}
	})

	errCases := map[string]url.Values{
		"unknown preset":  {"range": {"2h"}},
		"unparsable from": {"from": {"yesterday"}, "to": {"2026-12-09T06:00:00Z"}},
		"unparsable to":   {"from": {"2026-12-09T00:00:00Z"}, "to": {"soon"}},
		"to equals from":  {"from": {"2026-12-09T00:00:00Z"}, "to": {"2026-12-09T00:00:00Z"}},
		"to before from":  {"from": {"2026-12-09T00:00:00Z"}, "to": {"2026-12-08T00:00:00Z"}},
		"span over 400d":  {"from": {"2025-01-01T00:00:00Z"}, "to": {"2026-12-09T00:00:00Z"}},
		"to only":         {"to": {"2026-12-09T00:00:00Z"}},
	}
	for name, q := range errCases {
		t.Run(name, func(t *testing.T) {
			if _, err := parseReportRange(q, now); err == nil {
				t.Fatalf("parseReportRange(%v) returned no error", q)
			}
		})
	}
}

func warningCodes(ws []reportWarning) map[string]string {
	out := make(map[string]string, len(ws))
	for _, w := range ws {
		out[w.Code] = w.Level
	}
	return out
}

func TestContainerWarningsExitCodes(t *testing.T) {
	cases := []struct {
		name     string
		state    string
		exitCode int
		want     bool
	}{
		{"exit 0 is clean", "exited", 0, false},
		{"exit 143 (SIGTERM) is clean", "exited", exitCodeSIGTERM, false},
		{"exit 1 is flagged", "exited", 1, true},
		{"dead with exit 137 is flagged", "dead", 137, true},
		{"running with a stale code is not flagged", "running", 1, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ws := containerWarnings(protocol.Container{State: tc.state, ExitCode: tc.exitCode}, 0, nil)
			_, got := warningCodes(ws)["exited_nonzero"]
			if got != tc.want {
				t.Fatalf("exited_nonzero present = %v, want %v (%+v)", got, tc.want, ws)
			}
		})
	}
}

func TestContainerWarningsRestartLoopThreshold(t *testing.T) {
	c := protocol.Container{State: "running"}
	if _, ok := warningCodes(containerWarnings(c, restartLoopThreshold-1, nil))["restart_loop"]; ok {
		t.Fatal("restart_loop flagged below the threshold")
	}
	ws := containerWarnings(c, restartLoopThreshold, nil)
	if lvl, ok := warningCodes(ws)["restart_loop"]; !ok || lvl != "error" {
		t.Fatalf("restart_loop at threshold: got %+v", ws)
	}
}

func TestContainerWarningsUsageAndHealth(t *testing.T) {
	c := protocol.Container{State: "running", Health: "unhealthy", OOMKilled: true}
	m := &protocol.ContainerMetrics{MemoryPercent: 90, CPUPercent: 89.9}
	codes := warningCodes(containerWarnings(c, 0, m))
	for code, level := range map[string]string{
		"unhealthy": "error", "oom_killed": "error", "high_memory": "warning",
	} {
		if codes[code] != level {
			t.Errorf("%s level = %q, want %q (all: %v)", code, codes[code], level, codes)
		}
	}
	if _, ok := codes["high_cpu"]; ok {
		t.Error("high_cpu flagged below 90%")
	}
}

// The history endpoint reads a real sqlstore (SQLite) end to end: write one host
// sample inside the window, then check the response shape and the source.
func TestHistoryEndpointReadsSQLiteStore(t *testing.T) {
	db := persistTestDB(t)
	ctx := context.Background()
	store := sqlstore.New(db, "sqlite", tsdb.Retention{
		Raw: 7 * 24 * time.Hour, FiveMinute: 90 * 24 * time.Hour, Hourly: 400 * 24 * time.Hour,
	}, false)
	if err := store.Init(ctx); err != nil {
		t.Fatal(err)
	}
	h := NewAgentHandler(db, store, nil, nil)
	t.Cleanup(func() { _ = h.Close(ctx) })

	const agentID = "history-agent"
	h.mu.Lock()
	h.agents[agentID] = &AgentState{ID: agentID}
	h.mu.Unlock()

	sampleAt := time.Now().UTC().Add(-10 * time.Minute).Truncate(time.Second)
	cpu := 12.5
	if err := store.Write(ctx, &tsdb.Batch{
		AgentID: agentID,
		HostSamples: []tsdb.HostSample{{
			Time: sampleAt, AgentID: agentID, CPUPercent: cpu, MemoryPercent: 40, DiskUsed: 1, DiskTotal: 2, DiskPercent: 50,
		}},
	}); err != nil {
		t.Fatal(err)
	}

	router := chi.NewRouter()
	pass := func(string, string) func(http.Handler) http.Handler {
		return func(next http.Handler) http.Handler { return next }
	}
	featurePass := func(string) func(http.Handler) http.Handler {
		return func(next http.Handler) http.Handler { return next }
	}
	h.registerReportRoutes(router, pass, featurePass)

	req := httptest.NewRequest(http.MethodGet, "/agents/"+agentID+"/history?range=1h", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}

	var resp struct {
		From   string `json:"from"`
		To     string `json:"to"`
		Step   int64  `json:"step"`
		Source string `json:"source"`
		Series struct {
			Host       []map[string]any `json:"host"`
			Disk       []map[string]any `json:"disk"`
			Containers []map[string]any `json:"containers"`
		} `json:"series"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v: %s", err, rec.Body.String())
	}
	if resp.Source != "raw" {
		t.Errorf("source = %q, want raw", resp.Source)
	}
	if resp.Step <= 0 {
		t.Errorf("step = %d, want > 0", resp.Step)
	}
	if !strings.HasSuffix(resp.From, "Z") || !strings.HasSuffix(resp.To, "Z") {
		t.Errorf("from/to not RFC3339 UTC: %q %q", resp.From, resp.To)
	}
	if len(resp.Series.Host) != 1 {
		t.Fatalf("host points = %d, want 1: %s", len(resp.Series.Host), rec.Body.String())
	}
	if got := resp.Series.Host[0]["cpu_percent"]; got != cpu {
		t.Errorf("host cpu_percent = %v, want %v", got, cpu)
	}
	if got := resp.Series.Host[0]["gpu_util"]; got != nil {
		t.Errorf("gpu_util = %v, want null with no GPU", got)
	}
	if len(resp.Series.Disk) != 1 || resp.Series.Disk[0]["host_percent"] != 50.0 {
		t.Errorf("disk series = %v, want one point with host_percent 50", resp.Series.Disk)
	}
	if resp.Series.Containers == nil {
		t.Error("containers series is null, want an array")
	}
}

func diskPt(sec int64, v map[string]float64) tsdb.Point {
	return tsdb.Point{T: time.Unix(sec, 0).UTC(), V: v}
}

// On the raw source host samples (every few seconds) and inventory (once a
// minute) land in different buckets. The disk series must not report the
// Docker split as zero in a bucket that merely has no inventory of its own.
func TestBuildDiskSeriesCarriesAcrossMismatchedBuckets(t *testing.T) {
	host := []tsdb.Point{
		diskPt(1000, map[string]float64{"disk_used": 10, "disk_total": 100, "disk_percent": 10}),
		diskPt(1050, map[string]float64{"disk_used": 11, "disk_total": 100, "disk_percent": 11}),
		diskPt(1100, map[string]float64{"disk_used": 12, "disk_total": 100, "disk_percent": 12}),
	}
	inv := []tsdb.Point{
		diskPt(1000, map[string]float64{"disk_images": 5, "disk_containers": 1, "disk_volumes": 2, "disk_build_cache": 3}),
	}
	got := buildDiskSeries(host, inv, 50*time.Second)
	if len(got) != 3 {
		t.Fatalf("points = %d, want 3: %+v", len(got), got)
	}
	for i, p := range got {
		if p.Images != 5 || p.Containers != 1 || p.Volumes != 2 || p.BuildCache != 3 {
			t.Errorf("point %d docker split = %v/%v/%v/%v, want carried 5/1/2/3", i, p.Images, p.Containers, p.Volumes, p.BuildCache)
		}
		if p.HostPercent == nil {
			t.Errorf("point %d host_percent is null, want a value", i)
		}
	}
}

// A value is not carried past the staleness limit, and nothing is carried
// into a bucket before the first sample of that kind.
func TestBuildDiskSeriesDoesNotCarryStaleOrBackwards(t *testing.T) {
	host := []tsdb.Point{
		diskPt(2000, map[string]float64{"disk_used": 1, "disk_total": 2, "disk_percent": 50}),
	}
	inv := []tsdb.Point{
		diskPt(1000, map[string]float64{"disk_images": 5}),
		diskPt(1900, map[string]float64{"disk_images": 7}),
		diskPt(5000, map[string]float64{"disk_images": 9}),
	}
	got := buildDiskSeries(host, inv, 20*time.Second)
	byT := map[int64]historyDiskPoint{}
	for _, p := range got {
		byT[p.T] = p
	}
	if p := byT[1000]; p.HostPercent != nil || p.Images != 5 {
		t.Errorf("t=1000: host should be null before the first host sample, got %+v", p)
	}
	// 2000 has host data; the latest inventory (1900) is 100s old, within the 2 minute gap.
	if p := byT[2000]; p.HostPercent == nil || p.Images != 7 {
		t.Errorf("t=2000: want host value and carried inventory 7, got %+v", p)
	}
	if p := byT[5000]; p.HostPercent != nil || p.Images != 9 {
		t.Errorf("t=5000: host is 3000s stale and must not carry, got %+v", p)
	}

	// An inventory value older than the gap is dropped, not carried.
	stale := buildDiskSeries(host, []tsdb.Point{diskPt(1000, map[string]float64{"disk_images": 5})}, 20*time.Second)
	for _, p := range stale {
		if p.T == 2000 && p.Images != 0 {
			t.Errorf("stale inventory carried 1000s forward: %+v", p)
		}
	}
}
