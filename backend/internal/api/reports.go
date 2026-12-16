package api

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"conman-backend/internal/tsdb"
	"conman-backend/pkg/protocol"

	"github.com/go-chi/chi/v5"
)

// Reports and history API. Contract: scratchpad reports-contract.md. History
// (GET /agents/{id}/history) is ungated; the three reports and the container
// series are behind the "reports" feature.

const (
	reportDefaultRange   = "24h"
	reportMaxSpan        = 400 * 24 * time.Hour
	restartLoopWindow    = 15 * time.Minute
	restartLoopThreshold = 3
	highUsagePercent     = 90.0
	exitCodeSIGTERM      = 143
)

var reportPresets = map[string]time.Duration{
	"1h":  time.Hour,
	"3h":  3 * time.Hour,
	"6h":  6 * time.Hour,
	"12h": 12 * time.Hour,
	"24h": 24 * time.Hour,
	"7d":  7 * 24 * time.Hour,
	"30d": 30 * 24 * time.Hour,
}

// parseReportRange resolves the window from either ?range=<preset> or
// ?from=&to= (RFC3339). from wins when both forms are present. to defaults to
// now when only from is given. The result is UTC.
func parseReportRange(q url.Values, now time.Time) (tsdb.Range, error) {
	now = now.UTC()
	var from, to time.Time

	if fromS, toS := q.Get("from"), q.Get("to"); fromS != "" || toS != "" {
		if fromS == "" {
			return tsdb.Range{}, fmt.Errorf("from is required")
		}
		f, err := time.Parse(time.RFC3339, fromS)
		if err != nil {
			return tsdb.Range{}, fmt.Errorf("from must be RFC3339")
		}
		from, to = f, now
		if toS != "" {
			t, err := time.Parse(time.RFC3339, toS)
			if err != nil {
				return tsdb.Range{}, fmt.Errorf("to must be RFC3339")
			}
			to = t
		}
	} else {
		name := q.Get("range")
		if name == "" {
			name = reportDefaultRange
		}
		d, ok := reportPresets[name]
		if !ok {
			return tsdb.Range{}, fmt.Errorf("range must be one of 1h, 3h, 6h, 12h, 24h, 7d, 30d")
		}
		to = now
		from = now.Add(-d)
	}

	from, to = from.UTC(), to.UTC()
	if !to.After(from) {
		return tsdb.Range{}, fmt.Errorf("to must be after from")
	}
	if to.Sub(from) > reportMaxSpan {
		return tsdb.Range{}, fmt.Errorf("range span must not exceed 400 days")
	}
	return tsdb.Range{From: from, To: to}, nil
}

// reportHeader is echoed by every response in this file.
type reportHeader struct {
	From string `json:"from"`
	To   string `json:"to"`
	Step int64  `json:"step"`
}

func rfc3339UTC(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// liveReportState is the copy of agent state the reports read. Slices and the
// disk-usage pointer are replaced wholesale by ReceiveReport; the metrics map
// is mutated in place, so it is copied under the lock.
type liveReportState struct {
	containers []protocol.Container
	images     []protocol.Image
	volumes    []protocol.Volume
	metrics    map[string]protocol.ContainerMetrics
	disk       *protocol.DiskUsageReport
}

func (h *AgentHandler) snapshotLive(id string) (liveReportState, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	a, ok := h.agents[id]
	if !ok {
		return liveReportState{}, false
	}
	st := liveReportState{
		containers: a.Containers,
		images:     a.Images,
		volumes:    a.Volumes,
		disk:       a.DiskUsage,
		metrics:    make(map[string]protocol.ContainerMetrics, len(a.Metrics)),
	}
	for k, v := range a.Metrics {
		st.metrics[k] = v
	}
	return st, true
}

// reportScope is the common prelude every endpoint in this file needs.
type reportScope struct {
	agentID string
	now     time.Time
	rng     tsdb.Range
	plan    tsdb.Plan
	csv     bool
	live    liveReportState
}

// openReportScope resolves the agent, the store, the window and the output
// format, writing the error response itself when any of them is unusable.
func (h *AgentHandler) openReportScope(w http.ResponseWriter, r *http.Request) (*reportScope, bool) {
	id := chi.URLParam(r, "id")
	live, ok := h.snapshotLive(id)
	if !ok {
		ErrorJSON(w, http.StatusNotFound, "Agent not found")
		return nil, false
	}
	if h.Store == nil {
		ErrorJSON(w, http.StatusServiceUnavailable, "History store not available")
		return nil, false
	}
	now := time.Now().UTC()
	rng, err := parseReportRange(r.URL.Query(), now)
	if err != nil {
		ErrorJSON(w, http.StatusBadRequest, err.Error())
		return nil, false
	}
	asCSV := false
	switch f := r.URL.Query().Get("format"); f {
	case "", "json":
	case "csv":
		asCSV = true
	default:
		ErrorJSON(w, http.StatusBadRequest, "format must be json or csv")
		return nil, false
	}
	return &reportScope{
		agentID: id,
		now:     now,
		rng:     rng,
		plan:    tsdb.PlanFor(rng, now, h.Store.Capabilities()),
		csv:     asCSV,
		live:    live,
	}, true
}

func (sc *reportScope) header(step int64) reportHeader {
	return reportHeader{From: rfc3339UTC(sc.rng.From), To: rfc3339UTC(sc.rng.To), Step: step}
}

func (sc *reportScope) planStep() int64 { return int64(sc.plan.Step / time.Second) }

// aggOut is the avg/min/max JSON shape. nil means no data.
type aggOut struct {
	Avg float64 `json:"avg"`
	Min float64 `json:"min"`
	Max float64 `json:"max"`
}

func aggOutOf(m map[string]tsdb.Agg, key string) *aggOut {
	a, ok := m[key]
	if !ok || !a.Valid {
		return nil
	}
	return &aggOut{Avg: a.Avg, Min: a.Min, Max: a.Max}
}

func optFloat(v map[string]float64, key string) *float64 {
	x, ok := v[key]
	if !ok {
		return nil
	}
	return &x
}

func lastPoint(points []tsdb.Point) (map[string]float64, bool) {
	if len(points) == 0 {
		return nil, false
	}
	return points[len(points)-1].V, true
}

// csvText guards against spreadsheet formula injection in user-controlled text
// (container names, image refs, paths).
func csvText(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}
	return s
}

