package events

import (
	"context"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	"conman-backend/internal/models"

	"gorm.io/gorm"
)

// DefaultRetention is used when EVENTS_RETENTION is empty.
const DefaultRetention = 7 * 24 * time.Hour

// ParseRetention reads EVENTS_RETENTION. It accepts Go durations ("36h") plus a
// day suffix ("7d", "30d"). An empty string means DefaultRetention.
func ParseRetention(s string) (time.Duration, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return DefaultRetention, nil
	}
	if strings.HasSuffix(s, "d") {
		days, err := strconv.Atoi(strings.TrimSuffix(s, "d"))
		if err != nil || days <= 0 {
			return 0, fmt.Errorf("invalid EVENTS_RETENTION %q: want a positive number of days, e.g. 7d", s)
		}
		return time.Duration(days) * 24 * time.Hour, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, fmt.Errorf("invalid EVENTS_RETENTION %q: %w", s, err)
	}
	if d <= 0 {
		return 0, fmt.Errorf("invalid EVENTS_RETENTION %q: must be positive", s)
	}
	return d, nil
}

// Prune deletes events older than retention and reports how many rows went.
func Prune(db *gorm.DB, retention time.Duration, now time.Time) (int64, error) {
	res := db.Where("ts < ?", now.Add(-retention).UTC()).Delete(&models.RuntimeEvent{})
	return res.RowsAffected, res.Error
}

// RunRetention prunes once at start and then on every tick until ctx is done.
// It mirrors the metrics cleanup loop in cmd/server/main.go.
func RunRetention(ctx context.Context, db *gorm.DB, retention, every time.Duration) {
	prune := func() {
		n, err := Prune(db, retention, time.Now())
		if err != nil {
			log.Printf("runtime events retention error: %v", err)
		} else if n > 0 {
			log.Printf("Pruned %d runtime events older than %s", n, retention)
		}
	}
	prune()
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			prune()
		}
	}
}
