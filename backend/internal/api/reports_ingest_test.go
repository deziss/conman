package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"conman-backend/internal/tsdb"
	"conman-backend/internal/tsdb/sqlstore"
	"conman-backend/pkg/protocol"

	"github.com/go-chi/chi/v5"
)

// These tests push backdated agent reports through the real ingest path
// (applyReport, deriver, write workers, SQLite store) and read them back from
// the history and report handlers, so a field the deriver forgets to fill
// shows up here rather than as an empty chart.

const mib = int64(1 << 20)

func ingestFixture(t *testing.T) (http.Handler, string) {
	t.Helper()
	db := persistTestDB(t)
	store := sqlstore.New(db, "sqlite", tsdb.Retention{
		Raw: 7 * 24 * time.Hour, FiveMinute: 90 * 24 * time.Hour, Hourly: 400 * 24 * time.Hour,
	}, false)
	if err := store.Init(context.Background()); err != nil {
		t.Fatal(err)
	}
	h := NewAgentHandler(db, store, nil, nil)

	const agentID = "ingest-agent"
	h.mu.Lock()
	h.agents[agentID] = &AgentState{ID: agentID}
	h.mu.Unlock()

	now := time.Now().UTC()
	start := now.Add(-2 * time.Hour)
	const n = 30
	step := 2*time.Hour/time.Duration(n) - time.Second

	nginx := protocol.Image{ID: "sha256:nginx", RepoTags: []string{"nginx:1"}, RepoDigests: []string{"nginx@sha256:1"}, Size: 190 * mib, Containers: 1}
	pg := protocol.Image{ID: "sha256:pg", RepoTags: []string{"postgres:16"}, RepoDigests: []string{"postgres@sha256:2"}, Size: 420 * mib, Containers: 1}
	old := protocol.Image{ID: "sha256:old", RepoTags: []string{"busybox:old"}, RepoDigests: []string{"busybox@sha256:3"}, Size: 5 * mib}
	app := protocol.Image{ID: "sha256:app", RepoTags: []string{"myapp:dev"}, Size: 260 * mib, Containers: 1} // built locally: no RepoDigests

	for i := 0; i < n; i++ {
		at := start.Add(step * time.Duration(i)).Truncate(time.Second)
		images := []protocol.Image{nginx, pg}
		if i < 20 {
			images = append(images, old)
		}
		if i >= 10 {
			images = append(images, app)
		}
		rep := &protocol.AgentReport{
			AgentID:   agentID,
			Timestamp: at,
			Stats: &protocol.SystemStats{
				CPUPercent: 20 + float64(i%5), MemoryPercent: 40, MemoryUsed: uint64(6000 * mib), MemoryTotal: uint64(16000 * mib),
				DiskUsed: uint64(200 * 1024 * mib), DiskTotal: uint64(500 * 1024 * mib), DiskPercent: 40,
				NetworkRx: uint64(1000+i) * uint64(mib), NetworkTx: uint64(1000+i) * uint64(mib),
				DiskRead: uint64(1000+i) * uint64(mib), DiskWrite: uint64(1000+i) * uint64(mib),
			},
			Containers: []protocol.Container{
				{ID: "c-web", Name: "web-1", Image: "nginx:1", ImageID: nginx.ID, State: "running", Health: "healthy", StartedAt: start.Unix() - 3600,
					Mounts: []protocol.Mount{{Type: "volume", Name: "webdata", Destination: "/data"}}},
				{ID: "c-db", Name: "db-1", Image: "postgres:16", ImageID: pg.ID, State: "running", StartedAt: start.Unix() - 7200,
					Mounts: []protocol.Mount{{Type: "volume", Name: "pgdata", Destination: "/pg"}}},
			},
			Metrics: []protocol.ContainerMetrics{
				{ContainerID: "c-web", ContainerName: "web-1", Timestamp: at, CPUPercent: 5 + float64(i%3), MemoryUsage: uint64(100 * mib), MemoryPercent: 5, NetworkRx: uint64(i) * 1000, NetworkTx: uint64(i) * 500},
				{ContainerID: "c-db", ContainerName: "db-1", Timestamp: at, CPUPercent: 15, MemoryUsage: uint64(300 * mib), MemoryPercent: 15, NetworkRx: uint64(i) * 2000, NetworkTx: uint64(i) * 900},
			},
			Images:   images,
			Networks: []protocol.Network{{ID: "n1", Name: "bridge"}},
			Volumes: []protocol.Volume{
				{Name: "pgdata", Driver: "local", Mountpoint: "/var/lib/docker/volumes/pgdata/_data"},
				{Name: "webdata", Driver: "local", Mountpoint: "/var/lib/docker/volumes/webdata/_data"},
				{Name: "orphan", Driver: "local", Mountpoint: "/var/lib/docker/volumes/orphan/_data"},
			},
		}
		if i%5 == 0 {
			du := &protocol.DiskUsageReport{
				CollectedAt: at, LayersSize: 900 * mib, ImagesSize: 1000 * mib, ContainersSize: 10 * mib, VolumesSize: 500 * mib,
				Volumes: []protocol.VolumeDiskUsage{
					{Name: "pgdata", Size: (400 + int64(i)*10) * mib, RefCount: 1},
					{Name: "webdata", Size: 20 * mib, RefCount: 1},
					{Name: "orphan", Size: -1},
				},
				Images: []protocol.ImageDiskUsage{{ID: pg.ID, Size: 400 * mib, SharedSize: 20 * mib}},
			}
			if i >= 10 {
				for k := 0; k < 3+i/10; k++ {
					du.BuildCache = append(du.BuildCache, protocol.BuildCacheRecord{
						ID: fmt.Sprintf("bc%d", k), Size: (20 + int64(k)) * mib, InUse: k%2 == 0, UsageCount: 1 + i/10, CreatedAt: at, LastUsedAt: at,
					})
				}
			}
			rep.DiskUsage = du
		}
		if !h.applyReport(agentID, rep, now) {
			t.Fatalf("report %d rejected", i)
		}
	}
	// Close drains the write workers, so every sample is in the store.
	if err := h.Close(context.Background()); err != nil {
		t.Fatal(err)
	}

	router := chi.NewRouter()
	pass := func(string, string) func(http.Handler) http.Handler {
		return func(next http.Handler) http.Handler { return next }
	}
	feature := func(string) func(http.Handler) http.Handler {
		return func(next http.Handler) http.Handler { return next }
	}
	h.registerReportRoutes(router, pass, feature)
	return router, agentID
}

