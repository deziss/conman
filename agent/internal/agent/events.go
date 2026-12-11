package agent

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"log"
	"net/http"
	"strconv"
	"sync"
	"time"

	"conman-agent/pkg/protocol"
)

const (
	// eventRingCapacity bounds the in-agent event history. Scrape and hybrid
	// servers poll it with GET /api/events?after_seq=N, so this is how far back
	// a poller can fall behind before it misses events.
	eventRingCapacity = 2000
	// eventQueueCapacity bounds the push queue. A full queue drops the newest
	// event with a log line rather than blocking the event watcher.
	eventQueueCapacity = 512
	// eventPushAttempts is how many times one event is sent before it is dropped
	// from the push path. It stays in the ring for pollers either way.
	eventPushAttempts = 3
)

// eventRing is a fixed-size history of runtime events with a monotonic sequence
// number. Seq starts at 1 and never repeats for the life of the process, so a
// poller can ask for "everything after N" and detect gaps.
type eventRing struct {
	mu    sync.Mutex
	buf   []protocol.ContainerEvent
	start int    // index of the oldest entry
	count int    // number of valid entries
	last  uint64 // highest sequence number assigned
}

func newEventRing(capacity int) *eventRing {
	if capacity <= 0 {
		capacity = eventRingCapacity
	}
	return &eventRing{buf: make([]protocol.ContainerEvent, capacity)}
}

// Add stores the event, assigns it the next sequence number and returns it.
func (r *eventRing) Add(ev protocol.ContainerEvent) protocol.ContainerEvent {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.last++
	ev.Seq = r.last

	idx := (r.start + r.count) % len(r.buf)
	if r.count == len(r.buf) {
		// Full: overwrite the oldest entry.
		r.buf[r.start] = ev
		r.start = (r.start + 1) % len(r.buf)
	} else {
		r.buf[idx] = ev
		r.count++
	}
	return ev
}

// After returns the events with Seq greater than seq, oldest first, and the
// highest sequence number assigned so far. The result is never nil.
func (r *eventRing) After(seq uint64) ([]protocol.ContainerEvent, uint64) {
	r.mu.Lock()
	defer r.mu.Unlock()

	out := make([]protocol.ContainerEvent, 0)
	for i := 0; i < r.count; i++ {
		ev := r.buf[(r.start+i)%len(r.buf)]
		if ev.Seq > seq {
			out = append(out, ev)
		}
	}
	return out, r.last
}

// handleEvents serves GET /api/events?after_seq=N with the events newer than N
// and last_seq, the cursor the poller should send next time.
func (a *Agent) handleEvents(w http.ResponseWriter, r *http.Request) {
	var after uint64
	if raw := r.URL.Query().Get("after_seq"); raw != "" {
		v, err := strconv.ParseUint(raw, 10, 64)
		if err != nil {
			http.Error(w, "after_seq must be a non-negative integer", http.StatusBadRequest)
			return
		}
		after = v
	}

	events, last := a.events.After(after)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"events":   events,
		"last_seq": last,
		"boot_id":  a.bootID,
	})
}

// enqueuePush hands an event to the push loop without blocking the watcher.
func (a *Agent) enqueuePush(ev protocol.ContainerEvent) {
	select {
	case a.pushQueue <- ev:
	default:
		log.Printf("Event push queue full (%d): dropping %s event for %s", eventQueueCapacity, ev.Action, ev.ContainerName)
	}
}

// runEventPusher drains the push queue, retrying each event with backoff. It
// replaces the fire-and-forget goroutine per event, which lost events on any
// transient server error and could pile up without bound.
func (a *Agent) runEventPusher(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-a.stopCh:
			return
		case ev := <-a.pushQueue:
			a.pushEventWithRetry(ctx, ev)
		}
	}
}

func (a *Agent) pushEventWithRetry(ctx context.Context, ev protocol.ContainerEvent) {
	var err error
	for attempt := 0; attempt < eventPushAttempts; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return
			case <-a.stopCh:
				return
			case <-time.After(backoffDuration(attempt)):
			}
		}
		if err = a.pushEvent(ctx, ev); err == nil {
			return
		}
	}
	log.Printf("Dropping event %s for %s after %d attempts: %v", ev.Action, ev.ContainerName, eventPushAttempts, err)
}

// newBootID returns a random identifier for this agent process.
func newBootID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		// Fall back to the start time; it still changes on every restart.
		return strconv.FormatInt(time.Now().UnixNano(), 36)
	}
	return hex.EncodeToString(b[:])
}

// withBootID returns a copy of attrs with boot_id set. The copy keeps the
// runtime's map from being mutated while it may still be shared.
func withBootID(attrs map[string]string, bootID string) map[string]string {
	out := make(map[string]string, len(attrs)+1)
	for k, v := range attrs {
		out[k] = v
	}
	out["boot_id"] = bootID
	return out
}
