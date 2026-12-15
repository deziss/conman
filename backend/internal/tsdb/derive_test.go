package tsdb

import (
	"encoding/json"
	"testing"
	"time"

	"conman-backend/pkg/protocol"
)

var t0 = time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

func ctrMetric(id string, at time.Time, rx uint64) protocol.ContainerMetrics {
	return protocol.ContainerMetrics{ContainerID: id, ContainerName: id, Timestamp: at, NetworkRx: rx}
}

func TestContainerRatesAndCounterReset(t *testing.T) {
	d := NewDeriver()
	recv := t0.Add(time.Hour)

	first := d.Report("a", &protocol.AgentReport{Timestamp: t0, Metrics: []protocol.ContainerMetrics{ctrMetric("c", t0, 1000)}}, recv)
	if first.ContainerSamples[0].NetRxRate != nil {
		t.Fatal("first sample must have no rate")
	}

	second := d.Report("a", &protocol.AgentReport{Timestamp: t0.Add(10 * time.Second), Metrics: []protocol.ContainerMetrics{ctrMetric("c", t0.Add(10*time.Second), 2000)}}, recv)
	if got := second.ContainerSamples[0].NetRxRate; got == nil || *got != 100 {
		t.Fatalf("rate = %v, want 100 B/s", got)
	}

	// Counter went backwards: container restarted. No rate, and it becomes the new baseline.
	reset := d.Report("a", &protocol.AgentReport{Timestamp: t0.Add(20 * time.Second), Metrics: []protocol.ContainerMetrics{ctrMetric("c", t0.Add(20*time.Second), 50)}}, recv)
	if reset.ContainerSamples[0].NetRxRate != nil {
		t.Fatal("counter reset must produce no rate")
	}
	next := d.Report("a", &protocol.AgentReport{Timestamp: t0.Add(30 * time.Second), Metrics: []protocol.ContainerMetrics{ctrMetric("c", t0.Add(30*time.Second), 150)}}, recv)
	if got := next.ContainerSamples[0].NetRxRate; got == nil || *got != 10 {
		t.Fatalf("rate after reset = %v, want 10 B/s", got)
	}
}

// cgroup v2 answers "no memory limit" with math.MaxUint64. That is the ordinary
// state of a container started without --memory, and SQLite's driver rejects a
// uint64 with the high bit set — which, because the batch is a single INSERT,
// silently discarded every sample in the report. See capBytes.
func TestUnlimitedMemoryLimitIsStoredAsNoLimit(t *testing.T) {
	const unlimited = ^uint64(0) // math.MaxUint64, as cgroup v2 reports it
	maxInt64 := uint64(1<<63 - 1)

	metrics := []protocol.ContainerMetrics{
		{ContainerID: "v2unlimited", ContainerName: "v2unlimited", Timestamp: t0, MemoryLimit: unlimited},
		{ContainerID: "v1unlimited", ContainerName: "v1unlimited", Timestamp: t0, MemoryLimit: maxInt64},
		{ContainerID: "capped", ContainerName: "capped", Timestamp: t0, MemoryLimit: 512 << 20},
	}
	b := NewDeriver().Report("a", &protocol.AgentReport{Timestamp: t0, Metrics: metrics}, t0.Add(time.Minute))

	want := map[string]uint64{"v2unlimited": 0, "v1unlimited": maxInt64, "capped": 512 << 20}
	for _, s := range b.ContainerSamples {
		if got := s.MemoryLimit; got != want[s.ContainerID] {
			t.Errorf("%s: MemoryLimit = %d, want %d", s.ContainerID, got, want[s.ContainerID])
		}
		if s.MemoryLimit > maxInt64 {
			t.Errorf("%s: MemoryLimit %d is unwritable to SQLite", s.ContainerID, s.MemoryLimit)
		}
	}
}

func TestReplayWritesSamplesButNoDiffs(t *testing.T) {
	d := NewDeriver()
	recv := t0.Add(time.Hour)
	d.Report("a", &protocol.AgentReport{Timestamp: t0.Add(time.Minute), Metrics: []protocol.ContainerMetrics{ctrMetric("c", t0.Add(time.Minute), 1000)}}, recv)

	// A buffered report from earlier arrives late.
	old := d.Report("a", &protocol.AgentReport{Timestamp: t0, Metrics: []protocol.ContainerMetrics{ctrMetric("c", t0, 500)}}, recv)
	if len(old.ContainerSamples) != 1 || old.ContainerSamples[0].Time != t0 {
		t.Fatalf("replayed sample not written at its own time: %+v", old.ContainerSamples)
	}
	if old.ContainerSamples[0].NetRxRate != nil {
		t.Fatal("replayed sample must not carry a rate")
	}

	// The next in-order report still measures from the newest baseline.
	cur := d.Report("a", &protocol.AgentReport{Timestamp: t0.Add(2 * time.Minute), Metrics: []protocol.ContainerMetrics{ctrMetric("c", t0.Add(2*time.Minute), 1600)}}, recv)
	if got := cur.ContainerSamples[0].NetRxRate; got == nil || *got != 10 {
		t.Fatalf("rate after replay = %v, want 10 B/s", got)
	}
}

