package agent

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"conman-agent/internal/gpu"
	conmanruntime "conman-agent/internal/runtime"
	"conman-agent/pkg/protocol"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/image"
	"github.com/docker/docker/api/types/volume"
	"github.com/shirou/gopsutil/v3/disk"
	gnet "github.com/shirou/gopsutil/v3/net"
)

// extrasRuntime overrides only the methods these tests exercise. Any other
// ContainerRuntime method panics through the nil embedded interface.
type extrasRuntime struct {
	conmanruntime.ContainerRuntime
	details   map[string]types.ContainerJSON
	detailErr error
	inspects  map[string]int
	basicInsp map[string]protocol.Container
	tops      map[string]container.ContainerTopOKBody
	disk      types.DiskUsage
	diskErr   error
}

func (r *extrasRuntime) InspectContainerDetail(_ context.Context, id string) (types.ContainerJSON, error) {
	if r.inspects == nil {
		r.inspects = map[string]int{}
	}
	r.inspects[id]++
	if r.detailErr != nil {
		return types.ContainerJSON{}, r.detailErr
	}
	d, ok := r.details[id]
	if !ok {
		return types.ContainerJSON{}, errors.New("no such container")
	}
	return d, nil
}

func (r *extrasRuntime) InspectContainer(_ context.Context, id string) (*protocol.Container, error) {
	c, ok := r.basicInsp[id]
	if !ok {
		return nil, errors.New("no such container")
	}
	return &c, nil
}

func (r *extrasRuntime) ContainerTop(_ context.Context, id string, _ []string) (container.ContainerTopOKBody, error) {
	top, ok := r.tops[id]
	if !ok {
		return container.ContainerTopOKBody{}, errors.New("not running")
	}
	return top, nil
}

func (r *extrasRuntime) SystemDiskUsage(context.Context) (types.DiskUsage, error) {
	return r.disk, r.diskErr
}

// gpuFake answers nvidia-smi calls with fixed output.
type gpuFake struct {
	apps []byte
	pmon []byte
}

func (g gpuFake) Output(_ context.Context, _ string, args ...string) ([]byte, error) {
	switch args[0] {
	case "--query-compute-apps=pid,gpu_uuid,used_memory":
		return g.apps, nil
	case "pmon":
		return g.pmon, nil
	}
	return nil, errors.New("unexpected call")
}

func inspectJSON(restarts int, status string, gpuReq bool) types.ContainerJSON {
	hc := &container.HostConfig{}
	if gpuReq {
		hc.Resources.DeviceRequests = []container.DeviceRequest{{Capabilities: [][]string{{"gpu"}}}}
	}
	return types.ContainerJSON{
		ContainerJSONBase: &types.ContainerJSONBase{
			RestartCount: restarts,
			State:        &types.ContainerState{Status: status, ExitCode: 3},
			HostConfig:   hc,
		},
		Config: &container.Config{},
	}
}

func TestMapDiskUsage(t *testing.T) {
	now := time.Unix(100, 0)
	used := time.Unix(50, 0)
	du := types.DiskUsage{
		LayersSize: 1000,
		Volumes: []*volume.Volume{
			{Name: "data", UsageData: &volume.UsageData{Size: 300, RefCount: 2}},
			{Name: "unknown"}, // no UsageData: reported as -1
			nil,
		},
		Images: []*image.Summary{
			{ID: "sha256:a", Size: 500, SharedSize: 200, Containers: 1},
			nil,
		},
		Containers: []*types.Container{{ID: "c1", SizeRw: 40}, nil},
		BuildCache: []*types.BuildCache{
			{ID: "b1", Type: "regular", Size: 70, UsageCount: 3, CreatedAt: now, LastUsedAt: &used},
			{ID: "b2", Size: 30},
			nil,
		},
	}

	rep := mapDiskUsage(du, now)

	if rep.CollectedAt != now || rep.LayersSize != 1000 || rep.ImagesSize != 1000 {
		t.Fatalf("header = %+v", rep)
	}
	if rep.VolumesSize != 300 || rep.ContainersSize != 40 || rep.BuildCacheSize != 100 {
		t.Fatalf("totals volumes=%d containers=%d build=%d", rep.VolumesSize, rep.ContainersSize, rep.BuildCacheSize)
	}
	if len(rep.Volumes) != 2 || rep.Volumes[0].Size != 300 || rep.Volumes[0].RefCount != 2 {
		t.Fatalf("volumes = %+v", rep.Volumes)
	}
	if rep.Volumes[1].Size != -1 || rep.Volumes[1].RefCount != -1 {
		t.Fatalf("unsized volume = %+v", rep.Volumes[1])
	}
	if len(rep.Images) != 1 || rep.Images[0].SharedSize != 200 || rep.Images[0].Containers != 1 {
		t.Fatalf("images = %+v", rep.Images)
	}
	if len(rep.Containers) != 1 || rep.Containers[0].SizeRw != 40 {
		t.Fatalf("containers = %+v", rep.Containers)
	}
	if len(rep.BuildCache) != 2 || !rep.BuildCache[0].LastUsedAt.Equal(used) || !rep.BuildCache[1].LastUsedAt.IsZero() {
		t.Fatalf("build cache = %+v", rep.BuildCache)
	}
}

