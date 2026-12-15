package tsdb

import (
	"encoding/json"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"conman-backend/pkg/protocol"
)

// Deriver turns agent reports and container events into tsdb batches. It is
// independent of any storage backend. It keeps, per agent, the previous
// counters, image and build-cache sets, and the latest disk usage, which is
// what lets it compute rates and diffs.
//
// Callers must feed each agent's reports and events in arrival order (the
// backend shards writes by agent for this). Reports whose timestamp is older
// than the newest one already seen are "replays": their samples are written at
// their own timestamps, but they update no baseline and produce no diffs.
type Deriver struct {
	mu     sync.Mutex
	agents map[string]*agentState
}

// NewDeriver returns an empty deriver.
func NewDeriver() *Deriver {
	return &Deriver{agents: make(map[string]*agentState)}
}

// recentWindow is how long an event suppresses the matching inventory diff,
// so one image change is recorded once even if both the event and the next
// inventory diff see it.
const recentWindow = 15 * time.Minute

// clockSkew is how far ahead of the backend's clock a report timestamp may be
// before it is clamped.
const clockSkew = time.Minute

type ctrCounter struct {
	at             time.Time
	rx, tx, br, bw uint64
}

type hostCounter struct {
	at             time.Time
	rx, tx, dr, dw uint64
}

type imageInfo struct {
	size     int64
	digested bool
	ref      string
}

type bcRecord struct {
	size     int64
	usage    int
	lastUsed time.Time
}

type recentKey struct {
	action string
	id     string
}

type agentState struct {
	mu      sync.Mutex
	agentID string

	lastAt time.Time

	ctr         map[string]ctrCounter
	host        hostCounter
	hostOK      bool
	stateMinute map[string]time.Time
	invMinute   time.Time

	images      map[string]imageInfo
	imagesReady bool
	recent      map[recentKey]time.Time

	df *protocol.DiskUsageReport // latest disk usage (sizes for images and volumes)

	bc      map[string]bcRecord
	bcReady bool

	lastVolAt time.Time
}

func (d *Deriver) state(agentID string) *agentState {
	d.mu.Lock()
	defer d.mu.Unlock()
	st, ok := d.agents[agentID]
	if !ok {
		st = &agentState{
			agentID:     agentID,
			ctr:         make(map[string]ctrCounter),
			stateMinute: make(map[string]time.Time),
			images:      make(map[string]imageInfo),
			recent:      make(map[recentKey]time.Time),
			bc:          make(map[string]bcRecord),
		}
		d.agents[agentID] = st
	}
	return st
}

// Forget drops all state for an agent (used when the agent is deleted).
func (d *Deriver) Forget(agentID string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.agents, agentID)
}

// clampTime maps a zero timestamp to now and caps timestamps at now+1m.
func clampTime(ts, now time.Time) time.Time {
	if ts.IsZero() {
		return now.UTC()
	}
	if max := now.Add(clockSkew); ts.After(max) {
		return max.UTC()
	}
	return ts.UTC()
}

// rateOf returns the per-second rate between two cumulative counters, or nil
// when there is no usable baseline (the counter went backwards, which means a
// reset or a restarted container).
func rateOf(prev, cur uint64, prevAt, at time.Time) *float64 {
	if cur < prev {
		return nil
	}
	dt := at.Sub(prevAt).Seconds()
	if dt <= 0 {
		return nil
	}
	v := float64(cur-prev) / dt
	return &v
}

func fptr(v float64) *float64 { return &v }

