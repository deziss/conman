package events

import (
	"context"
	"testing"
	"time"

	"conman-backend/internal/models"
)

func receive(t *testing.T, sub *Subscription) models.RuntimeEvent {
	t.Helper()
	select {
	case ev, ok := <-sub.C:
		if !ok {
			t.Fatal("subscription closed unexpectedly")
		}
		return ev
	case <-time.After(3 * time.Second):
		t.Fatal("no event delivered")
	}
	return models.RuntimeEvent{}
}

func expectSilence(t *testing.T, sub *Subscription) {
	t.Helper()
	select {
	case ev := <-sub.C:
		t.Fatalf("unexpected event delivered: %+v", ev)
	case <-time.After(150 * time.Millisecond):
	}
}

// A stream started on a populated table must not replay history to new
// subscribers; it starts at the current high-water mark.
func TestStreamDeliversOnlyNewRowsAndRespectsFilter(t *testing.T) {
	db := eventsDB(t)
	if err := db.Create(&[]models.RuntimeEvent{ev("old", "start", t0)}).Error; err != nil {
		t.Fatal(err)
	}

	stream := NewStream(db, "sqlite", "")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go stream.Run(ctx)
	time.Sleep(20 * time.Millisecond) // let Run set its cursor

	mine := stream.Subscribe(func(e models.RuntimeEvent) bool { return e.ScopeKey == "compose/h1/shop" })
	other := stream.Subscribe(func(e models.RuntimeEvent) bool { return e.ScopeKey == "k8s/prod/x" })
	defer mine.Close()
	defer other.Close()

	store := NewStore(db, "sqlite", Options{FlushInterval: time.Hour, BatchSize: 1})
	store.SetNotifier(stream.Wake)
	sctx, scancel := context.WithCancel(context.Background())
	defer scancel()
	go store.Run(sctx)

	store.Enqueue(ev("new", "start", t0.Add(time.Second)))
	got := receive(t, mine)
	if got.ContainerID != "new" {
		t.Errorf("delivered %+v, want the new event only", got)
	}
	expectSilence(t, mine)
	expectSilence(t, other)
}

// Many wake-ups with no new rows must not re-deliver anything.
func TestStreamCursorPreventsDuplicates(t *testing.T) {
	db := eventsDB(t)
	stream := NewStream(db, "sqlite", "")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go stream.Run(ctx)
	time.Sleep(20 * time.Millisecond)

	sub := stream.Subscribe(nil)
	defer sub.Close()

	if err := db.Create(&[]models.RuntimeEvent{ev("a", "start", t0), ev("b", "start", t0)}).Error; err != nil {
		t.Fatal(err)
	}
	stream.Wake()
	receive(t, sub)
	receive(t, sub)
	for i := 0; i < 5; i++ {
		stream.Wake()
	}
	expectSilence(t, sub)
}

func TestStreamPollFallbackDeliversWithoutWake(t *testing.T) {
	db := eventsDB(t)
	stream := NewStream(db, "sqlite", "")
	stream.pollEvery = 20 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go stream.Run(ctx)
	time.Sleep(10 * time.Millisecond)

	sub := stream.Subscribe(nil)
	defer sub.Close()
	// Written directly, bypassing the store and its notifier.
	if err := db.Create(&[]models.RuntimeEvent{ev("p", "die", t0)}).Error; err != nil {
		t.Fatal(err)
	}
	if got := receive(t, sub); got.ContainerID != "p" {
		t.Errorf("poll delivered %+v", got)
	}
}

func TestSubscriptionCloseIsIdempotentAndStopsDelivery(t *testing.T) {
	stream := NewStream(eventsDB(t), "sqlite", "")
	sub := stream.Subscribe(nil)
	sub.Close()
	sub.Close() // must not panic
	if _, open := <-sub.C; open {
		t.Error("channel should be closed after Close")
	}
	// publish after close must not send on the closed channel.
	stream.publish(ev("x", "start", t0))
}

func TestSlowSubscriberDoesNotBlockOthers(t *testing.T) {
	stream := NewStream(eventsDB(t), "sqlite", "")
	slow := stream.Subscribe(nil) // never read
	fast := stream.Subscribe(nil)
	defer slow.Close()
	defer fast.Close()

	for i := 0; i < cap(slow.C)+10; i++ {
		stream.publish(ev("x", "start", t0))
		<-fast.C
	}
}
