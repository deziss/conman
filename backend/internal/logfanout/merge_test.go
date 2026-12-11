package logfanout

import (
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)

func ln(c, msg string) Line { return Line{C: c, M: msg, S: "stdout"} }

func msgs(lines []Line) []string {
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = l.M
	}
	return out
}

func eq(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// Two agents, one of them five seconds ahead. Agent B stamps lines with its own
// clock, so its raw times are real time + 5s. The hub adds the offset it
// measured for B (-5s) before queueing, and lines interleave in real order
// instead of arrival order.
func TestMergeOrdersAcrossSkewedClocks(t *testing.T) {
	m := newMerger(MergeWindow)
	offsetB := -5 * time.Second
	rawB := func(real time.Duration) time.Time { return t0.Add(real + 5*time.Second) }

	m.Add(ln("a", "a1"), t0.Add(1*time.Second))
	m.Add(ln("b", "b1"), rawB(2*time.Second).Add(offsetB))
	m.Add(ln("a", "a2"), t0.Add(3*time.Second))
	m.Add(ln("b", "b2"), rawB(4*time.Second).Add(offsetB))
	got := m.Flush(t0.Add(10 * time.Second))
	want := []string{"a1", "b1", "a2", "b2"}
	if !eq(msgs(got), want) {
		t.Fatalf("order = %v, want %v", msgs(got), want)
	}
	for _, l := range got {
		if l.Late {
			t.Errorf("%s flagged late", l.M)
		}
	}
}

// A line that is older than the watermark when it arrives is delivered once,
// flagged late, and does not reorder what was already released.
func TestMergeFlagsLateLines(t *testing.T) {
	m := newMerger(300 * time.Millisecond)
	m.Add(ln("a", "a1"), t0)
	m.Add(ln("a", "a2"), t0.Add(time.Second))
	first := m.Flush(t0.Add(2 * time.Second)) // releases a1, a2; watermark at 1.7s
	if !eq(msgs(first), []string{"a1", "a2"}) {
		t.Fatalf("first flush = %v", msgs(first))
	}
	m.Add(ln("b", "late"), t0.Add(1500*time.Millisecond)) // behind the watermark
	m.Add(ln("b", "fresh"), t0.Add(3*time.Second))
	second := m.Flush(t0.Add(3500 * time.Millisecond)) // watermark 3.2s
	if len(second) != 2 || second[0].M != "late" || !second[0].Late {
		t.Fatalf("second flush = %+v, want late line first", second)
	}
	if second[1].M != "fresh" || second[1].Late {
		t.Errorf("fresh line = %+v", second[1])
	}
}

// Lines inside the window are held until the watermark passes them.
func TestMergeHoldsLinesInsideWindow(t *testing.T) {
	m := newMerger(300 * time.Millisecond)
	m.Add(ln("a", "x"), t0)
	if got := m.Flush(t0.Add(200 * time.Millisecond)); len(got) != 0 {
		t.Fatalf("released inside window: %v", msgs(got))
	}
	if got := m.Flush(t0.Add(400 * time.Millisecond)); !eq(msgs(got), []string{"x"}) {
		t.Fatalf("not released after window: %v", msgs(got))
	}
}

// Equal timestamps keep arrival order.
func TestMergeTieBreaksByArrival(t *testing.T) {
	m := newMerger(MergeWindow)
	for _, s := range []string{"1", "2", "3"} {
		m.Add(ln("a", s), t0)
	}
	if got := m.Flush(t0.Add(time.Second)); !eq(msgs(got), []string{"1", "2", "3"}) {
		t.Fatalf("tie order = %v", msgs(got))
	}
}

func TestRingEvictsOldestAndKeepsOrder(t *testing.T) {
	r := newRing(3)
	for i := 0; i < 5; i++ {
		r.push(ln("a", string(rune('0'+i))))
	}
	if got := msgs(r.snapshot()); !eq(got, []string{"2", "3", "4"}) {
		t.Fatalf("snapshot = %v, want [2 3 4]", got)
	}
}

func TestReplayHonoursTailPerSourceAndSince(t *testing.T) {
	all := []Line{
		{C: "a", M: "a-old", host: "h", ts: t0},
		{C: "b", M: "b-old", host: "h", ts: t0},
		{C: "a", M: "a-1", host: "h", ts: t0.Add(time.Second)},
		{C: "a", M: "a-2", host: "h", ts: t0.Add(2 * time.Second)},
		{C: "b", M: "b-1", host: "h", ts: t0.Add(3 * time.Second)},
	}
	got := msgs(replayLines(all, 1, time.Time{}))
	if !eq(got, []string{"a-2", "b-1"}) {
		t.Fatalf("tail=1 replay = %v", got)
	}
	got = msgs(replayLines(all, 10, t0.Add(time.Second)))
	if !eq(got, []string{"a-1", "a-2", "b-1"}) {
		t.Fatalf("since replay = %v", got)
	}
}