func csvNum(p *float64) string {
	if p == nil {
		return ""
	}
	return strconv.FormatFloat(*p, 'f', -1, 64)
}

func csvInt(n int64) string { return strconv.FormatInt(n, 10) }

func csvAgg(a *aggOut) []string {
	if a == nil {
		return []string{"", "", ""}
	}
	return []string{csvNum(&a.Avg), csvNum(&a.Min), csvNum(&a.Max)}
}

func writeCSV(w http.ResponseWriter, filename string, header []string, rows [][]string) {
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	w.WriteHeader(http.StatusOK)
	cw := csv.NewWriter(w)
	_ = cw.Write(header)
	_ = cw.WriteAll(rows)
	cw.Flush()
}

// ---------------------------------------------------------------------------
// History
// ---------------------------------------------------------------------------

type historyContainersPoint struct {
	T          int64   `json:"t"`
	Total      float64 `json:"total"`
	Running    float64 `json:"running"`
	Stopped    float64 `json:"stopped"`
	Paused     float64 `json:"paused"`
	Restarting float64 `json:"restarting"`
	Unhealthy  float64 `json:"unhealthy"`
}

type historyImagesPoint struct {
	T             int64   `json:"t"`
	Count         float64 `json:"count"`
	Size          float64 `json:"size"`
	UnusedCount   float64 `json:"unused_count"`
	UnusedSize    float64 `json:"unused_size"`
	DanglingCount float64 `json:"dangling_count"`
	DanglingSize  float64 `json:"dangling_size"`
}

type historyVolumesPoint struct {
	T           int64   `json:"t"`
	Count       float64 `json:"count"`
	Size        float64 `json:"size"`
	UnusedCount float64 `json:"unused_count"`
}

type historyNetworksPoint struct {
	T     int64   `json:"t"`
	Count float64 `json:"count"`
}

type historyDiskPoint struct {
	T           int64    `json:"t"`
	HostUsed    *float64 `json:"host_used"`
	HostTotal   *float64 `json:"host_total"`
	HostPercent *float64 `json:"host_percent"`
	Images      float64  `json:"images"`
	Containers  float64  `json:"containers"`
	Volumes     float64  `json:"volumes"`
	BuildCache  float64  `json:"build_cache"`
}

type historyHostPoint struct {
	T             int64    `json:"t"`
	CPUPercent    *float64 `json:"cpu_percent"`
	MemoryPercent *float64 `json:"memory_percent"`
	MemoryUsed    *float64 `json:"memory_used"`
	NetRxRate     *float64 `json:"net_rx_rate"`
	NetTxRate     *float64 `json:"net_tx_rate"`
	DiskReadRate  *float64 `json:"disk_read_rate"`
	DiskWriteRate *float64 `json:"disk_write_rate"`
	GPUUtil       *float64 `json:"gpu_util"`
	GPUMemoryUsed *float64 `json:"gpu_memory_used"`
}

// historyContainerNetPoint is the combined network throughput of every
// container on the host: the per-container rates summed per bucket.
type historyContainerNetPoint struct {
	T         int64    `json:"t"`
	NetRxRate *float64 `json:"net_rx_rate"`
	NetTxRate *float64 `json:"net_tx_rate"`
}

type historySeries struct {
	Containers   []historyContainersPoint   `json:"containers"`
	Images       []historyImagesPoint       `json:"images"`
	Volumes      []historyVolumesPoint      `json:"volumes"`
	Networks     []historyNetworksPoint     `json:"networks"`
	Disk         []historyDiskPoint         `json:"disk"`
	Host         []historyHostPoint         `json:"host"`
	ContainerNet []historyContainerNetPoint `json:"container_net"`
}

type historyResponse struct {
	reportHeader
	Source string        `json:"source"`
	Series historySeries `json:"series"`
}

