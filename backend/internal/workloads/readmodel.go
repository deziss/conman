package workloads

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"conman-backend/internal/models"
	"conman-backend/pkg/protocol"

	"gorm.io/gorm"
)

// DefaultCacheTTL is how long a built view is reused. The Namespaces page polls
// and several tabs can open at once; rebuilding per request would decode every
// snapshot each time.
const DefaultCacheTTL = 3 * time.Second

// FleetSource yields the hosts the read model is built from.
//
// Two implementations exist. DBFleet reads the AgentSnapshot rows, which every
// backend instance shares. On SQLite (one instance) the API layer can supply an
// in-memory source instead. Tests use fakes.
type FleetSource interface {
	Fleet(ctx context.Context) (Fleet, error)
}

// EventSource yields stored runtime events for the health rollup.
type EventSource interface {
	// Facts returns events at or after since.
	Facts(ctx context.Context, since time.Time) ([]Fact, error)
	// LastEventByScope returns the newest event time per scope key.
	LastEventByScope(ctx context.Context) (map[string]time.Time, error)
}

// FuncFleet adapts a function to FleetSource.
type FuncFleet func(ctx context.Context) (Fleet, error)

// Fleet implements FleetSource.
func (f FuncFleet) Fleet(ctx context.Context) (Fleet, error) { return f(ctx) }

// View is one built read model plus the time it was built. AsOf is the
// freshness stamp: callers can compare it with the clock to see how stale the
// cached data is.
type View struct {
	Scopes []ScopeDetail
	AsOf   time.Time
}

// ReadModel builds and caches the scope view.
type ReadModel struct {
	fleet  FleetSource
	events EventSource
	ttl    time.Duration
	now    func() time.Time

	mu       sync.Mutex
	cached   *View
	cachedAt time.Time
}

// NewReadModel returns a ReadModel. ttl <= 0 uses DefaultCacheTTL.
func NewReadModel(fleet FleetSource, events EventSource, ttl time.Duration) *ReadModel {
	if ttl <= 0 {
		ttl = DefaultCacheTTL
	}
	return &ReadModel{fleet: fleet, events: events, ttl: ttl, now: time.Now}
}

// View returns the cached view if it is younger than the TTL, otherwise
// rebuilds it. Concurrent callers wait on one rebuild rather than each doing
// their own.
func (m *ReadModel) View(ctx context.Context) (View, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	now := m.now()
	if m.cached != nil && now.Sub(m.cachedAt) < m.ttl {
		return *m.cached, nil
	}

	fleet, err := m.fleet.Fleet(ctx)
	if err != nil {
		return View{}, err
	}
	facts, err := m.events.Facts(ctx, now.Add(-RestartWindow))
	if err != nil {
		return View{}, err
	}
	last, err := m.events.LastEventByScope(ctx)
	if err != nil {
		return View{}, err
	}
	v := View{Scopes: Build(fleet, facts, last, now), AsOf: now}
	m.cached = &v
	m.cachedAt = now
	return v, nil
}

// snapshotDoc is the subset of api.AgentState that the read model needs. The
// api package owns AgentState; workloads cannot import it, so the JSON tags are
// mirrored here and must stay in step with that struct.
type snapshotDoc struct {
	ID          string                  `json:"id"`
	Name        string                  `json:"name"`
	RuntimeType string                  `json:"runtime_type"`
	HostInfo    *protocol.HostInfo      `json:"host_info"`
	LastReport  time.Time               `json:"last_report"`
	Containers  []protocol.Container    `json:"containers"`
	Pods        []protocol.Pod          `json:"pods"`
	Services    []protocol.SwarmService `json:"services"`
	SwarmNodes  []protocol.SwarmNode    `json:"swarm_nodes"`
}

// DBFleet reads the latest AgentSnapshot per agent. It is correct on any number
// of backend instances because the table is the shared state.
type DBFleet struct {
	DB *gorm.DB
}

// Fleet implements FleetSource.
func (s DBFleet) Fleet(ctx context.Context) (Fleet, error) {
	var snaps []models.AgentSnapshot
	if err := s.DB.WithContext(ctx).Find(&snaps).Error; err != nil {
		return Fleet{}, err
	}
	fleet := Fleet{AsOf: time.Now()}
	for _, snap := range snaps {
		var doc snapshotDoc
		if err := json.Unmarshal(snap.ReportJSON, &doc); err != nil {
			continue
		}
		id := doc.ID
		if id == "" {
			id = snap.AgentID
		}
		name := doc.Name
		if name == "" && doc.HostInfo != nil {
			name = doc.HostInfo.Hostname
		}
		last := doc.LastReport
		if last.IsZero() {
			last = snap.Timestamp
		}
		runtime := doc.RuntimeType
		if runtime == "" && doc.HostInfo != nil {
			runtime = doc.HostInfo.RuntimeType
		}
		fleet.Hosts = append(fleet.Hosts, Host{
			ID:          id,
			Name:        name,
			RuntimeType: runtime,
			LastReport:  last,
			HostInfo:    doc.HostInfo,
			Containers:  doc.Containers,
			Pods:        doc.Pods,
			Services:    doc.Services,
			SwarmNodes:  doc.SwarmNodes,
		})
	}
	return fleet, nil
}

// DBEvents reads runtime_events. Any backend instance sees every instance's
// events.
type DBEvents struct {
	DB *gorm.DB
}

// Facts implements EventSource.
func (e DBEvents) Facts(ctx context.Context, since time.Time) ([]Fact, error) {
	var rows []models.RuntimeEvent
	err := e.DB.WithContext(ctx).Model(&models.RuntimeEvent{}).
		Select("agent_id", "container_id", "scope_key", "action", "source", "ts").
		Where("ts >= ?", since.UTC()).
		Find(&rows).Error
	if err != nil {
		return nil, err
	}
	out := make([]Fact, 0, len(rows))
	for _, r := range rows {
		out = append(out, Fact{
			AgentID:     r.AgentID,
			ContainerID: r.ContainerID,
			ScopeKey:    r.ScopeKey,
			Action:      r.Action,
			Source:      r.Source,
			TS:          r.TS,
		})
	}
	return out, nil
}

// LastEventByScope implements EventSource. MAX() over a text-stored timestamp
// comes back as a string on SQLite and as a time on PostgreSQL, so the row is
// scanned as text and parsed here.
func (e DBEvents) LastEventByScope(ctx context.Context) (map[string]time.Time, error) {
	type row struct {
		ScopeKey string
		Last     string
	}
	var rows []row
	err := e.DB.WithContext(ctx).Model(&models.RuntimeEvent{}).
		Select("scope_key AS scope_key, MAX(ts) AS last").
		Where("scope_key <> ''").
		Group("scope_key").
		Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	out := make(map[string]time.Time, len(rows))
	for _, r := range rows {
		if t, ok := parseDBTime(r.Last); ok {
			out[r.ScopeKey] = t
		}
	}
	return out, nil
}

func parseDBTime(s string) (time.Time, bool) {
	layouts := []string{
		time.RFC3339Nano,
		"2006-01-02 15:04:05.999999999-07:00",
		"2006-01-02 15:04:05.999999999+00:00",
		"2006-01-02 15:04:05.999999999",
	}
	for _, l := range layouts {
		if t, err := time.Parse(l, s); err == nil {
			return t.UTC(), true
		}
	}
	return time.Time{}, false
}
