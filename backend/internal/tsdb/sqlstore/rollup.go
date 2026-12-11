package sqlstore

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	"conman-backend/internal/tsdb"

	"gorm.io/gorm"
)

// advisoryKey is the PostgreSQL advisory lock taken by RunMaintenance so that
// only one replica rolls up and prunes at a time.
const advisoryKey int64 = 748392017

// rollupChunk bounds how much raw data one transaction recomputes. It is a
// whole number of hours, so chunk edges fall on both 5-minute and 1-hour
// bucket edges.
const rollupChunk = time.Hour

// RunMaintenance computes rollups from the raw tables and enforces retention.
// It is a no-op on a replica that does not hold the lock.
func (s *Store) RunMaintenance(ctx context.Context) error {
	release, ok, err := s.tryLock(ctx)
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}
	defer release()

	now := time.Now().UTC()
	var firstErr error
	keep := func(err error) {
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	for _, fam := range families {
		for _, src := range rollupSources {
			keep(s.rollup(ctx, fam, src, now))
		}
	}
	keep(s.retain(ctx, now))
	return firstErr
}

// tryLock takes the PostgreSQL advisory lock on a dedicated connection. SQLite
// is single-process, so it always succeeds.
func (s *Store) tryLock(ctx context.Context) (func(), bool, error) {
	if s.dialect != "postgres" {
		return func() {}, true, nil
	}
	sqlDB, err := s.db.DB()
	if err != nil {
		return nil, false, err
	}
	conn, err := sqlDB.Conn(ctx)
	if err != nil {
		return nil, false, err
	}
	var got bool
	if err := conn.QueryRowContext(ctx, "SELECT pg_try_advisory_lock($1)", advisoryKey).Scan(&got); err != nil {
		conn.Close()
		return nil, false, err
	}
	if !got {
		conn.Close()
		return nil, false, nil
	}
	return func() {
		_, _ = conn.ExecContext(context.Background(), "SELECT pg_advisory_unlock($1)", advisoryKey)
		conn.Close()
	}, true, nil
}

// floorTo truncates t to a multiple of d measured from the Unix epoch.
func floorTo(t time.Time, d time.Duration) time.Time {
	secs := int64(d / time.Second)
	return time.Unix((t.Unix()/secs)*secs, 0).UTC()
}

// rollup brings a rollup table up to date from the raw table. It recomputes
// whole chunks from the watermark to the last complete bucket, so re-running is
// safe.
func (s *Store) rollup(ctx context.Context, fam family, src tsdb.Source, now time.Time) error {
	target := rollupTable(fam.table, src)
	res := src.Resolution()
	end := floorTo(now, res)

	wm, err := s.watermark(ctx, target)
	if err != nil {
		return err
	}
	start := wm
	if start.IsZero() {
		start = floorTo(now.Add(-s.ret.Raw), res)
	}
	for cur := start; cur.Before(end); {
		next := cur.Add(rollupChunk)
		if next.After(end) {
			next = end
		}
		if err := s.rollupChunk(ctx, fam, src, target, cur, next); err != nil {
			return fmt.Errorf("tsdb: rollup %s: %w", target, err)
		}
		cur = next
	}
	return nil
}

func (s *Store) watermark(ctx context.Context, name string) (time.Time, error) {
	var row struct{ Watermark time.Time }
	err := s.db.WithContext(ctx).Raw("SELECT watermark AS watermark FROM tsdb_rollup_watermarks WHERE name = ?", name).Scan(&row).Error
	if err != nil {
		return time.Time{}, err
	}
	return row.Watermark.UTC(), nil
}

type rollAcc struct {
	keys    []string
	t       time.Time
	samples int64
	sum     []float64
	n       []int64
	min     []float64
	max     []float64
}