// Report derives the batch for one agent report. received is the backend's
// receive time and bounds the report timestamp.
func (d *Deriver) Report(agentID string, r *protocol.AgentReport, received time.Time) *Batch {
	b := &Batch{AgentID: agentID}
	if r == nil {
		return b
	}
	st := d.state(agentID)
	st.mu.Lock()
	defer st.mu.Unlock()

	now := received.UTC()
	at := clampTime(r.Timestamp, now)
	replay := !st.lastAt.IsZero() && at.Before(st.lastAt)
	if !replay && at.After(st.lastAt) {
		st.lastAt = at
	}
	minute := at.Truncate(time.Minute)
	gpuPresent := len(r.GPUs) > 0

	// Container samples and rates.
	seen := make(map[string]bool, len(r.Metrics))
	for _, m := range r.Metrics {
		seen[m.ContainerID] = true
		ts := m.Timestamp
		if ts.IsZero() {
			ts = at
		}
		ts = clampTime(ts, now)
		s := ContainerSample{
			Time:          ts,
			AgentID:       agentID,
			ContainerID:   m.ContainerID,
			ContainerName: m.ContainerName,
			CPUPercent:    m.CPUPercent,
			MemoryUsage:   m.MemoryUsage,
			MemoryLimit:   capBytes(m.MemoryLimit),
			MemoryPercent: m.MemoryPercent,
			NetworkRx:     m.NetworkRx,
			NetworkTx:     m.NetworkTx,
			BlockRead:     m.BlockRead,
			BlockWrite:    m.BlockWrite,
			PIDs:          m.PIDs,
		}
		if gpuPresent {
			s.GPUPercent = fptr(m.GPUPercent)
			s.GPUMemoryUsed = fptr(float64(m.GPUMemoryUsed))
		}
		cur := ctrCounter{at: ts, rx: m.NetworkRx, tx: m.NetworkTx, br: m.BlockRead, bw: m.BlockWrite}
		prev, ok := st.ctr[m.ContainerID]
		if ok && !replay && ts.After(prev.at) {
			s.NetRxRate = rateOf(prev.rx, cur.rx, prev.at, ts)
			s.NetTxRate = rateOf(prev.tx, cur.tx, prev.at, ts)
			s.BlkReadRate = rateOf(prev.br, cur.br, prev.at, ts)
			s.BlkWriteRate = rateOf(prev.bw, cur.bw, prev.at, ts)
		}
		if !replay && (!ok || ts.After(prev.at)) {
			st.ctr[m.ContainerID] = cur
		}
		b.ContainerSamples = append(b.ContainerSamples, s)
	}
	if !replay {
		for id := range st.ctr {
			if !seen[id] {
				delete(st.ctr, id)
			}
		}
	}

	// Host sample, host counters and rates.
	if r.Stats != nil {
		s := r.Stats
		hs := HostSample{
			Time:          at,
			AgentID:       agentID,
			CPUPercent:    s.CPUPercent,
			MemoryPercent: s.MemoryPercent,
			MemoryUsed:    float64(s.MemoryUsed),
			MemoryTotal:   float64(s.MemoryTotal),
			DiskUsed:      float64(s.DiskUsed),
			DiskTotal:     float64(s.DiskTotal),
			DiskPercent:   s.DiskPercent,
		}
		// Old agents never send the cumulative counters; all-zero means unknown.
		hasCounters := s.NetworkRx|s.NetworkTx|s.DiskRead|s.DiskWrite != 0
		cur := hostCounter{at: at, rx: s.NetworkRx, tx: s.NetworkTx, dr: s.DiskRead, dw: s.DiskWrite}
		if hasCounters && st.hostOK && !replay && at.After(st.host.at) {
			hs.NetRxRate = rateOf(st.host.rx, cur.rx, st.host.at, at)
			hs.NetTxRate = rateOf(st.host.tx, cur.tx, st.host.at, at)
			hs.DiskReadRate = rateOf(st.host.dr, cur.dr, st.host.at, at)
			hs.DiskWriteRate = rateOf(st.host.dw, cur.dw, st.host.at, at)
		}
		if hasCounters && !replay && (!st.hostOK || at.After(st.host.at)) {
			st.host = cur
			st.hostOK = true
		}
		if gpuPresent {
			var util, mem float64
			for _, g := range r.GPUs {
				util += g.UtilPercent
				mem += float64(g.MemoryUsed)
			}
			hs.GPUUtil = fptr(util / float64(len(r.GPUs)))
			hs.GPUMemoryUsed = fptr(mem)
		}
		b.HostSamples = append(b.HostSamples, hs)
	}
	for _, g := range r.GPUs {
		b.GPUSamples = append(b.GPUSamples, GPUSample{
			Time:         at,
			AgentID:      agentID,
			GPUIndex:     g.Index,
			GPUUUID:      g.UUID,
			GPUName:      g.Name,
			UtilPercent:  g.UtilPercent,
			MemoryUsed:   float64(g.MemoryUsed),
			MemoryTotal:  float64(g.MemoryTotal),
			TemperatureC: g.TemperatureC,
			PowerW:       g.PowerW,
		})
	}

	// Container state, once a minute per container.
	for _, c := range r.Containers {
		if last, ok := st.stateMinute[c.ID]; ok && last.Equal(minute) {
			continue
		}
		row := ContainerStateSample{
			Time:          minute,
			AgentID:       agentID,
			ContainerID:   c.ID,
			ContainerName: c.Name,
			Image:         c.Image,
			State:         c.State,
			Health:        c.Health,
			RestartCount:  c.RestartCount,
			ExitCode:      c.ExitCode,
			OOMKilled:     c.OOMKilled,
		}
		if c.StartedAt > 0 {
			t := time.Unix(c.StartedAt, 0).UTC()
			row.StartedAt = &t
		}
		b.StateSamples = append(b.StateSamples, row)
		if !replay {
			st.stateMinute[c.ID] = minute
		}
	}
	if !replay {
		present := make(map[string]bool, len(r.Containers))
		for _, c := range r.Containers {
			present[c.ID] = true
		}
		for id := range st.stateMinute {
			if !present[id] {
				delete(st.stateMinute, id)
			}
		}
	}

	// Disk usage: the latest df wins for live diffs; replays use what they carry.
	df := r.DiskUsage
	if df == nil {
		df = st.df
	}
	if r.DiskUsage != nil {
		dfAt := clampTime(r.DiskUsage.CollectedAt, now)
		b.BuildCache = append(b.BuildCache, st.buildCacheSample(r.DiskUsage, dfAt, !replay))
		if !replay {
			st.df = r.DiskUsage
		}
	}

	// Images: inventory diffs. The first report only sets the baseline.
	images, used := imagesOf(r)
	if !replay {
		if st.imagesReady {
			b.ImageEvents = append(b.ImageEvents, st.diffImages(agentID, images, df, minute, now)...)
		}
		st.images = images
		st.imagesReady = true
	}

	// Inventory, once a minute.
	if !st.invMinute.Equal(minute) {
		b.Inventory = append(b.Inventory, buildInventory(agentID, minute, r, df, used))
		if !replay {
			st.invMinute = minute
		}
	}

	// Volumes: on every disk-usage poll, otherwise every five minutes.
	if r.DiskUsage != nil || (!replay && at.Sub(st.lastVolAt) >= 5*time.Minute) {
		volAt := at
		if r.DiskUsage != nil {
			volAt = clampTime(r.DiskUsage.CollectedAt, now)
		}
		mounts := volumeMounts(r.Containers)
		for _, v := range r.Volumes {
			users := mounts[v.Name]
			usedBy, _ := json.Marshal(users)
			b.Volumes = append(b.Volumes, VolumeSample{
				Time:       volAt,
				AgentID:    agentID,
				Name:       v.Name,
				Driver:     v.Driver,
				Mountpoint: v.Mountpoint,
				Size:       volumeSize(df, v),
				RefCount:   int64(len(users)),
				Unused:     len(users) == 0,
				UsedBy:     string(usedBy),
			})
		}
		if !replay {
			st.lastVolAt = at
		}
	}

	st.pruneRecent(now)
	return b
}

