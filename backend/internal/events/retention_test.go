package events

import (
	"context"
	"testing"
	"time"
)

func TestRunRetentionPrunesOnStartAndStops(t *testing.T) {
	db := eventsDB(t)
	old := ev("old", "die", time.Now().Add(-48*time.Hour))
	if err := db.Create(&old).Error; err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { RunRetention(ctx, db, 24*time.Hour, time.Hour); close(done) }()

	waitFor(t, func() bool { return count(t, db) == 0 })
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("RunRetention did not stop on cancel")
	}
}