func TestDiskUsageAttachedUntilDelivered(t *testing.T) {
	var e agentExtras
	rep := &protocol.DiskUsageReport{LayersSize: 1}
	e.setDiskUsage(rep)

	r := &protocol.AgentReport{}
	e.attachReportExtras(r)
	if r.DiskUsage != rep {
		t.Fatal("pending poll should be attached")
	}

	// A different poll landing while this one is in flight stays pending.
	e.markDiskUsageDelivered(&protocol.DiskUsageReport{})
	r2 := &protocol.AgentReport{}
	e.attachReportExtras(r2)
	if r2.DiskUsage != rep {
		t.Fatal("unrelated delivery must not clear the pending poll")
	}

	e.markDiskUsageDelivered(rep)
	r3 := &protocol.AgentReport{}
	e.attachReportExtras(r3)
	if r3.DiskUsage != nil {
		t.Fatal("delivered poll must not be attached again (one-shot)")
	}
}

func TestPollDiskUsageNotSupportedIsSilent(t *testing.T) {
	a := &Agent{runtime: &extrasRuntime{diskErr: conmanruntime.ErrNotSupported}}
	if err := a.pollDiskUsage(context.Background()); err != nil {
		t.Fatalf("ErrNotSupported should be silent, got %v", err)
	}
	r := &protocol.AgentReport{}
	a.ext.attachReportExtras(r)
	if r.DiskUsage != nil {
		t.Fatal("no poll should be attached")
	}
}

func TestPollDiskUsageStoresMappedReport(t *testing.T) {
	a := &Agent{runtime: &extrasRuntime{disk: types.DiskUsage{LayersSize: 9}}}
	if err := a.pollDiskUsage(context.Background()); err != nil {
		t.Fatal(err)
	}
	r := &protocol.AgentReport{}
	a.ext.attachReportExtras(r)
	if r.DiskUsage == nil || r.DiskUsage.LayersSize != 9 {
		t.Fatalf("report disk usage = %+v", r.DiskUsage)
	}
}

func TestSumHostNetworkExcludesLoopback(t *testing.T) {
	rx, tx := sumHostNetwork([]gnet.IOCountersStat{
		{Name: "lo", BytesRecv: 1000, BytesSent: 1000},
		{Name: "eth0", BytesRecv: 10, BytesSent: 20},
		{Name: "wlan0", BytesRecv: 5, BytesSent: 6},
	})
	if rx != 15 || tx != 26 {
		t.Fatalf("rx=%d tx=%d", rx, tx)
	}
}

func TestSumHostDisksCountsWholeDisksOnly(t *testing.T) {
	r, w := sumHostDisks(map[string]disk.IOCountersStat{
		"sda":       {ReadBytes: 100, WriteBytes: 10},
		"sda1":      {ReadBytes: 100, WriteBytes: 10}, // partition: same bytes again
		"nvme0n1":   {ReadBytes: 50, WriteBytes: 5},
		"nvme0n1p1": {ReadBytes: 50, WriteBytes: 5},
		"dm-0":      {ReadBytes: 999, WriteBytes: 999},
	})
	if r != 150 || w != 15 {
		t.Fatalf("read=%d write=%d", r, w)
	}
}

func TestSumHostDisksFallbackSkipsLoopAndRam(t *testing.T) {
	r, w := sumHostDisks(map[string]disk.IOCountersStat{
		"loop0": {ReadBytes: 999, WriteBytes: 999},
		"ram0":  {ReadBytes: 999, WriteBytes: 999},
		"zz0":   {ReadBytes: 7, WriteBytes: 3},
	})
	if r != 7 || w != 3 {
		t.Fatalf("read=%d write=%d", r, w)
	}
}

func TestInspectCacheDueRules(t *testing.T) {
	c := newInspectCache(time.Minute)
	t0 := time.Unix(1000, 0)
	if !c.due("a", "Up 1 minute", t0) {
		t.Fatal("unseen container must be due")
	}
	c.store("a", "Up 1 minute", conmanruntime.ContainerFacts{RestartCount: 1}, t0)
	if c.due("a", "Up 1 minute", t0.Add(10*time.Second)) {
		t.Fatal("fresh entry with same status should not be due")
	}
	if !c.due("a", "Restarting (1) 2 seconds ago", t0.Add(10*time.Second)) {
		t.Fatal("status change must be due")
	}
	if !c.due("a", "Up 1 minute", t0.Add(time.Minute)) {
		t.Fatal("entry older than the interval must be due")
	}
	c.invalidate("a")
	if !c.due("a", "Up 1 minute", t0.Add(time.Second)) {
		t.Fatal("event-invalidated entry must be due")
	}
	c.invalidate("unknown") // no-op, must not panic
}

