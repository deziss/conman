package agent

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"conman-agent/pkg/protocol"
)

func TestEventRingSequencesAndWraps(t *testing.T) {
	r := newEventRing(3)
	for i := 0; i < 5; i++ {
		ev := r.Add(protocol.ContainerEvent{ContainerID: "c", Action: "start"})
		if ev.Seq != uint64(i+1) {
			t.Fatalf("event %d got seq %d, want %d", i, ev.Seq, i+1)
		}
	}
	// Capacity 3 keeps seq 3..5. Asking after 0 returns only those, oldest first.
	got, last := r.After(0)
	if last != 5 {
		t.Fatalf("last = %d, want 5", last)
	}
	if len(got) != 3 || got[0].Seq != 3 || got[2].Seq != 5 {
		t.Fatalf("after(0) = %+v, want seq 3,4,5", seqs(got))
	}
	got, _ = r.After(4)
	if len(got) != 1 || got[0].Seq != 5 {
		t.Fatalf("after(4) = %v, want [5]", seqs(got))
	}
	got, last = r.After(5)
	if got == nil || len(got) != 0 || last != 5 {
		t.Fatalf("after(5) = %v last=%d, want empty non-nil and last 5", got, last)
	}
}

func seqs(evs []protocol.ContainerEvent) []uint64 {
	out := make([]uint64, 0, len(evs))
	for _, e := range evs {
		out = append(out, e.Seq)
	}
	return out
}

func TestHandleEventsParsesCursorAndReturnsBootID(t *testing.T) {
	a := &Agent{events: newEventRing(10), bootID: "boot-abc"}
	a.events.Add(protocol.ContainerEvent{Action: "start"})
	a.events.Add(protocol.ContainerEvent{Action: "die"})

	rec := httptest.NewRecorder()
	a.handleEvents(rec, httptest.NewRequest(http.MethodGet, "/api/events?after_seq=1", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	var body struct {
		Events  []protocol.ContainerEvent `json:"events"`
		LastSeq uint64                    `json:"last_seq"`
		BootID  string                    `json:"boot_id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(body.Events) != 1 || body.Events[0].Action != "die" || body.LastSeq != 2 || body.BootID != "boot-abc" {
		t.Fatalf("body = %+v", body)
	}

	rec = httptest.NewRecorder()
	a.handleEvents(rec, httptest.NewRequest(http.MethodGet, "/api/events?after_seq=-1", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad after_seq status = %d, want 400", rec.Code)
	}
}

func TestWithBootIDStampsWithoutMutatingInput(t *testing.T) {
	in := map[string]string{"exit_code": "0"}
	out := withBootID(in, "boot-xyz")
	if out["boot_id"] != "boot-xyz" || out["exit_code"] != "0" {
		t.Fatalf("out = %v", out)
	}
	if _, ok := in["boot_id"]; ok {
		t.Fatal("input map was mutated")
	}
	if withBootID(nil, "b")["boot_id"] != "b" {
		t.Fatal("nil attrs not handled")
	}
}

func TestEnqueuePushDropsWhenFull(t *testing.T) {
	a := &Agent{pushQueue: make(chan protocol.ContainerEvent, 1)}
	a.enqueuePush(protocol.ContainerEvent{Action: "a"})
	done := make(chan struct{})
	go func() {
		a.enqueuePush(protocol.ContainerEvent{Action: "b"}) // must not block
		close(done)
	}()
	<-done
	if len(a.pushQueue) != 1 {
		t.Fatalf("queue len = %d, want 1", len(a.pushQueue))
	}
}