// buildCacheSample converts a df build-cache listing into totals and deltas.
// Deltas are only produced when diff is true and a baseline exists.
func (st *agentState) buildCacheSample(du *protocol.DiskUsageReport, at time.Time, diff bool) BuildCacheSample {
	s := BuildCacheSample{Time: at, AgentID: st.agentID}
	cur := make(map[string]bcRecord, len(du.BuildCache))
	var total, inUse int64
	for _, rec := range du.BuildCache {
		cur[rec.ID] = bcRecord{size: rec.Size, usage: rec.UsageCount, lastUsed: rec.LastUsedAt}
		total += rec.Size
		if rec.InUse {
			inUse += rec.Size
		}
		s.Records++
	}
	if len(du.BuildCache) == 0 {
		total = du.BuildCacheSize
	}
	s.TotalSize = total
	s.InUseSize = inUse
	s.ReclaimableSize = total - inUse
	if s.ReclaimableSize < 0 {
		s.ReclaimableSize = 0
	}

	if diff && st.bcReady {
		for id, rec := range cur {
			prev, ok := st.bc[id]
			if !ok {
				s.CreatedBytes += rec.size
				s.CreatedRecords++
				continue
			}
			if rec.usage > prev.usage || rec.lastUsed.After(prev.lastUsed) {
				s.ReusedBytes += rec.size
				s.ReusedRecords++
			}
		}
		for id, prev := range st.bc {
			if _, ok := cur[id]; !ok {
				s.RemovedBytes += prev.size
				s.RemovedRecords++
			}
		}
	}
	if diff {
		st.bc = cur
		st.bcReady = true
	}
	return s
}

// imagesOf returns the image set keyed by ID and the set of image IDs that a
// container or a container count references.
func imagesOf(r *protocol.AgentReport) (map[string]imageInfo, map[string]bool) {
	used := make(map[string]bool)
	for _, c := range r.Containers {
		if c.ImageID != "" {
			used[c.ImageID] = true
		}
	}
	images := make(map[string]imageInfo, len(r.Images))
	for _, img := range r.Images {
		if img.Containers > 0 {
			used[img.ID] = true
		}
		ref := ""
		if len(img.RepoTags) > 0 {
			ref = img.RepoTags[0]
		}
		images[img.ID] = imageInfo{size: img.Size, digested: len(img.RepoDigests) > 0, ref: ref}
	}
	return images, used
}