func getJSON(t *testing.T, router http.Handler, path string) map[string]any {
	t.Helper()
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s = %d: %s", path, rec.Code, rec.Body.String())
	}
	if dir := os.Getenv("REPORTS_DUMP_DIR"); dir != "" {
		name := strings.NewReplacer("/", "_", "?", "_", "=", "_").Replace(strings.TrimPrefix(path, "/"))
		_ = os.WriteFile(dir+"/"+name+".json", rec.Body.Bytes(), 0o644)
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}
	return out
}

func TestHistoryAndReportsFromIngestedReports(t *testing.T) {
	router, id := ingestFixture(t)

	// History: every series has data and the host series is attributed to the agent.
	hist := getJSON(t, router, "/agents/"+id+"/history?range=3h")
	series := hist["series"].(map[string]any)
	for _, name := range []string{"containers", "images", "volumes", "networks", "disk", "host"} {
		if pts, _ := series[name].([]any); len(pts) == 0 {
			t.Errorf("history series %q is empty", name)
		}
	}
	for _, raw := range series["disk"].([]any) {
		p := raw.(map[string]any)
		if p["images"].(float64) == 0 && p["host_percent"] != nil {
			t.Fatalf("docker disk split dropped to zero in a bucket that has host data: %v", p)
		}
	}

	// Containers report.
	cr := getJSON(t, router, "/agents/"+id+"/reports/containers?range=3h")
	byName := map[string]map[string]any{}
	for _, raw := range cr["containers"].([]any) {
		c := raw.(map[string]any)
		byName[c["name"].(string)] = c
	}
	for _, name := range []string{"web-1", "db-1"} {
		c := byName[name]
		if c == nil {
			t.Fatalf("container %s missing from report", name)
		}
		if c["samples"].(float64) == 0 {
			t.Errorf("%s: no samples", name)
		}
		if c["uptime_percent"] == nil {
			t.Errorf("%s: uptime_percent is null despite state samples", name)
		}
		if c["cpu_percent"] == nil || c["memory_bytes"] == nil {
			t.Errorf("%s: cpu/memory aggregates are null despite metrics", name)
		}
		if c["gpu_percent"] != nil {
			t.Errorf("%s: gpu_percent should be null without a GPU, got %v", name, c["gpu_percent"])
		}
	}

	series1 := getJSON(t, router, "/agents/"+id+"/reports/containers/c-web/series?range=3h")
	if pts, _ := series1["points"].([]any); len(pts) == 0 {
		t.Error("container series has no points")
	}

	// Images report: the locally built image is "built", the vanished one "removed".
	ir := getJSON(t, router, "/agents/"+id+"/reports/images?range=3h")
	sum := ir["summary"].(map[string]any)
	if sum["built_count"].(float64) != 1 || sum["removed_count"].(float64) != 1 {
		t.Errorf("image summary built/removed = %v/%v, want 1/1: %v", sum["built_count"], sum["removed_count"], sum)
	}
	if sum["images_count"].(float64) == 0 {
		t.Errorf("images_count is 0: %v", sum)
	}
	if ir["events"] == nil || ir["unused"] == nil {
		t.Errorf("events/unused must be arrays, got %v / %v", ir["events"], ir["unused"])
	}
	bc := ir["build_cache"].(map[string]any)
	if bc["total_size"].(float64) == 0 {
		t.Errorf("build cache total_size is 0 despite disk usage with build cache: %v", bc)
	}

	// Volumes report: pgdata grew, orphan has an unknown size and no users.
	vr := getJSON(t, router, "/agents/"+id+"/reports/volumes?range=3h")
	vols := map[string]map[string]any{}
	for _, raw := range vr["volumes"].([]any) {
		v := raw.(map[string]any)
		vols[v["name"].(string)] = v
	}
	if pg := vols["pgdata"]; pg == nil || pg["growth"].(float64) <= 0 {
		t.Errorf("pgdata growth = %v, want > 0", pg)
	}
	if o := vols["orphan"]; o == nil || o["size"].(float64) != -1 || o["unused"] != true || o["growth"].(float64) != 0 {
		t.Errorf("orphan volume = %v, want size -1, unused, growth 0", o)
	}
	if ub, _ := vols["pgdata"]["used_by"].([]any); len(ub) != 1 {
		t.Errorf("pgdata used_by = %v, want one container", vols["pgdata"]["used_by"])
	}
}

func TestReportsCSVFromIngestedReports(t *testing.T) {
	router, id := ingestFixture(t)
	for path, header := range map[string]string{
		"/agents/" + id + "/reports/containers?range=3h&format=csv": "id,name,image,state,health",
		"/agents/" + id + "/reports/images?range=3h&format=csv":     "time,action,image_id,ref,size,reclaimed",
		"/agents/" + id + "/reports/volumes?range=3h&format=csv":    "name,driver,mountpoint,size",
	} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s = %d: %s", path, rec.Code, rec.Body.String())
		}
		if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/csv") {
			t.Errorf("%s: content-type %q, want text/csv", path, ct)
		}
		lines := strings.Split(strings.TrimSpace(rec.Body.String()), "\n")
		if !strings.HasPrefix(lines[0], header) {
			t.Errorf("%s: header %q, want prefix %q", path, lines[0], header)
		}
		if len(lines) < 2 {
			t.Errorf("%s: no data rows: %q", path, rec.Body.String())
		}
	}
}