// GetAgentHistory returns host and inventory time series for the window.
// GET /api/v1/agents/{id}/history?range=|from=&to=
func (h *AgentHandler) GetAgentHistory(w http.ResponseWriter, r *http.Request) {
	sc, ok := h.openReportScope(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	host, err := h.Store.HostSeries(ctx, sc.agentID, sc.rng, sc.plan)
	if err != nil {
		ErrorJSON(w, http.StatusInternalServerError, "Failed to query host history: "+err.Error())
		return
	}
	inv, err := h.Store.InventorySeries(ctx, sc.agentID, sc.rng, sc.plan)
	if err != nil {
		ErrorJSON(w, http.StatusInternalServerError, "Failed to query inventory history: "+err.Error())
		return
	}
	cnet, err := h.Store.ContainerNetSeries(ctx, sc.agentID, sc.rng, sc.plan)
	if err != nil {
		ErrorJSON(w, http.StatusInternalServerError, "Failed to query container network history: "+err.Error())
		return
	}

	series := historySeries{
		Containers:   make([]historyContainersPoint, 0, len(inv)),
		Images:       make([]historyImagesPoint, 0, len(inv)),
		Volumes:      make([]historyVolumesPoint, 0, len(inv)),
		Networks:     make([]historyNetworksPoint, 0, len(inv)),
		Disk:         []historyDiskPoint{},
		Host:         make([]historyHostPoint, 0, len(host)),
		ContainerNet: make([]historyContainerNetPoint, 0, len(cnet)),
	}
	for _, p := range inv {
		t := p.T.Unix()
		v := p.V
		series.Containers = append(series.Containers, historyContainersPoint{
			T: t, Total: v["containers_total"], Running: v["containers_running"],
			Stopped: v["containers_stopped"], Paused: v["containers_paused"],
			Restarting: v["containers_restarting"], Unhealthy: v["containers_unhealthy"],
		})
		series.Images = append(series.Images, historyImagesPoint{
			T: t, Count: v["images_count"], Size: v["images_size"],
			UnusedCount: v["images_unused_count"], UnusedSize: v["images_unused_size"],
			DanglingCount: v["images_dangling_count"], DanglingSize: v["images_dangling_size"],
		})
		series.Volumes = append(series.Volumes, historyVolumesPoint{
			T: t, Count: v["volumes_count"], Size: v["volumes_size"], UnusedCount: v["volumes_unused_count"],
		})
		series.Networks = append(series.Networks, historyNetworksPoint{T: t, Count: v["networks_count"]})
	}
	for _, p := range host {
		v := p.V
		series.Host = append(series.Host, historyHostPoint{
			T:             p.T.Unix(),
			CPUPercent:    optFloat(v, "cpu_percent"),
			MemoryPercent: optFloat(v, "memory_percent"),
			MemoryUsed:    optFloat(v, "memory_used"),
			NetRxRate:     optFloat(v, "net_rx_rate"),
			NetTxRate:     optFloat(v, "net_tx_rate"),
			DiskReadRate:  optFloat(v, "disk_read_rate"),
			DiskWriteRate: optFloat(v, "disk_write_rate"),
			GPUUtil:       optFloat(v, "gpu_util"),
			GPUMemoryUsed: optFloat(v, "gpu_memory_used"),
		})
	}
	for _, p := range cnet {
		v := p.V
		series.ContainerNet = append(series.ContainerNet, historyContainerNetPoint{
			T:         p.T.Unix(),
			NetRxRate: optFloat(v, "net_rx_rate"),
			NetTxRate: optFloat(v, "net_tx_rate"),
		})
	}
	series.Disk = buildDiskSeries(host, inv, sc.plan.Step)

	WriteJSON(w, http.StatusOK, historyResponse{
		reportHeader: sc.header(sc.planStep()),
		Source:       string(sc.plan.Source),
		Series:       series,
	})
}

// diskFillGap is the longest a host or inventory value is carried forward into
// a bucket that has none of its own. Inventory is sampled once a minute while
// host samples arrive every few seconds, so on the raw source the two land in
// different buckets; without the carry the Docker split would drop to zero in
// every bucket that has only host data.
const diskFillGap = 2 * time.Minute

// buildDiskSeries joins host disk totals and inventory docker-split columns on
// bucket time. A bucket missing one side takes that side's most recent value
// when it is no older than max(diskFillGap, 2*step); beyond that the host
// columns are null and the Docker columns zero.
func buildDiskSeries(host, inv []tsdb.Point, step time.Duration) []historyDiskPoint {
	hostAt := make(map[int64]map[string]float64, len(host))
	for _, p := range host {
		hostAt[p.T.Unix()] = p.V
	}
	invAt := make(map[int64]map[string]float64, len(inv))
	for _, p := range inv {
		invAt[p.T.Unix()] = p.V
	}
	seen := make(map[int64]bool, len(host)+len(inv))
	var ts []int64
	for t := range hostAt {
		seen[t] = true
		ts = append(ts, t)
	}
	for t := range invAt {
		if !seen[t] {
			ts = append(ts, t)
		}
	}
	sort.Slice(ts, func(i, j int) bool { return ts[i] < ts[j] })

	maxStale := diskFillGap
	if s := 2 * step; s > maxStale {
		maxStale = s
	}
	staleSecs := int64(maxStale / time.Second)

	var lastHost, lastInv map[string]float64
	var lastHostAt, lastInvAt int64
	out := make([]historyDiskPoint, 0, len(ts))
	for _, t := range ts {
		hv, ok := hostAt[t]
		if ok {
			lastHost, lastHostAt = hv, t
		} else if lastHost != nil && t-lastHostAt <= staleSecs {
			hv, ok = lastHost, true
		}
		iv, iok := invAt[t]
		if iok {
			lastInv, lastInvAt = iv, t
		} else if lastInv != nil && t-lastInvAt <= staleSecs {
			iv, iok = lastInv, true
		}

		d := historyDiskPoint{T: t}
		if ok {
			d.HostUsed = optFloat(hv, "disk_used")
			d.HostTotal = optFloat(hv, "disk_total")
			d.HostPercent = optFloat(hv, "disk_percent")
		}
		if iok {
			d.Images = iv["disk_images"]
			d.Containers = iv["disk_containers"]
			d.Volumes = iv["disk_volumes"]
			d.BuildCache = iv["disk_build_cache"]
		}
		out = append(out, d)
	}
	return out
}

// ---------------------------------------------------------------------------
// Images report
// ---------------------------------------------------------------------------

type imagesSupported struct {
	BuildCache bool `json:"build_cache"`
	DiskUsage  bool `json:"disk_usage"`
}

type imagesSummary struct {
	BuiltCount       int64 `json:"built_count"`
	BuiltSize        int64 `json:"built_size"`
	PulledCount      int64 `json:"pulled_count"`
	LoadedCount      int64 `json:"loaded_count"`
	RemovedCount     int64 `json:"removed_count"`
	RemovedSize      int64 `json:"removed_size"`
	PruneRuns        int64 `json:"prune_runs"`
	PruneReclaimed   int64 `json:"prune_reclaimed"`
	ImagesCount      int64 `json:"images_count"`
	ImagesSize       int64 `json:"images_size"`
	ImagesUniqueSize int64 `json:"images_unique_size"`
	LayersSize       int64 `json:"layers_size"`
	UnusedCount      int64 `json:"unused_count"`
	UnusedSize       int64 `json:"unused_size"`
	DanglingCount    int64 `json:"dangling_count"`
	DanglingSize     int64 `json:"dangling_size"`
}

type buildCacheOut struct {
	TotalSize       int64 `json:"total_size"`
	InUseSize       int64 `json:"in_use_size"`
	ReclaimableSize int64 `json:"reclaimable_size"`
	Records         int64 `json:"records"`
	CreatedBytes    int64 `json:"created_bytes"`
	CreatedRecords  int64 `json:"created_records"`
	ReusedBytes     int64 `json:"reused_bytes"`
	ReusedRecords   int64 `json:"reused_records"`
	RemovedBytes    int64 `json:"removed_bytes"`
	RemovedRecords  int64 `json:"removed_records"`
	PrunedReclaimed int64 `json:"pruned_reclaimed"`
}

type imageEventOut struct {
	Time      string `json:"time"`
	ImageID   string `json:"image_id"`
	Ref       string `json:"ref"`
	Action    string `json:"action"`
	Size      int64  `json:"size"`
	Reclaimed int64  `json:"reclaimed"`
}

type unusedImageOut struct {
	ID       string `json:"id"`
	Ref      string `json:"ref"`
	Size     int64  `json:"size"`
	Created  int64  `json:"created"`
	Dangling bool   `json:"dangling"`
}

type imagesReportResponse struct {
	reportHeader
	Supported  imagesSupported  `json:"supported"`
	Summary    imagesSummary    `json:"summary"`
	BuildCache buildCacheOut    `json:"build_cache"`
	Events     []imageEventOut  `json:"events"`
	Unused     []unusedImageOut `json:"unused"`
}

// isDanglingImage reports an image with no tag, or only the <none>:<none> tag.
func isDanglingImage(img protocol.Image) bool {
	if len(img.RepoTags) == 0 {
		return true
	}
	for _, t := range img.RepoTags {
		if t != "<none>:<none>" {
			return false
		}
	}
	return true
}

// liveUnusedImages lists images with no container referencing them by ID and
// no container count, largest first.
func liveUnusedImages(images []protocol.Image, containers []protocol.Container) []unusedImageOut {
	inUse := make(map[string]bool, len(containers))
	for _, c := range containers {
		if c.ImageID != "" {
			inUse[c.ImageID] = true
		}
	}
	out := []unusedImageOut{}
	for _, img := range images {
		if inUse[img.ID] || img.Containers > 0 {
			continue
		}
		ref := ""
		if len(img.RepoTags) > 0 {
			ref = img.RepoTags[0]
		}
		out = append(out, unusedImageOut{
			ID: img.ID, Ref: ref, Size: img.Size, Created: img.Created, Dangling: isDanglingImage(img),
		})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Size > out[j].Size })
	return out
}

