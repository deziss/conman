package logfanout

import (
	"container/heap"
	"time"
)

// MergeWindow is how long the merger holds a line so that lines from other
// agents, delivered a little late, still interleave in timestamp order.
const MergeWindow = 300 * time.Millisecond

// maxPending bounds the merger's queue. Past it the oldest lines are released
// early, which can make later arrivals late, but memory stays bounded.
const maxPending = 20000

type pendingLine struct {
	ts   time.Time // corrected (server-clock) timestamp used for ordering
	seq  uint64    // arrival order, the tie breaker
	line Line
}

type pendingHeap []pendingLine

func (h pendingHeap) Len() int { return len(h) }
func (h pendingHeap) Less(i, j int) bool {
	if h[i].ts.Equal(h[j].ts) {
		return h[i].seq < h[j].seq
	}
	return h[i].ts.Before(h[j].ts)
}
func (h pendingHeap) Swap(i, j int)       { h[i], h[j] = h[j], h[i] }
func (h *pendingHeap) Push(x interface{}) { *h = append(*h, x.(pendingLine)) }
func (h *pendingHeap) Pop() interface{} {
	old := *h
	n := len(old)
	x := old[n-1]
	*h = old[:n-1]
	return x
}

// merger is a k-way merge by timestamp with a watermark. Lines are queued by
// their corrected timestamp; Flush releases every line older than now minus the
// window, in timestamp order. A line that arrives after its slot has been
// released is still delivered, flagged Late, rather than dropped or reordered
// silently.
type merger struct {
	window  time.Duration
	pending pendingHeap
	seq     uint64
	cutoff  time.Time // lines with ts before cutoff are late
	late    []Line
}

func newMerger(window time.Duration) *merger {
	if window <= 0 {
		window = MergeWindow
	}
	return &merger{window: window}
}

// Add queues one line. ts is the line's timestamp on the server clock, that is
// the agent timestamp plus the agent's estimated offset.
func (m *merger) Add(l Line, ts time.Time) {
	if !m.cutoff.IsZero() && ts.Before(m.cutoff) {
		l.Late = true
		m.late = append(m.late, l)
		return
	}
	heap.Push(&m.pending, pendingLine{ts: ts, seq: m.seq, line: l})
	m.seq++
}

// Flush returns the lines that are ready at now: late lines first (they are
// already out of order), then everything at or before the watermark in order.
func (m *merger) Flush(now time.Time) []Line {
	out := m.late
	m.late = nil

	cut := now.Add(-m.window)
	if cut.After(m.cutoff) {
		m.cutoff = cut
	}
	for len(m.pending) > 0 && !m.pending[0].ts.After(m.cutoff) {
		out = append(out, heap.Pop(&m.pending).(pendingLine).line)
	}
	for len(m.pending) > maxPending {
		p := heap.Pop(&m.pending).(pendingLine)
		if p.ts.After(m.cutoff) {
			m.cutoff = p.ts
		}
		out = append(out, p.line)
	}
	return out
}

// Pending reports how many lines are waiting for the watermark.
func (m *merger) Pending() int { return len(m.pending) }