// seenRecently reports whether an event for (action, id) arrived within the
// recent window before now.
func (st *agentState) seenRecently(action, id string, now time.Time) bool {
	t, ok := st.recent[recentKey{action, id}]
	return ok && now.Sub(t) < recentWindow
}

func (st *agentState) pruneRecent(now time.Time) {
	for k, t := range st.recent {
		if now.Sub(t) >= recentWindow {
			delete(st.recent, k)
		}
	}
}

// diffImages returns built, pulled and removed images since the previous
// report. Images that an event already recorded are skipped.
func (st *agentState) diffImages(agentID string, cur map[string]imageInfo, df *protocol.DiskUsageReport, minute, now time.Time) []ImageEvent {
	var out []ImageEvent
	for id, info := range cur {
		if _, ok := st.images[id]; ok {
			continue
		}
		if st.seenRecently(ImageActionPulled, id, now) || st.seenRecently(ImageActionLoaded, id, now) {
			continue
		}
		action := ImageActionBuilt
		if info.digested {
			action = ImageActionPulled
		}
		out = append(out, ImageEvent{
			Time: minute, AgentID: agentID, ImageID: id, Action: action,
			Ref: info.ref, Size: info.size,
		})
	}
	for id, prev := range st.images {
		if _, ok := cur[id]; ok {
			continue
		}
		if st.seenRecently(ImageActionRemoved, id, now) {
			continue
		}
		size := prev.size
		if u, ok := uniqueImageSize(df, id); ok {
			size = u
		}
		out = append(out, ImageEvent{
			Time: minute, AgentID: agentID, ImageID: id, Action: ImageActionRemoved,
			Ref: prev.ref, Size: size,
		})
	}
	return out
}

// uniqueImageSize is the image's own bytes from the latest disk usage, which
// excludes layers it shares with other images.
func uniqueImageSize(df *protocol.DiskUsageReport, id string) (int64, bool) {
	if df == nil {
		return 0, false
	}
	for _, u := range df.Images {
		if u.ID == id {
			return u.Size, true
		}
	}
	return 0, false
}

type usedByRef struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	State string `json:"state"`
}

// volumeMounts maps volume name to the containers that mount it.
func volumeMounts(containers []protocol.Container) map[string][]usedByRef {
	out := make(map[string][]usedByRef)
	for _, c := range containers {
		for _, m := range c.Mounts {
			if m.Type != "volume" || m.Name == "" {
				continue
			}
			out[m.Name] = append(out[m.Name], usedByRef{ID: c.ID, Name: c.Name, State: c.State})
		}
	}
	return out
}

// volumeSize is the best known size: the df figure, else the volume's own
// usage data, else -1 (unknown).
func volumeSize(df *protocol.DiskUsageReport, v protocol.Volume) int64 {
	if df != nil {
		for _, d := range df.Volumes {
			if d.Name == v.Name && d.Size >= 0 {
				return d.Size
			}
		}
	}
	if v.UsageData != nil && v.UsageData.Size >= 0 {
		return v.UsageData.Size
	}
	return -1
}

func buildInventory(agentID string, minute time.Time, r *protocol.AgentReport, df *protocol.DiskUsageReport, used map[string]bool) InventorySample {
	inv := InventorySample{Time: minute, AgentID: agentID, NetworksCount: len(r.Networks)}
	inv.ContainersTotal = len(r.Containers)
	for _, c := range r.Containers {
		switch c.State {
		case "running":
			inv.ContainersRunning++
		case "paused":
			inv.ContainersPaused++
		case "restarting":
			inv.ContainersRestarting++
		default:
			inv.ContainersStopped++
		}
		if c.Health == "unhealthy" {
			inv.ContainersUnhealthy++
		}
	}

	for _, img := range r.Images {
		inv.ImagesCount++
		inv.ImagesSize += img.Size
		isDangling := len(img.RepoTags) == 0 || allNoneTags(img.RepoTags)
		if isDangling {
			inv.ImagesDanglingCount++
			inv.ImagesDanglingSize += img.Size
		}
		if !used[img.ID] {
			inv.ImagesUnusedCount++
			inv.ImagesUnusedSize += img.Size
		}
	}

	if df != nil {
		for _, u := range df.Images {
			inv.ImagesUniqueSize += u.Size
		}
		inv.DiskImages = df.ImagesSize
		inv.DiskContainers = df.ContainersSize
		inv.DiskVolumes = df.VolumesSize
		inv.DiskBuildCache = df.BuildCacheSize
		inv.DiskLayers = df.LayersSize
	}

	mounts := volumeMounts(r.Containers)
	inv.VolumesCount = len(r.Volumes)
	for _, v := range r.Volumes {
		if sz := volumeSize(df, v); sz >= 0 {
			inv.VolumesSize += sz
		}
		if len(mounts[v.Name]) == 0 {
			inv.VolumesUnusedCount++
		}
	}
	return inv
}

