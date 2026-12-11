package events

import (
	"context"
	"log"
	"sync"
	"time"

	"conman-backend/internal/models"

	"github.com/jackc/pgx/v5"
	"gorm.io/gorm"
)

// Stream delivers newly stored runtime events to live subscribers.
//
// The database is the source of truth and the stream only reads it. A wake-up
// (from the local Store after a flush, from a PostgreSQL NOTIFY, or from the
// poll ticker) makes Run load every row with id above its cursor and publish
// it. Because every instance reads the same table, a subscriber connected to
// instance A sees events written by instance B, and a missed NOTIFY is repaired
// by the poll.
//
// Ordering: rows are published in id order. Two instances committing in
// interleaved order can make a lower id appear after a higher one; the stream
// does not reorder, and the poll cursor does not revisit below its high-water
// mark. Events are for observation, not accounting.
type Stream struct {
	db        *gorm.DB
	postgres  bool
	dsn       string
	pollEvery time.Duration

	mu     sync.Mutex
	subs   map[*Subscription]struct{}
	wake   chan struct{}
	cursor uint
}

// Subscription is one live consumer. Events that would block the reader are
// dropped for that subscriber, so one slow browser cannot stall the stream.
type Subscription struct {
	C      chan models.RuntimeEvent
	filter func(models.RuntimeEvent) bool
	stream *Stream
	once   sync.Once
}

// NewStream builds a Stream. dsn is only used on PostgreSQL for LISTEN.
func NewStream(db *gorm.DB, driver, dsn string) *Stream {
	return &Stream{
		db:        db,
		postgres:  driver == "postgres",
		dsn:       dsn,
		pollEvery: 2 * time.Second,
		subs:      make(map[*Subscription]struct{}),
		wake:      make(chan struct{}, 1),
	}
}

// Wake asks Run to read new rows now. It never blocks.
func (s *Stream) Wake() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// Subscribe registers a consumer. filter may be nil to receive everything.
func (s *Stream) Subscribe(filter func(models.RuntimeEvent) bool) *Subscription {
	sub := &Subscription{C: make(chan models.RuntimeEvent, 256), filter: filter, stream: s}
	s.mu.Lock()
	s.subs[sub] = struct{}{}
	s.mu.Unlock()
	return sub
}

// Close removes the subscription and closes C. It is safe to call twice.
func (sub *Subscription) Close() {
	sub.once.Do(func() {
		sub.stream.mu.Lock()
		delete(sub.stream.subs, sub)
		sub.stream.mu.Unlock()
		close(sub.C)
	})
}

// Run starts the reader. It sets its cursor to the current high-water mark so
// subscribers only see events stored after it started. Run blocks until ctx is
// cancelled.
func (s *Stream) Run(ctx context.Context) {
	var max uint
	if err := s.db.Model(&models.RuntimeEvent{}).Select("COALESCE(MAX(id), 0)").Scan(&max).Error; err != nil {
		log.Printf("runtime events stream: reading cursor failed: %v", err)
	}
	s.cursor = max

	if s.postgres {
		go s.listen(ctx)
	}

	ticker := time.NewTicker(s.pollEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
			s.drain()
		case <-ticker.C:
			s.drain()
		}
	}
}

// drain loads and publishes every row above the cursor, in pages.
func (s *Stream) drain() {
	for {
		var page []models.RuntimeEvent
		err := s.db.Where("id > ?", s.cursor).Order("id ASC").Limit(500).Find(&page).Error
		if err != nil {
			log.Printf("runtime events stream: read failed: %v", err)
			return
		}
		for _, ev := range page {
			s.publish(ev)
			s.cursor = ev.ID
		}
		if len(page) < 500 {
			return
		}
	}
}

func (s *Stream) publish(ev models.RuntimeEvent) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for sub := range s.subs {
		if sub.filter != nil && !sub.filter(ev) {
			continue
		}
		select {
		case sub.C <- ev:
		default:
			// Slow consumer: drop rather than stall every other subscriber.
		}
	}
}

// listen keeps a dedicated PostgreSQL connection on LISTEN and wakes the
// reader on every notification. The connection is not from the GORM pool
// because LISTEN needs a session that stays put. It reconnects with a short
// backoff; while it is down the poll ticker still delivers events.
func (s *Stream) listen(ctx context.Context) {
	for {
		if ctx.Err() != nil {
			return
		}
		if err := s.listenOnce(ctx); err != nil && ctx.Err() == nil {
			log.Printf("runtime events LISTEN lost, retrying: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}
	}
}

func (s *Stream) listenOnce(ctx context.Context) error {
	conn, err := pgx.Connect(ctx, s.dsn)
	if err != nil {
		return err
	}
	defer conn.Close(context.Background())
	if _, err := conn.Exec(ctx, "LISTEN "+NotifyChannel); err != nil {
		return err
	}
	for {
		if _, err := conn.WaitForNotification(ctx); err != nil {
			return err
		}
		s.Wake()
	}
}
