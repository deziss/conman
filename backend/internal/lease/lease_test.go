package lease

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"conman-backend/internal/models"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func leaseDB(t *testing.T) *gorm.DB {
	t.Helper()
	// Expected conflicts (a lost insert race) are normal control flow here, so
	// GORM's error log would only be noise.
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&models.ControllerLease{}); err != nil {
		t.Fatal(err)
	}
	return db
}

// clock is a controllable time source for expiry tests.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func newLease(t *testing.T) (*Lease, *clock) {
	t.Helper()
	clk := &clock{t: time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)}
	l := New(leaseDB(t))
	l.Now = clk.now
	return l, clk
}

func TestAcquireFreeLeaseStartsAtTokenOne(t *testing.T) {
	l, _ := newLease(t)
	token, ok, err := l.Acquire("replicas", "backend-a", time.Minute)
	if err != nil || !ok || token != 1 {
		t.Fatalf("Acquire = (%d, %v, %v), want (1, true, nil)", token, ok, err)
	}
}

func TestSecondHolderCannotTakeLiveLease(t *testing.T) {
	l, _ := newLease(t)
	if _, ok, _ := l.Acquire("replicas", "backend-a", time.Minute); !ok {
		t.Fatal("first holder should acquire")
	}
	token, ok, err := l.Acquire("replicas", "backend-b", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if ok {
		t.Fatal("second holder must not take a live lease")
	}
	if token != 1 {
		t.Errorf("token reported to loser = %d, want current holder's 1", token)
	}
	holder, _, live, _ := l.Holder("replicas")
	if holder != "backend-a" || !live {
		t.Errorf("holder = %q live=%v, want backend-a live", holder, live)
	}
}

func TestRenewByOwnerKeepsToken(t *testing.T) {
	l, clk := newLease(t)
	l.Acquire("replicas", "backend-a", time.Minute)
	clk.advance(30 * time.Second)
	token, ok, err := l.Acquire("replicas", "backend-a", time.Minute)
	if err != nil || !ok || token != 1 {
		t.Fatalf("renewal = (%d, %v, %v), want (1, true, nil)", token, ok, err)
	}
	// Renewal moved the expiry: the lease is still live 45s after the first grant.
	clk.advance(45 * time.Second)
	if _, ok, _ := l.Acquire("replicas", "backend-b", time.Minute); ok {
		t.Error("renewed lease was taken over too early")
	}
}

func TestExpiredLeaseTakeoverIncrementsFencingToken(t *testing.T) {
	l, clk := newLease(t)
	l.Acquire("replicas", "backend-a", time.Minute)
	clk.advance(2 * time.Minute)

	token, ok, err := l.Acquire("replicas", "backend-b", time.Minute)
	if err != nil || !ok || token != 2 {
		t.Fatalf("takeover = (%d, %v, %v), want (2, true, nil)", token, ok, err)
	}
	// The former holder can no longer renew under its old token.
	if err := l.Renew("replicas", "backend-a", 1, time.Minute); !errors.Is(err, ErrNotHeld) {
		t.Errorf("stale renew err = %v, want ErrNotHeld", err)
	}
}

func TestRenewRequiresCurrentTokenAndLiveLease(t *testing.T) {
	l, clk := newLease(t)
	token, _, _ := l.Acquire("replicas", "backend-a", time.Minute)
	if err := l.Renew("replicas", "backend-a", token, time.Minute); err != nil {
		t.Fatalf("live renew failed: %v", err)
	}
	if err := l.Renew("replicas", "backend-b", token, time.Minute); !errors.Is(err, ErrNotHeld) {
		t.Errorf("renew by non-holder err = %v, want ErrNotHeld", err)
	}
	clk.advance(5 * time.Minute)
	if err := l.Renew("replicas", "backend-a", token, time.Minute); !errors.Is(err, ErrNotHeld) {
		t.Errorf("renew after expiry err = %v, want ErrNotHeld", err)
	}
}

func TestReleaseLetsNextHolderTakeOverImmediately(t *testing.T) {
	l, _ := newLease(t)
	token, _, _ := l.Acquire("replicas", "backend-a", time.Hour)
	if err := l.Release("replicas", "backend-a", token); err != nil {
		t.Fatal(err)
	}
	next, ok, err := l.Acquire("replicas", "backend-b", time.Hour)
	if err != nil || !ok || next != token+1 {
		t.Fatalf("after release = (%d, %v, %v), want (%d, true, nil)", next, ok, err, token+1)
	}
}

func TestReleaseWithWrongTokenChangesNothing(t *testing.T) {
	l, _ := newLease(t)
	token, _, _ := l.Acquire("replicas", "backend-a", time.Hour)
	if err := l.Release("replicas", "backend-a", token+7); !errors.Is(err, ErrNotHeld) {
		t.Fatalf("release with wrong token err = %v, want ErrNotHeld", err)
	}
	if _, ok, _ := l.Acquire("replicas", "backend-b", time.Hour); ok {
		t.Error("a bad release must not free the lease")
	}
}

func TestHolderOfUnknownLease(t *testing.T) {
	l, _ := newLease(t)
	holder, token, live, err := l.Holder("never-taken")
	if err != nil || holder != "" || token != 0 || live {
		t.Errorf("Holder = (%q, %d, %v, %v), want empty", holder, token, live, err)
	}
}

// Two holders racing for a free lease on a file-backed database: exactly one
// must win in every round, and neither may fail with a lock error (the busy
// timeout in the DSN is what the production SQLite file relies on as well).
//
// The pragma is written in the pure-Go driver's syntax. The mattn-style
// "?_busy_timeout=10000" is parsed without error and then ignored, which would
// silently drop this test to the driver's 5s default instead of failing loudly.
func TestContentionExactlyOneWinner(t *testing.T) {
	dsn := "file:" + t.TempDir() + "/lease.db?_pragma=busy_timeout(10000)"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	// SQLite holds the file open for the life of the pool. Linux happily unlinks
	// an open file so t.TempDir's cleanup passes either way; Windows refuses,
	// so the pool must be closed before the temp dir is removed.
	if sqlDB, poolErr := db.DB(); poolErr == nil {
		t.Cleanup(func() {
			if err := sqlDB.Close(); err != nil {
				t.Errorf("close pool: %v", err)
			}
		})
	}
	if err := db.AutoMigrate(&models.ControllerLease{}); err != nil {
		t.Fatal(err)
	}
	l := New(db)

	for round := 0; round < 20; round++ {
		name := fmt.Sprintf("race-%d", round)
		var wg sync.WaitGroup
		var mu sync.Mutex
		wins := map[string]int{}
		var errs []error
		for _, who := range []string{"backend-a", "backend-b"} {
			wg.Add(1)
			go func(who string) {
				defer wg.Done()
				_, ok, err := l.Acquire(name, who, time.Hour)
				mu.Lock()
				defer mu.Unlock()
				if err != nil {
					errs = append(errs, err)
				}
				if ok {
					wins[who]++
				}
			}(who)
		}
		wg.Wait()
		if len(errs) > 0 {
			t.Fatalf("round %d: unexpected errors: %v", round, errs)
		}
		if len(wins) != 1 {
			t.Fatalf("round %d: winners = %v, want exactly one", round, wins)
		}
	}
}

// A claim's token is read by a second statement. If another instance took the
// lease over in between, the caller must not get ok=true with that token.
func TestClaimedRejectsTokenOfAnotherHolder(t *testing.T) {
	l, _ := newLease(t)
	if _, ok, err := l.Acquire("ctl", "b", time.Minute); err != nil || !ok {
		t.Fatalf("b acquire: ok=%v err=%v", ok, err)
	}
	token, ok, err := l.claimed("ctl", "a")
	if err != nil {
		t.Fatal(err)
	}
	if ok {
		t.Fatalf("claimed reported ok for a while b holds the lease (token %d)", token)
	}
	if _, ok, _ := l.claimed("ctl", "b"); !ok {
		t.Fatal("claimed should report ok for the real holder")
	}
}
