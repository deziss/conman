// Package events stores container runtime events for the Namespaces views and
// fans them out to live subscribers.
//
// Writes go through a buffered Store that flushes every second or every 200
// rows, whichever comes first, so a burst of container churn costs a handful of
// INSERT statements rather than one per event. The buffer is bounded: when it
// is full the event is dropped and counted, because the request path that
// reports the event must never block on the database.
package events

import (
	"context"
	"log"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"conman-backend/internal/models"

	"gorm.io/gorm"
)

// Defaults for the write buffer.
const (
	DefaultFlushInterval = time.Second
	DefaultBatchSize     = 200
	DefaultQueueSize     = 4096
	// insertChunk keeps one INSERT under SQLite's bound-variable limit.
	insertChunk = 100
	// NotifyChannel is the PostgreSQL LISTEN/NOTIFY channel. The payload is the
	// row id of each inserted event.
	NotifyChannel = "conman_runtime_events"
)

// Options tunes the write buffer. Zero values use the defaults.
type Options struct {
	FlushInterval time.Duration
	BatchSize     int
	QueueSize     int
}

// Store is the buffered writer for runtime events.
type Store struct {
	db       *gorm.DB
	postgres bool
	opts     Options
	in       chan models.RuntimeEvent
	dropped  atomic.Uint64
	notify   atomic.Pointer[func()]
	startMu  sync.Mutex
	started  bool
}

// NewStore builds a Store. driver is the configured DATABASE_DRIVER; only
// "postgres" enables pg_notify after each flush.
func NewStore(db *gorm.DB, driver string, opts Options) *Store {
	if opts.FlushInterval <= 0 {
		opts.FlushInterval = DefaultFlushInterval
	}
	if opts.BatchSize <= 0 {
		opts.BatchSize = DefaultBatchSize
	}
	if opts.QueueSize <= 0 {
		opts.QueueSize = DefaultQueueSize
	}
	return &Store{
		db:       db,
		postgres: driver == "postgres",
		opts:     opts,
		in:       make(chan models.RuntimeEvent, opts.QueueSize),
	}
}

// SetNotifier registers a function called after every successful flush. The
// live Stream uses it to wake its reader immediately instead of waiting for
// its poll interval.
func (s *Store) SetNotifier(fn func()) {
	s.notify.Store(&fn)
}

// Enqueue hands an event to the writer without blocking. It reports false
// when the buffer is full and the event was dropped.
func (s *Store) Enqueue(ev models.RuntimeEvent) bool {
	select {
	case s.in <- ev:
		return true
	default:
		s.dropped.Add(1)
		return false
	}
}

// Dropped reports how many events were discarded because the buffer was full.
func (s *Store) Dropped() uint64 {
	return s.dropped.Load()
}

// Run drains the buffer until ctx is cancelled, then flushes what is left.
// It is meant to be started once, in its own goroutine.
func (s *Store) Run(ctx context.Context) {
	ticker := time.NewTicker(s.opts.FlushInterval)
	defer ticker.Stop()
	batch := make([]models.RuntimeEvent, 0, s.opts.BatchSize)

	for {
		select {
		case ev := <-s.in:
			batch = append(batch, ev)
			if len(batch) >= s.opts.BatchSize {
				s.flush(batch)
				batch = batch[:0]
			}
		case <-ticker.C:
			if len(batch) > 0 {
				s.flush(batch)
				batch = batch[:0]
			}
		case <-ctx.Done():
			for {
				select {
				case ev := <-s.in:
					batch = append(batch, ev)
				default:
					if len(batch) > 0 {
						s.flush(batch)
					}
					return
				}
			}
		}
	}
}

// Flush writes the batch now. It is exported for tests and shutdown paths; Run
// calls it on its own schedule.
func (s *Store) Flush(batch []models.RuntimeEvent) error {
	return s.write(batch)
}

func (s *Store) flush(batch []models.RuntimeEvent) {
	if err := s.write(batch); err != nil {
		// Keep the agent side's view intact: losing history is logged, never
		// retried forever, so a database outage cannot grow memory unbounded.
		log.Printf("runtime events: flush of %d events failed: %v", len(batch), err)
	}
}

func (s *Store) write(batch []models.RuntimeEvent) error {
	if len(batch) == 0 {
		return nil
	}
	rows := make([]models.RuntimeEvent, len(batch))
	copy(rows, batch)
	if err := s.db.CreateInBatches(&rows, insertChunk).Error; err != nil {
		return err
	}
	if s.postgres {
		s.notifyIDs(rows)
	}
	if fn := s.notify.Load(); fn != nil {
		(*fn)()
	}
	return nil
}

// notifyIDs emits one pg_notify per inserted row. The ids are integers from
// the database, formatted with strconv, so no statement parameters are needed.
func (s *Store) notifyIDs(rows []models.RuntimeEvent) {
	var b strings.Builder
	b.WriteString("SELECT pg_notify('" + NotifyChannel + "', x::text) FROM (VALUES ")
	first := true
	for _, r := range rows {
		if r.ID == 0 {
			continue
		}
		if !first {
			b.WriteString(",")
		}
		first = false
		b.WriteString("(" + strconv.FormatUint(uint64(r.ID), 10) + ")")
	}
	if first {
		return
	}
	b.WriteString(") AS t(x)")
	if err := s.db.Exec(b.String()).Error; err != nil {
		log.Printf("runtime events: pg_notify failed: %v", err)
	}
}

// Filter selects stored events for Query. Zero fields do not filter.
type Filter struct {
	ScopeKey    string
	AgentID     string
	ContainerID string
	Pod         string
	Container   string
	Action      string
	Since       time.Time
	Limit       int
}

// MaxQueryLimit caps Query results.
const MaxQueryLimit = 1000

// Query returns events newest first.
func Query(db *gorm.DB, f Filter) ([]models.RuntimeEvent, error) {
	limit := f.Limit
	if limit <= 0 {
		limit = 200
	}
	if limit > MaxQueryLimit {
		limit = MaxQueryLimit
	}
	q := db.Model(&models.RuntimeEvent{})
	if f.ScopeKey != "" {
		q = q.Where("scope_key = ?", f.ScopeKey)
	}
	if f.AgentID != "" {
		q = q.Where("agent_id = ?", f.AgentID)
	}
	if f.ContainerID != "" {
		q = q.Where("container_id = ?", f.ContainerID)
	}
	if f.Pod != "" {
		q = q.Where("pod = ?", f.Pod)
	}
	if f.Container != "" {
		q = q.Where("(container_name = ? OR container_id = ?)", f.Container, f.Container)
	}
	if f.Action != "" {
		q = q.Where("action = ?", f.Action)
	}
	if !f.Since.IsZero() {
		q = q.Where("ts >= ?", f.Since.UTC())
	}
	var out []models.RuntimeEvent
	err := q.Order("ts DESC, id DESC").Limit(limit).Find(&out).Error
	return out, err
}