func TestImageBuiltPulledAndRemoved(t *testing.T) {
	d := NewDeriver()
	recv := t0.Add(time.Hour)
	base := protocol.AgentReport{Timestamp: t0, Images: []protocol.Image{
		{ID: "sha256:old", RepoTags: []string{"old:1"}, Size: 100},
	}}
	if b := d.Report("a", &base, recv); len(b.ImageEvents) != 0 {
		t.Fatalf("first report sets the baseline and must not emit events: %+v", b.ImageEvents)
	}

	next := protocol.AgentReport{Timestamp: t0.Add(time.Minute), Images: []protocol.Image{
		{ID: "sha256:built", RepoTags: []string{"app:dev"}, Size: 50},
		{ID: "sha256:pulled", RepoTags: []string{"nginx:1"}, RepoDigests: []string{"nginx@sha256:x"}, Size: 80},
	}}
	b := d.Report("a", &next, recv)
	actions := map[string]string{}
	for _, e := range b.ImageEvents {
		actions[e.ImageID] = e.Action
	}
	if actions["sha256:built"] != ImageActionBuilt || actions["sha256:pulled"] != ImageActionPulled || actions["sha256:old"] != ImageActionRemoved {
		t.Fatalf("image actions = %v", actions)
	}
}

func TestEventSuppressesDuplicateImageDiff(t *testing.T) {
	d := NewDeriver()
	recv := t0.Add(time.Hour)
	d.Report("a", &protocol.AgentReport{Timestamp: t0}, recv)

	// A pull event arrives first (with its own ImageEvent), then the report shows the image.
	ev := d.Event("a", protocol.ContainerEvent{Type: "image", Action: "pull", ContainerID: "sha256:p", Timestamp: t0.Add(time.Second),
		Attributes: map[string]string{"name": "nginx:1"}}, recv)
	if len(ev.ImageEvents) != 1 || ev.ImageEvents[0].Action != ImageActionPulled {
		t.Fatalf("pull event = %+v", ev.ImageEvents)
	}
	b := d.Report("a", &protocol.AgentReport{Timestamp: t0.Add(time.Minute), Images: []protocol.Image{
		{ID: "sha256:p", RepoTags: []string{"nginx:1"}, RepoDigests: []string{"d"}, Size: 1},
	}}, recv)
	for _, e := range b.ImageEvents {
		if e.ImageID == "sha256:p" {
			t.Fatalf("image already recorded by event was diffed again: %+v", e)
		}
	}
}

func TestRemovedImageUsesUniqueSizeFromDiskUsage(t *testing.T) {
	d := NewDeriver()
	recv := t0.Add(time.Hour)
	d.Report("a", &protocol.AgentReport{Timestamp: t0, Images: []protocol.Image{{ID: "sha256:gone", Size: 1000}}}, recv)
	b := d.Report("a", &protocol.AgentReport{
		Timestamp: t0.Add(time.Minute),
		DiskUsage: &protocol.DiskUsageReport{CollectedAt: t0.Add(time.Minute), Images: []protocol.ImageDiskUsage{{ID: "sha256:gone", Size: 300}}},
	}, recv)
	var removed *ImageEvent
	for i := range b.ImageEvents {
		if b.ImageEvents[i].Action == ImageActionRemoved {
			removed = &b.ImageEvents[i]
		}
	}
	if removed == nil || removed.Size != 300 {
		t.Fatalf("removed event = %+v, want unique size 300", removed)
	}
}