func allNoneTags(tags []string) bool {
	for _, t := range tags {
		if t != "<none>:<none>" {
			return false
		}
	}
	return true
}

// Event derives the batch for one container-runtime event: container lifecycle,
// image events and builder prunes. Events are not diffed against state, but
// they do mark image IDs so the next report does not record them twice.
func (d *Deriver) Event(agentID string, ev protocol.ContainerEvent, received time.Time) *Batch {
	b := &Batch{AgentID: agentID}
	st := d.state(agentID)
	st.mu.Lock()
	defer st.mu.Unlock()

	now := received.UTC()
	at := clampTime(ev.Timestamp, now)
	switch ev.Type {
	case "image":
		id := ev.ContainerID
		if id == "" {
			id = ev.Attributes["image"]
		}
		action := imageEventAction(ev.Action)
		if action == "" {
			break
		}
		if action == ImageActionPruned {
			id = "prune"
		}
		if id == "" {
			break
		}
		ref := ev.Attributes["name"]
		if ref == "" {
			ref = ev.ContainerName
		}
		row := ImageEvent{
			Time: at.Truncate(time.Minute), AgentID: agentID, ImageID: id, Action: action,
			Ref: ref, Reclaimed: parseInt64(ev.Attributes["reclaimed"]),
		}
		b.ImageEvents = append(b.ImageEvents, row)
		st.recent[recentKey{action, id}] = now
	case "builder":
		if ev.Action == "prune" {
			b.ImageEvents = append(b.ImageEvents, ImageEvent{
				Time: at.Truncate(time.Minute), AgentID: agentID, ImageID: "builder",
				Action: ImageActionBuildCachePruned, Reclaimed: parseInt64(ev.Attributes["reclaimed"]),
			})
		}
	case "", "container":
		if row, ok := containerEventRow(agentID, ev, at); ok {
			b.ContainerEvents = append(b.ContainerEvents, row)
		}
	}
	st.pruneRecent(now)
	return b
}

func imageEventAction(action string) string {
	switch action {
	case "pull":
		return ImageActionPulled
	case "load", "import":
		return ImageActionLoaded
	case "delete":
		return ImageActionRemoved
	case "prune":
		return ImageActionPruned
	}
	return ""
}

func containerEventRow(agentID string, ev protocol.ContainerEvent, at time.Time) (ContainerEventRow, bool) {
	row := ContainerEventRow{
		Time:          at.Truncate(time.Second),
		AgentID:       agentID,
		ContainerID:   ev.ContainerID,
		ContainerName: ev.ContainerName,
	}
	switch {
	case ev.Action == "die":
		row.Action = "die"
		row.ExitCode = int(parseInt64(ev.Attributes["exitCode"]))
	case ev.Action == "oom", ev.Action == "kill", ev.Action == "restart", ev.Action == "start":
		row.Action = ev.Action
	case strings.HasPrefix(ev.Action, "health_status"):
		row.Action = "health_status"
		row.Health = ev.Attributes["health_status"]
		if i := strings.Index(ev.Action, ": "); i >= 0 {
			row.Health = ev.Action[i+2:]
		}
	default:
		return ContainerEventRow{}, false
	}
	return row, true
}

func parseInt64(s string) int64 {
	v, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if err != nil {
		return 0
	}
	return v
}

// capBytes normalises a cgroup memory limit for storage.
//
// cgroup v2 reports an unlimited memory limit as math.MaxUint64 (v1 reports
// math.MaxInt64). The v2 value breaks SQLite writes outright: its driver refuses
// "uint64 values with high bit set", and because the batch is one INSERT, *one*
// such container discards the whole agent's history — which is the normal state
// of a container that was started without --memory. Stored as 0, meaning
// "no limit", which is also what the v1 path already produces for containers
// that are genuinely uncapped on some hosts.
func capBytes(v uint64) uint64 {
	if v > math.MaxInt64 {
		return 0
	}
	return v
}
