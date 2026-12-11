package logfanout

import "time"

// ring is a fixed-capacity FIFO of emitted lines. Pushing into a full ring
// overwrites the oldest line, so a hub's memory is bounded by its buffer size
// no matter how chatty its containers are.
type ring struct {
	buf  []Line
	head int // index of the oldest line
	n    int
}

func newRing(capacity int) *ring {
	if capacity < 1 {
		capacity = 1
	}
	return &ring{buf: make([]Line, capacity)}
}

func (r *ring) push(l Line) {
	if r.n < len(r.buf) {
		r.buf[(r.head+r.n)%len(r.buf)] = l
		r.n++
		return
	}
	r.buf[r.head] = l
	r.head = (r.head + 1) % len(r.buf)
}

// snapshot returns the buffered lines oldest first.
func (r *ring) snapshot() []Line {
	out := make([]Line, 0, r.n)
	for i := 0; i < r.n; i++ {
		out = append(out, r.buf[(r.head+i)%len(r.buf)])
	}
	return out
}

// replayLines selects what a new subscriber receives from the buffer: lines at
// or after since, and at most tail lines per container (the newest ones).
// Input is oldest first; output is oldest first.
func replayLines(all []Line, tail int, since time.Time) []Line {
	kept := make([]bool, len(all))
	perSource := make(map[string]int)
	for i := len(all) - 1; i >= 0; i-- {
		l := all[i]
		if !since.IsZero() && l.ts.Before(since) {
			continue
		}
		k := l.host + "\x00" + l.C
		if perSource[k] >= tail {
			continue
		}
		perSource[k]++
		kept[i] = true
	}
	out := make([]Line, 0, len(all))
	for i, l := range all {
		if kept[i] {
			out = append(out, l)
		}
	}
	return out
}