func TestBuildCacheDeltas(t *testing.T) {
	d := NewDeriver()
	recv := t0.Add(time.Hour)
	df := func(at time.Time, recs ...protocol.BuildCacheRecord) *protocol.DiskUsageReport {
		return &protocol.DiskUsageReport{CollectedAt: at, BuildCache: recs}
	}

	// First poll is a baseline: totals only, no deltas.
	b := d.Report("a", &protocol.AgentReport{Timestamp: t0, DiskUsage: df(t0,
		protocol.BuildCacheRecord{ID: "r1", Size: 100, UsageCount: 1},
		protocol.BuildCacheRecord{ID: "r2", Size: 200, UsageCount: 1},
	)}, recv)
	if s := b.BuildCache[0]; s.TotalSize != 300 || s.CreatedBytes != 0 || s.RemovedBytes != 0 {
		t.Fatalf("baseline sample = %+v", s)
	}

	// r1 reused, r2 vanished, r3 created.
	at := t0.Add(5 * time.Minute)
	b = d.Report("a", &protocol.AgentReport{Timestamp: at, DiskUsage: df(at,
		protocol.BuildCacheRecord{ID: "r1", Size: 100, UsageCount: 3},
		protocol.BuildCacheRecord{ID: "r3", Size: 40, UsageCount: 0},
	)}, recv)
	s := b.BuildCache[0]
	if s.CreatedBytes != 40 || s.CreatedRecords != 1 {
		t.Fatalf("created = %d/%d, want 40/1", s.CreatedBytes, s.CreatedRecords)
	}
	if s.ReusedBytes != 100 || s.ReusedRecords != 1 {
		t.Fatalf("reused = %d/%d, want 100/1", s.ReusedBytes, s.ReusedRecords)
	}
	if s.RemovedBytes != 200 || s.RemovedRecords != 1 {
		t.Fatalf("removed = %d/%d, want 200/1", s.RemovedBytes, s.RemovedRecords)
	}
}

func TestInventoryOncePerMinuteAndUnusedCounts(t *testing.T) {
	d := NewDeriver()
	recv := t0.Add(time.Hour)
	rep := protocol.AgentReport{
		Timestamp: t0,
		Containers: []protocol.Container{
			{ID: "c1", State: "running", ImageID: "sha256:used", Mounts: []protocol.Mount{{Type: "volume", Name: "data"}}},
			{ID: "c2", State: "exited", Health: "unhealthy", ImageID: "sha256:used"},
		},
		Images: []protocol.Image{
			{ID: "sha256:used", RepoTags: []string{"app:1"}, Size: 10},
			{ID: "sha256:unused", RepoTags: []string{"old:1"}, Size: 20},
			{ID: "sha256:dangling", RepoTags: []string{"<none>:<none>"}, Size: 5},
		},
		Volumes: []protocol.Volume{{Name: "data", Mountpoint: "/v/data"}, {Name: "spare"}},
	}
	b := d.Report("a", &rep, recv)
	if len(b.Inventory) != 1 {
		t.Fatalf("inventory rows = %d, want 1", len(b.Inventory))
	}
	inv := b.Inventory[0]
	if inv.ContainersRunning != 1 || inv.ContainersStopped != 1 || inv.ContainersUnhealthy != 1 {
		t.Fatalf("container counts = %+v", inv)
	}
	if inv.ImagesUnusedCount != 2 || inv.ImagesUnusedSize != 25 || inv.ImagesDanglingCount != 1 {
		t.Fatalf("image counts = %+v", inv)
	}
	if inv.VolumesUnusedCount != 1 {
		t.Fatalf("unused volumes = %d, want 1", inv.VolumesUnusedCount)
	}

	again := d.Report("a", &protocol.AgentReport{Timestamp: t0.Add(20 * time.Second), Containers: rep.Containers}, recv)
	if len(again.Inventory) != 0 {
		t.Fatal("second report in the same minute must not write inventory again")
	}
}

func TestVolumeUsedByJSON(t *testing.T) {
	d := NewDeriver()
	recv := t0.Add(time.Hour)
	b := d.Report("a", &protocol.AgentReport{
		Timestamp:  t0,
		Containers: []protocol.Container{{ID: "c1", Name: "web", State: "running", Mounts: []protocol.Mount{{Type: "volume", Name: "data"}}}},
		Volumes:    []protocol.Volume{{Name: "data", Mountpoint: "/v/data"}},
		DiskUsage:  &protocol.DiskUsageReport{CollectedAt: t0, Volumes: []protocol.VolumeDiskUsage{{Name: "data", Size: 4096}}},
	}, recv)
	if len(b.Volumes) != 1 {
		t.Fatalf("volume rows = %d", len(b.Volumes))
	}
	v := b.Volumes[0]
	if v.Size != 4096 || v.Unused || v.Mountpoint != "/v/data" {
		t.Fatalf("volume = %+v", v)
	}
	var refs []usedByRef
	if err := json.Unmarshal([]byte(v.UsedBy), &refs); err != nil || len(refs) != 1 || refs[0].Name != "web" {
		t.Fatalf("used_by = %s (%v)", v.UsedBy, err)
	}
}