// rollupChunk recomputes the rollup rows for [from, to) across all agents.
func (s *Store) rollupChunk(ctx context.Context, fam family, src tsdb.Source, target string, from, to time.Time) error {
	res := src.Resolution()
	raw, err := s.fetchRange(ctx, fam, from, to)
	if err != nil {
		return err
	}

	m := len(fam.metrics)
	accs := make(map[string]*rollAcc)
	var order []string
	for _, r := range raw {
		bucket := floorTo(r.t, res)
		id := bucket.Format(time.RFC3339) + "|" + strings.Join(r.keys, "|")
		a := accs[id]
		if a == nil {
			a = &rollAcc{keys: r.keys, t: bucket, sum: make([]float64, m), n: make([]int64, m), min: make([]float64, m), max: make([]float64, m)}
			accs[id] = a
			order = append(order, id)
		}
		a.samples++
		for i := 0; i < m; i++ {
			v := r.avg[i]
			if v == nil {
				continue
			}
			if a.n[i] == 0 || *v < a.min[i] {
				a.min[i] = *v
			}
			if a.n[i] == 0 || *v > a.max[i] {
				a.max[i] = *v
			}
			a.sum[i] += *v
			a.n[i]++
		}
	}

	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("DELETE FROM "+target+" WHERE time >= ? AND time < ?", from, to).Error; err != nil {
			return err
		}
		cols := []string{"time"}
		cols = append(cols, fam.keys...)
		cols = append(cols, "samples")
		for _, mk := range fam.metrics {
			cols = append(cols, mk+"_avg", mk+"_min", mk+"_max")
		}
		placeholders := make([]string, len(cols))
		for i := range placeholders {
			placeholders[i] = "?"
		}
		insert := fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s)", target, strings.Join(cols, ", "), strings.Join(placeholders, ", "))
		for _, id := range order {
			a := accs[id]
			args := []any{a.t}
			for _, k := range a.keys {
				args = append(args, k)
			}
			args = append(args, a.samples)
			for i := 0; i < m; i++ {
				if a.n[i] == 0 {
					args = append(args, nil, nil, nil)
					continue
				}
				args = append(args, a.sum[i]/float64(a.n[i]), a.min[i], a.max[i])
			}
			if err := tx.Exec(insert, args...).Error; err != nil {
				return err
			}
		}
		return tx.Exec(`INSERT INTO tsdb_rollup_watermarks (name, watermark) VALUES (?, ?)
			ON CONFLICT (name) DO UPDATE SET watermark = excluded.watermark`, target, to).Error
	})
}

// fetchRange reads raw rows of a family for every agent in [from, to).
func (s *Store) fetchRange(ctx context.Context, fam family, from, to time.Time) ([]srow, error) {
	return s.fetchWindow(ctx, fam, tsdb.SourceRaw, "", "", tsdb.Range{From: from, To: to})
}

// retain deletes rows older than each table's retention tier.
func (s *Store) retain(ctx context.Context, now time.Time) error {
	type rule struct {
		table string
		keep  time.Duration
	}
	rules := []rule{
		{"container_metrics", s.ret.Raw},
		{"container_state_samples", s.ret.Raw},
		{"host_samples", s.ret.Raw},
		{"gpu_samples", s.ret.Raw},
		{"inventory_samples", s.ret.Raw},
		{"volume_samples", s.ret.FiveMinute},
		{"image_events", s.ret.Hourly},
		{"build_cache_samples", s.ret.Hourly},
		{"container_events", s.ret.Hourly},
	}
	for _, fam := range families {
		rules = append(rules,
			rule{rollupTable(fam.table, tsdb.Source5m), s.ret.FiveMinute},
			rule{rollupTable(fam.table, tsdb.Source1h), s.ret.Hourly},
		)
	}
	var firstErr error
	for _, r := range rules {
		if r.keep <= 0 {
			continue
		}
		cutoff := now.Add(-r.keep)
		if s.policyTables[r.table] {
			if err := s.dropChunks(ctx, r.table, cutoff); err == nil {
				continue
			} else {
				log.Printf("tsdb: drop_chunks %s failed, falling back to DELETE: %v", r.table, err)
			}
		}
		if err := s.db.WithContext(ctx).Exec("DELETE FROM "+r.table+" WHERE time < ?", cutoff).Error; err != nil && firstErr == nil {
			firstErr = fmt.Errorf("tsdb: retain %s: %w", r.table, err)
		}
	}
	return firstErr
}