func TestInspectCacheRetainOnlyDropsGone(t *testing.T) {
	c := newInspectCache(time.Minute)
	c.store("a", "s", conmanruntime.ContainerFacts{}, time.Now())
	c.store("b", "s", conmanruntime.ContainerFacts{}, time.Now())
	c.retainOnly(map[string]bool{"a": true})
	if _, ok := c.get("b"); ok {
		t.Fatal("removed container should be evicted")
	}
	if _, ok := c.get("a"); !ok {
		t.Fatal("live container should be kept")
	}
}

func TestRefreshContainerFactsInspectsOnlyWhenDue(t *testing.T) {
	rt := &extrasRuntime{details: map[string]types.ContainerJSON{"c1": inspectJSON(4, "running", false)}}
	a := &Agent{runtime: rt}
	a.ext.inspect = *newInspectCache(time.Hour)
	a.containers = []protocol.Container{{ID: "c1", Status: "Up 1 minute", State: "running"}}

	a.refreshContainerFacts(context.Background())
	a.refreshContainerFacts(context.Background())

	if rt.inspects["c1"] != 1 {
		t.Fatalf("inspect calls = %d, want 1", rt.inspects["c1"])
	}
	c := a.containers[0]
	if c.RestartCount != 4 || c.ExitCode != 3 {
		t.Fatalf("facts not applied: %+v", c)
	}
}

func TestRefreshContainerFactsKeepsListRestartCount(t *testing.T) {
	rt := &extrasRuntime{details: map[string]types.ContainerJSON{"c1": inspectJSON(4, "running", false)}}
	a := &Agent{runtime: rt}
	a.ext.inspect = *newInspectCache(time.Hour)
	a.containers = []protocol.Container{{ID: "c1", Status: "s", RestartCount: 9}}
	a.refreshContainerFacts(context.Background())
	if a.containers[0].RestartCount != 9 {
		t.Fatalf("list value should win, got %d", a.containers[0].RestartCount)
	}
}

func TestInspectFactsFallsBackWhenDetailUnsupported(t *testing.T) {
	rt := &extrasRuntime{
		detailErr: conmanruntime.ErrNotSupported,
		basicInsp: map[string]protocol.Container{"c1": {RestartCount: 2, Health: "healthy", OOMKilled: true}},
	}
	a := &Agent{runtime: rt}
	f, err := a.inspectFacts(context.Background(), "c1")
	if err != nil {
		t.Fatal(err)
	}
	if f.RestartCount != 2 || f.Health != "healthy" || !f.OOMKilled {
		t.Fatalf("facts = %+v", f)
	}
}

func TestApplyGPUMetricsAttributesCandidateAndScan(t *testing.T) {
	apps := []byte("1234, GPU-a, 500\n5678, GPU-a, 100\n")
	pmon := []byte("    0   1234   C   40   10   -   -\n    0   5678   C   10   2   -   -\n")

	rt := &extrasRuntime{
		tops: map[string]container.ContainerTopOKBody{
			"gpuc":  {Titles: []string{"UID", "PID", "CMD"}, Processes: [][]string{{"0", "1234", "python"}}},
			"other": {Titles: []string{"PID", "CMD"}, Processes: [][]string{{"5678", "sleep"}}},
		},
	}
	a := &Agent{runtime: rt}
	a.ext.inspect = *newInspectCache(time.Hour)
	a.ext.inspect.store("gpuc", "Up", conmanruntime.ContainerFacts{GPURequested: true}, time.Now())
	a.ext.gpuCollector = gpu.NewCollector("nvidia-smi", gpuFake{apps: apps, pmon: pmon})
	a.containers = []protocol.Container{
		{ID: "gpuc", State: "running"},
		{ID: "other", State: "running"},
	}
	a.metrics = []protocol.ContainerMetrics{{ContainerID: "gpuc"}, {ContainerID: "other"}}

	a.applyGPUMetrics(context.Background())

	m := map[string]protocol.ContainerMetrics{}
	for _, x := range a.metrics {
		m[x.ContainerID] = x
	}
	if m["gpuc"].GPUPercent != 40 || m["gpuc"].GPUMemoryUsed != 500*1024*1024 {
		t.Fatalf("gpuc = %+v", m["gpuc"])
	}
	// "other" is not a GPU candidate, so it is only found by the full scan.
	if m["other"].GPUPercent != 10 || m["other"].GPUMemoryUsed != 100*1024*1024 {
		t.Fatalf("other = %+v", m["other"])
	}
}

func TestApplyGPUMetricsDisabledIsNoop(t *testing.T) {
	a := &Agent{}
	a.metrics = []protocol.ContainerMetrics{{ContainerID: "x"}}
	a.applyGPUMetrics(context.Background())
	if a.metrics[0].GPUPercent != 0 {
		t.Fatal("disabled GPU must not touch metrics")
	}
}

func TestHandleRefreshRejectsGET(t *testing.T) {
	a := &Agent{}
	rec := httptest.NewRecorder()
	a.handleRefresh(rec, httptest.NewRequest(http.MethodGet, "/api/refresh", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d", rec.Code)
	}
}