// GetImagesReport returns build, pull, removal and prune activity plus the
// unused and dangling image list.
// GET /api/v1/agents/{id}/reports/images
func (h *AgentHandler) GetImagesReport(w http.ResponseWriter, r *http.Request) {
	sc, ok := h.openReportScope(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	events, err := h.Store.ImageEvents(ctx, sc.agentID, sc.rng)
	if err != nil {
		ErrorJSON(w, http.StatusInternalServerError, "Failed to query image events: "+err.Error())
		return
	}
	buildSamples, err := h.Store.BuildCacheSamples(ctx, sc.agentID, sc.rng)
	if err != nil {
		ErrorJSON(w, http.StatusInternalServerError, "Failed to query build cache: "+err.Error())
		return
	}
	inv, err := h.Store.InventorySeries(ctx, sc.agentID, sc.rng, sc.plan)
	if err != nil {
		ErrorJSON(w, http.StatusInternalServerError, "Failed to query inventory: "+err.Error())
		return
	}

	resp := imagesReportResponse{
		reportHeader: sc.header(0),
		Supported: imagesSupported{
			BuildCache: sc.live.disk != nil,
			DiskUsage:  sc.live.disk != nil,
		},
		Events: []imageEventOut{},
	}

	sort.SliceStable(events, func(i, j int) bool { return events[i].Time.Before(events[j].Time) })
	var sum imagesSummary
	for _, e := range events {
		switch e.Action {
		case tsdb.ImageActionBuildCachePruned:
			resp.BuildCache.PrunedReclaimed += e.Reclaimed
			continue
		case tsdb.ImageActionBuilt:
			sum.BuiltCount++
			sum.BuiltSize += e.Size
		case tsdb.ImageActionPulled:
			sum.PulledCount++
		case tsdb.ImageActionLoaded:
			sum.LoadedCount++
		case tsdb.ImageActionRemoved:
			sum.RemovedCount++
			sum.RemovedSize += e.Size
		case tsdb.ImageActionPruned:
			sum.PruneRuns++
			sum.PruneReclaimed += e.Reclaimed
		}
		resp.Events = append(resp.Events, imageEventOut{
			Time: rfc3339UTC(e.Time), ImageID: e.ImageID, Ref: e.Ref,
			Action: e.Action, Size: e.Size, Reclaimed: e.Reclaimed,
		})
	}

	if n := len(buildSamples); n > 0 {
		last := buildSamples[n-1]
		resp.BuildCache.TotalSize = last.TotalSize
		resp.BuildCache.InUseSize = last.InUseSize
		resp.BuildCache.ReclaimableSize = last.ReclaimableSize
		resp.BuildCache.Records = int64(last.Records)
	}
	for _, s := range buildSamples {
		resp.BuildCache.CreatedBytes += s.CreatedBytes
		resp.BuildCache.CreatedRecords += int64(s.CreatedRecords)
		resp.BuildCache.ReusedBytes += s.ReusedBytes
		resp.BuildCache.ReusedRecords += int64(s.ReusedRecords)
		resp.BuildCache.RemovedBytes += s.RemovedBytes
		resp.BuildCache.RemovedRecords += int64(s.RemovedRecords)
	}

	// Live state is the fallback for the inventory summary, and it always
	// supplies the unused list.
	resp.Unused = liveUnusedImages(sc.live.images, sc.live.containers)
	if v, ok := lastPoint(inv); ok {
		sum.ImagesCount = int64(v["images_count"])
		sum.ImagesSize = int64(v["images_size"])
		sum.ImagesUniqueSize = int64(v["images_unique_size"])
		sum.LayersSize = int64(v["disk_layers"])
		sum.UnusedCount = int64(v["images_unused_count"])
		sum.UnusedSize = int64(v["images_unused_size"])
		sum.DanglingCount = int64(v["images_dangling_count"])
		sum.DanglingSize = int64(v["images_dangling_size"])
	} else {
		for _, img := range sc.live.images {
			sum.ImagesCount++
			sum.ImagesSize += img.Size
			if isDanglingImage(img) {
				sum.DanglingCount++
				sum.DanglingSize += img.Size
			}
		}
		for _, u := range resp.Unused {
			sum.UnusedCount++
			sum.UnusedSize += u.Size
		}
		if sc.live.disk != nil {
			sum.LayersSize = sc.live.disk.LayersSize
		}
	}
	resp.Summary = sum

	if sc.csv {
		rows := make([][]string, 0, len(resp.Events))
		for _, e := range resp.Events {
			rows = append(rows, []string{
				e.Time, e.Action, csvText(e.ImageID), csvText(e.Ref),
				csvInt(e.Size), csvInt(e.Reclaimed),
			})
		}
		writeCSV(w, "images-report.csv",
			[]string{"time", "action", "image_id", "ref", "size", "reclaimed"}, rows)
		return
	}
	WriteJSON(w, http.StatusOK, resp)
}

// ---------------------------------------------------------------------------
// Containers report
// ---------------------------------------------------------------------------

type reportWarning struct {
	Level   string `json:"level"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

type reportEvents struct {
	OOM       int64 `json:"oom"`
	Crashes   int64 `json:"crashes"`
	Unhealthy int64 `json:"unhealthy"`
	Restarts  int64 `json:"restarts"`
	Kills     int64 `json:"kills"`
}

type reportContainer struct {
	ID                string          `json:"id"`
	Name              string          `json:"name"`
	Image             string          `json:"image"`
	State             string          `json:"state"`
	Health            string          `json:"health"`
	StartedAt         *int64          `json:"started_at"`
	UptimeSeconds     int64           `json:"uptime_seconds"`
	UptimePercent     *float64        `json:"uptime_percent"`
	Restarts          int             `json:"restarts"`
	RestartCountTotal int             `json:"restart_count_total"`
	Warnings          []reportWarning `json:"warnings"`
	Events            reportEvents    `json:"events"`
	CPUPercent        *aggOut         `json:"cpu_percent"`
	MemoryBytes       *aggOut         `json:"memory_bytes"`
	MemoryPercent     *aggOut         `json:"memory_percent"`
	DiskReadRate      *aggOut         `json:"disk_read_rate"`
	DiskWriteRate     *aggOut         `json:"disk_write_rate"`
	NetRxRate         *aggOut         `json:"net_rx_rate"`
	NetTxRate         *aggOut         `json:"net_tx_rate"`
	GPUPercent        *aggOut         `json:"gpu_percent"`
	GPUMemoryBytes    *aggOut         `json:"gpu_memory_bytes"`
	SizeRW            int64           `json:"size_rw"`
	Samples           int64           `json:"samples"`
}

type containersReportResponse struct {
	reportHeader
	Containers []reportContainer `json:"containers"`
}

// containerWarnings derives the "warnings now" list from the latest state, the
// live metrics and the restart count over the last 15 minutes.
func containerWarnings(c protocol.Container, recentRestarts int, m *protocol.ContainerMetrics) []reportWarning {
	ws := []reportWarning{}
	if c.Health == "unhealthy" {
		ws = append(ws, reportWarning{Level: "error", Code: "unhealthy", Message: "Health check is failing"})
	}
	if c.State == "restarting" {
		ws = append(ws, reportWarning{Level: "warning", Code: "restarting", Message: "Container is restarting"})
	}
	if (c.State == "exited" || c.State == "dead") && c.ExitCode != 0 && c.ExitCode != exitCodeSIGTERM {
		ws = append(ws, reportWarning{Level: "error", Code: "exited_nonzero",
			Message: fmt.Sprintf("Exited with code %d", c.ExitCode)})
	}
	if c.OOMKilled {
		ws = append(ws, reportWarning{Level: "error", Code: "oom_killed", Message: "Killed by the out-of-memory killer"})
	}
	if recentRestarts >= restartLoopThreshold {
		ws = append(ws, reportWarning{Level: "error", Code: "restart_loop",
			Message: fmt.Sprintf("%d restarts in the last 15 minutes", recentRestarts)})
	}
	if m != nil && m.MemoryPercent >= highUsagePercent {
		ws = append(ws, reportWarning{Level: "warning", Code: "high_memory",
			Message: fmt.Sprintf("Memory at %.1f%%", m.MemoryPercent)})
	}
	if m != nil && m.CPUPercent >= highUsagePercent {
		ws = append(ws, reportWarning{Level: "warning", Code: "high_cpu",
			Message: fmt.Sprintf("CPU at %.1f%%", m.CPUPercent)})
	}
	return ws
}

// buildContainersReport merges live containers with the window aggregates.
func buildContainersReport(now time.Time, live []protocol.Container, metrics map[string]protocol.ContainerMetrics,
	disk *protocol.DiskUsageReport, summary []tsdb.ContainerSummaryRow, states []tsdb.ContainerStateWindow,
	events []tsdb.ContainerEventRow, recent []tsdb.ContainerEventRow) []reportContainer {

	sumByID := make(map[string]tsdb.ContainerSummaryRow, len(summary))
	for _, s := range summary {
		sumByID[s.ContainerID] = s
	}
	stateByID := make(map[string]tsdb.ContainerStateWindow, len(states))
	for _, s := range states {
		stateByID[s.ContainerID] = s
	}
	counts := make(map[string]*reportEvents)
	for _, e := range events {
		ec := counts[e.ContainerID]
		if ec == nil {
			ec = &reportEvents{}
			counts[e.ContainerID] = ec
		}
		switch e.Action {
		case "oom":
			ec.OOM++
		case "die":
			if e.ExitCode != 0 {
				ec.Crashes++
			}
		case "health_status":
			if e.Health == "unhealthy" {
				ec.Unhealthy++
			}
		case "restart":
			ec.Restarts++
		case "kill":
			ec.Kills++
		}
	}
	recentRestarts := make(map[string]int)
	for _, e := range recent {
		if e.Action == "restart" {
			recentRestarts[e.ContainerID]++
		}
	}
	sizeRW := make(map[string]int64)
	if disk != nil {
		for _, c := range disk.Containers {
			sizeRW[c.ID] = c.SizeRw
		}
	}

	out := make([]reportContainer, 0, len(live))
	for _, c := range live {
		rc := reportContainer{
			ID:                c.ID,
			Name:              c.Name,
			Image:             c.Image,
			State:             c.State,
			Health:            c.Health,
			RestartCountTotal: c.RestartCount,
			SizeRW:            sizeRW[c.ID],
		}
		if ec := counts[c.ID]; ec != nil {
			rc.Events = *ec
		}
		var m *protocol.ContainerMetrics
		if mv, ok := metrics[c.ID]; ok {
			mc := mv
			m = &mc
		}
		rc.Warnings = containerWarnings(c, recentRestarts[c.ID], m)

		if c.StartedAt > 0 {
			s := c.StartedAt
			rc.StartedAt = &s
			if c.State == "running" {
				up := now.Unix() - c.StartedAt
				if up < 0 {
					up = 0
				}
				rc.UptimeSeconds = up
			}
		}
		if st, ok := stateByID[c.ID]; ok {
			rc.Restarts = st.RestartMax - st.RestartMin
			if st.Samples > 0 {
				p := float64(st.RunningSamples) / float64(st.Samples) * 100
				rc.UptimePercent = &p
			}
		}
		if s, ok := sumByID[c.ID]; ok {
			rc.Samples = s.Samples
			rc.CPUPercent = aggOutOf(s.Metrics, "cpu_percent")
			rc.MemoryBytes = aggOutOf(s.Metrics, "memory_usage")
			rc.MemoryPercent = aggOutOf(s.Metrics, "memory_percent")
			rc.DiskReadRate = aggOutOf(s.Metrics, "blk_read_rate")
			rc.DiskWriteRate = aggOutOf(s.Metrics, "blk_write_rate")
			rc.NetRxRate = aggOutOf(s.Metrics, "net_rx_rate")
			rc.NetTxRate = aggOutOf(s.Metrics, "net_tx_rate")
			rc.GPUPercent = aggOutOf(s.Metrics, "gpu_percent")
			rc.GPUMemoryBytes = aggOutOf(s.Metrics, "gpu_memory_used")
		}
		out = append(out, rc)
	}
	return out
}

// GetContainersReport returns per-container uptime, restarts, events, warnings
// and resource aggregates over the window.
// GET /api/v1/agents/{id}/reports/containers
func (h *AgentHandler) GetContainersReport(w http.ResponseWriter, r *http.Request) {
	sc, ok := h.openReportScope(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	summary, err := h.Store.ContainerSummary(ctx, sc.agentID, sc.rng, sc.plan)
	if err != nil {
		ErrorJSON(w, http.StatusInternalServerError, "Failed to query container summary: "+err.Error())
		return
	}
	states, err := h.Store.ContainerStates(ctx, sc.agentID, sc.rng)
	if err != nil {
		ErrorJSON(w, http.StatusInternalServerError, "Failed to query container states: "+err.Error())
		return
	}
	events, err := h.Store.ContainerEvents(ctx, sc.agentID, sc.rng)
	if err != nil {
		ErrorJSON(w, http.StatusInternalServerError, "Failed to query container events: "+err.Error())
		return
	}
	recent, err := h.Store.ContainerEvents(ctx, sc.agentID, tsdb.Range{From: sc.now.Add(-restartLoopWindow), To: sc.now})
	if err != nil {
		ErrorJSON(w, http.StatusInternalServerError, "Failed to query restart events: "+err.Error())
		return
	}

	containers := buildContainersReport(sc.now, sc.live.containers, sc.live.metrics, sc.live.disk,
		summary, states, events, recent)

	if sc.csv {
		rows := make([][]string, 0, len(containers))
		for _, c := range containers {
			started := ""
			if c.StartedAt != nil {
				started = csvInt(*c.StartedAt)
			}
			codes := make([]string, 0, len(c.Warnings))
			for _, wn := range c.Warnings {
				codes = append(codes, wn.Code)
			}
			row := []string{
				csvText(c.ID), csvText(c.Name), csvText(c.Image), c.State, c.Health, started,
				csvInt(c.UptimeSeconds), csvNum(c.UptimePercent), strconv.Itoa(c.Restarts),
				strconv.Itoa(c.RestartCountTotal), csvInt(c.SizeRW), csvInt(c.Samples),
				csvInt(c.Events.OOM), csvInt(c.Events.Crashes), csvInt(c.Events.Unhealthy),
				csvInt(c.Events.Restarts), csvInt(c.Events.Kills),
			}
			for _, a := range []*aggOut{c.CPUPercent, c.MemoryBytes, c.MemoryPercent, c.DiskReadRate,
				c.DiskWriteRate, c.NetRxRate, c.NetTxRate, c.GPUPercent, c.GPUMemoryBytes} {
				row = append(row, csvAgg(a)...)
			}
			row = append(row, strings.Join(codes, ";"))
			rows = append(rows, row)
		}
		header := []string{"id", "name", "image", "state", "health", "started_at", "uptime_seconds",
			"uptime_percent", "restarts", "restart_count_total", "size_rw", "samples",
			"events_oom", "events_crashes", "events_unhealthy", "events_restarts", "events_kills"}
		for _, metric := range []string{"cpu_percent", "memory_bytes", "memory_percent", "disk_read_rate",
			"disk_write_rate", "net_rx_rate", "net_tx_rate", "gpu_percent", "gpu_memory_bytes"} {
			header = append(header, metric+"_avg", metric+"_min", metric+"_max")
		}
		header = append(header, "warnings")
		writeCSV(w, "containers-report.csv", header, rows)
		return
	}

	WriteJSON(w, http.StatusOK, containersReportResponse{
		reportHeader: sc.header(0),
		Containers:   containers,
	})
}

// ---------------------------------------------------------------------------
// Container series (drill-down)
// ---------------------------------------------------------------------------

type containerSeriesPoint struct {
	T              int64    `json:"t"`
	CPUPercent     *float64 `json:"cpu_percent"`
	MemoryBytes    *float64 `json:"memory_bytes"`
	MemoryPercent  *float64 `json:"memory_percent"`
	NetRxRate      *float64 `json:"net_rx_rate"`
	NetTxRate      *float64 `json:"net_tx_rate"`
	DiskReadRate   *float64 `json:"disk_read_rate"`
	DiskWriteRate  *float64 `json:"disk_write_rate"`
	GPUPercent     *float64 `json:"gpu_percent"`
	GPUMemoryBytes *float64 `json:"gpu_memory_bytes"`
}

type containerSeriesResponse struct {
	reportHeader
	Source string                 `json:"source"`
	Points []containerSeriesPoint `json:"points"`
}

// GetContainerReportSeries returns one container's bucketed series.
// GET /api/v1/agents/{id}/reports/containers/{containerId}/series
func (h *AgentHandler) GetContainerReportSeries(w http.ResponseWriter, r *http.Request) {
	sc, ok := h.openReportScope(w, r)
	if !ok {
		return
	}
	cid := chi.URLParam(r, "containerId")
	pts, err := h.Store.ContainerSeries(r.Context(), sc.agentID, cid, sc.rng, sc.plan)
	if err != nil {
		ErrorJSON(w, http.StatusInternalServerError, "Failed to query container series: "+err.Error())
		return
	}
	points := make([]containerSeriesPoint, 0, len(pts))
	for _, p := range pts {
		v := p.V
		points = append(points, containerSeriesPoint{
			T:              p.T.Unix(),
			CPUPercent:     optFloat(v, "cpu_percent"),
			MemoryBytes:    optFloat(v, "memory_usage"),
			MemoryPercent:  optFloat(v, "memory_percent"),
			NetRxRate:      optFloat(v, "net_rx_rate"),
			NetTxRate:      optFloat(v, "net_tx_rate"),
			DiskReadRate:   optFloat(v, "blk_read_rate"),
			DiskWriteRate:  optFloat(v, "blk_write_rate"),
			GPUPercent:     optFloat(v, "gpu_percent"),
			GPUMemoryBytes: optFloat(v, "gpu_memory_used"),
		})
	}

	if sc.csv {
		rows := make([][]string, 0, len(points))
		for _, p := range points {
			rows = append(rows, []string{
				csvInt(p.T), csvNum(p.CPUPercent), csvNum(p.MemoryBytes), csvNum(p.MemoryPercent),
				csvNum(p.NetRxRate), csvNum(p.NetTxRate), csvNum(p.DiskReadRate), csvNum(p.DiskWriteRate),
				csvNum(p.GPUPercent), csvNum(p.GPUMemoryBytes),
			})
		}
		writeCSV(w, "container-series.csv", []string{"t", "cpu_percent", "memory_bytes", "memory_percent",
			"net_rx_rate", "net_tx_rate", "disk_read_rate", "disk_write_rate", "gpu_percent", "gpu_memory_bytes"}, rows)
		return
	}

	WriteJSON(w, http.StatusOK, containerSeriesResponse{
		reportHeader: sc.header(sc.planStep()),
		Source:       string(sc.plan.Source),
		Points:       points,
	})
}

// ---------------------------------------------------------------------------
// Volumes report
// ---------------------------------------------------------------------------

type volumeUsedBy struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	State string `json:"state"`
}

type volumeOut struct {
	Name       string         `json:"name"`
	Driver     string         `json:"driver"`
	Mountpoint string         `json:"mountpoint"`
	Size       int64          `json:"size"`
	SizeStart  int64          `json:"size_start"`
	Growth     int64          `json:"growth"`
	RefCount   int64          `json:"ref_count"`
	UsedBy     []volumeUsedBy `json:"used_by"`
	Unused     bool           `json:"unused"`
}

type volumesSummary struct {
	Count       int64 `json:"count"`
	TotalSize   int64 `json:"total_size"`
	UnusedCount int64 `json:"unused_count"`
	UnusedSize  int64 `json:"unused_size"`
}

type volumesReportResponse struct {
	reportHeader
	Supported struct {
		Sizes bool `json:"sizes"`
	} `json:"supported"`
	Summary volumesSummary `json:"summary"`
	Volumes []volumeOut    `json:"volumes"`
}

// parseUsedBy decodes a volume sample's used_by JSON. Bad JSON yields an empty
// list rather than an error, because the sample itself is still valid.
func parseUsedBy(raw string) []volumeUsedBy {
	out := []volumeUsedBy{}
	if raw == "" {
		return out
	}
	var parsed []volumeUsedBy
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return out
	}
	return append(out, parsed...)
}

// buildVolumesReport groups samples by name (oldest first within each group)
// and adds live volumes that have no sample in the window.
func buildVolumesReport(samples []tsdb.VolumeSample, live []protocol.Volume) []volumeOut {
	sort.SliceStable(samples, func(i, j int) bool { return samples[i].Time.Before(samples[j].Time) })
	groups := make(map[string][]tsdb.VolumeSample)
	for _, s := range samples {
		groups[s.Name] = append(groups[s.Name], s)
	}

	out := make([]volumeOut, 0, len(groups)+len(live))
	for name, ss := range groups {
		first, last := ss[0], ss[len(ss)-1]
		v := volumeOut{
			Name:       name,
			Driver:     last.Driver,
			Mountpoint: last.Mountpoint,
			Size:       last.Size,
			SizeStart:  first.Size,
			UsedBy:     parseUsedBy(last.UsedBy),
			Unused:     last.Unused,
		}
		v.RefCount = int64(len(v.UsedBy))
		if last.Size >= 0 && first.Size >= 0 {
			v.Growth = last.Size - first.Size
		}
		out = append(out, v)
	}

	seen := make(map[string]bool, len(groups))
	for name := range groups {
		seen[name] = true
	}
	for _, lv := range live {
		if seen[lv.Name] {
			continue
		}
		seen[lv.Name] = true
		v := volumeOut{
			Name:       lv.Name,
			Driver:     lv.Driver,
			Mountpoint: lv.Mountpoint,
			Size:       -1,
			SizeStart:  -1,
			UsedBy:     []volumeUsedBy{},
		}
		if lv.UsageData != nil && lv.UsageData.RefCount >= 0 {
			v.RefCount = lv.UsageData.RefCount
			v.Unused = lv.UsageData.RefCount == 0
		}
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// GetVolumesReport returns volume sizes, growth in the window, users and the
// unused flag.
// GET /api/v1/agents/{id}/reports/volumes
func (h *AgentHandler) GetVolumesReport(w http.ResponseWriter, r *http.Request) {
	sc, ok := h.openReportScope(w, r)
	if !ok {
		return
	}
	samples, err := h.Store.VolumeSamples(r.Context(), sc.agentID, sc.rng)
	if err != nil {
		ErrorJSON(w, http.StatusInternalServerError, "Failed to query volume samples: "+err.Error())
		return
	}
	volumes := buildVolumesReport(samples, sc.live.volumes)

	var sum volumesSummary
	for _, v := range volumes {
		sum.Count++
		if v.Size >= 0 {
			sum.TotalSize += v.Size
		}
		if v.Unused {
			sum.UnusedCount++
			if v.Size >= 0 {
				sum.UnusedSize += v.Size
			}
		}
	}

	if sc.csv {
		rows := make([][]string, 0, len(volumes))
		for _, v := range volumes {
			names := make([]string, 0, len(v.UsedBy))
			for _, u := range v.UsedBy {
				names = append(names, csvText(u.Name))
			}
			rows = append(rows, []string{
				csvText(v.Name), csvText(v.Driver), csvText(v.Mountpoint), csvInt(v.Size),
				csvInt(v.SizeStart), csvInt(v.Growth), csvInt(v.RefCount),
				strconv.FormatBool(v.Unused), strings.Join(names, ";"),
			})
		}
		writeCSV(w, "volumes-report.csv", []string{"name", "driver", "mountpoint", "size", "size_start",
			"growth", "ref_count", "unused", "used_by"}, rows)
		return
	}

	resp := volumesReportResponse{
		reportHeader: sc.header(0),
		Summary:      sum,
		Volumes:      volumes,
	}
	resp.Supported.Sizes = sc.live.disk != nil
	WriteJSON(w, http.StatusOK, resp)
}

// ---------------------------------------------------------------------------
// Routes
// ---------------------------------------------------------------------------

// registerReportRoutes mounts the history and reports routes. history needs
// only reports:read; the three reports and the container series also need the
// "reports" licence feature.
func (h *AgentHandler) registerReportRoutes(r chi.Router, requirePermission func(obj, act string) func(http.Handler) http.Handler, featureGate func(string) func(http.Handler) http.Handler) {
	r.Group(func(r chi.Router) {
		r.Use(requirePermission("reports", "read"))
		r.Get("/agents/{id}/history", h.GetAgentHistory)
	})
	r.Group(func(r chi.Router) {
		r.Use(featureGate("reports"))
		r.Use(requirePermission("reports", "read"))
		r.Get("/agents/{id}/reports/images", h.GetImagesReport)
		r.Get("/agents/{id}/reports/containers", h.GetContainersReport)
		r.Get("/agents/{id}/reports/containers/{containerId}/series", h.GetContainerReportSeries)
		r.Get("/agents/{id}/reports/volumes", h.GetVolumesReport)
	})
}