func TestContainerEventMapping(t *testing.T) {
	d := NewDeriver()
	recv := t0.Add(time.Hour)
	cases := []struct {
		ev     protocol.ContainerEvent
		action string
		exit   int
		health string
	}{
		{protocol.ContainerEvent{Action: "die", Attributes: map[string]string{"exitCode": "137"}}, "die", 137, ""},
		{protocol.ContainerEvent{Action: "oom"}, "oom", 0, ""},
		{protocol.ContainerEvent{Action: "health_status: unhealthy"}, "health_status", 0, "unhealthy"},
		{protocol.ContainerEvent{Action: "restart"}, "restart", 0, ""},
	}
	for _, c := range cases {
		c.ev.ContainerID = "c1"
		c.ev.Timestamp = t0
		b := d.Event("a", c.ev, recv)
		if len(b.ContainerEvents) != 1 {
			t.Fatalf("%s: got %d rows", c.ev.Action, len(b.ContainerEvents))
		}
		row := b.ContainerEvents[0]
		if row.Action != c.action || row.ExitCode != c.exit || row.Health != c.health {
			t.Fatalf("%s: row = %+v", c.ev.Action, row)
		}
	}
	if b := d.Event("a", protocol.ContainerEvent{Action: "exec_start: sh"}, recv); len(b.ContainerEvents) != 0 {
		t.Fatal("unrelated container action must be ignored")
	}
}

func TestBuilderPruneAndImagePruneReclaimed(t *testing.T) {
	d := NewDeriver()
	recv := t0.Add(time.Hour)
	b := d.Event("a", protocol.ContainerEvent{Type: "builder", Action: "prune", Timestamp: t0,
		Attributes: map[string]string{"reclaimed": "4096"}}, recv)
	if len(b.ImageEvents) != 1 || b.ImageEvents[0].Action != ImageActionBuildCachePruned || b.ImageEvents[0].Reclaimed != 4096 {
		t.Fatalf("builder prune = %+v", b.ImageEvents)
	}
	b = d.Event("a", protocol.ContainerEvent{Type: "image", Action: "prune", Timestamp: t0,
		Attributes: map[string]string{"reclaimed": "777"}}, recv)
	if len(b.ImageEvents) != 1 || b.ImageEvents[0].Action != ImageActionPruned || b.ImageEvents[0].Reclaimed != 777 {
		t.Fatalf("image prune = %+v", b.ImageEvents)
	}
}

func TestClampFutureTimestamp(t *testing.T) {
	got := clampTime(t0.Add(time.Hour), t0)
	if !got.Equal(t0.Add(time.Minute)) {
		t.Fatalf("clamp = %v, want now+1m", got)
	}
	if !clampTime(time.Time{}, t0).Equal(t0) {
		t.Fatal("zero timestamp must map to now")
	}
}

// Every sample a report produces must carry the agent ID: the history queries
// filter on it, so a sample without one is written but can never be read back
// (and rollups would pool such samples across agents).
func TestReportSamplesCarryAgentID(t *testing.T) {
	d := NewDeriver()
	recv := t0.Add(time.Hour)
	stats := func(rx uint64) *protocol.SystemStats {
		return &protocol.SystemStats{CPUPercent: 10, MemoryPercent: 20, DiskPercent: 30, NetworkRx: rx, NetworkTx: rx, DiskRead: rx, DiskWrite: rx}
	}
	first := d.Report("agent-7", &protocol.AgentReport{Timestamp: t0, Stats: stats(1000)}, recv)
	b := d.Report("agent-7", &protocol.AgentReport{
		Timestamp:  t0.Add(10 * time.Second),
		Stats:      stats(2000),
		Metrics:    []protocol.ContainerMetrics{ctrMetric("c", t0.Add(10*time.Second), 1)},
		Containers: []protocol.Container{{ID: "c", Name: "c", State: "running"}},
		GPUs:       []protocol.GPUStats{{Index: 0, UtilPercent: 50}},
	}, recv)

	if len(b.HostSamples) != 1 || b.HostSamples[0].AgentID != "agent-7" {
		t.Fatalf("host samples = %+v, want one with AgentID agent-7", b.HostSamples)
	}
	if got := b.HostSamples[0].NetRxRate; got == nil || *got != 100 {
		t.Fatalf("host net rx rate = %v, want 100 B/s", got)
	}
	if len(b.ContainerSamples) != 1 || b.ContainerSamples[0].AgentID != "agent-7" {
		t.Fatalf("container samples = %+v", b.ContainerSamples)
	}
	if len(b.StateSamples) != 1 || b.StateSamples[0].AgentID != "agent-7" {
		t.Fatalf("state samples = %+v", b.StateSamples)
	}
	if len(b.GPUSamples) != 1 || b.GPUSamples[0].AgentID != "agent-7" {
		t.Fatalf("gpu samples = %+v", b.GPUSamples)
	}
	if len(first.Inventory) != 1 || first.Inventory[0].AgentID != "agent-7" {
		t.Fatalf("inventory = %+v", first.Inventory)
	}
}
