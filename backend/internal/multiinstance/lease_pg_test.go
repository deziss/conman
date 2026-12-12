package multiinstance

import (
	"errors"
	"fmt"
	"math/rand"
	"sync"
	"testing"
	"time"

	"conman-backend/internal/lease"
)

// Two instances hold separate connection pools to the same controller_leases
// table. Every case below runs the real conditional UPDATE/INSERT statements
// on PostgreSQL.

func TestPGLeaseContentionExactlyOneWinner(t *testing.T) {
	schema := newPGSchema(t)
	la := lease.New(openPGInstance(t, schema))
	lb := lease.New(openPGInstance(t, schema))

	for round := 0; round < 20; round++ {
		name := fmt.Sprintf("race-%d", round)
		type result struct {
			holder string
			token  int64
			ok     bool
			err    error
		}
		var wg sync.WaitGroup
		out := make([]result, 2)
		for i, pair := range []struct {
			l      *lease.Lease
			holder string
		}{{la, "instance-a"}, {lb, "instance-b"}} {
			wg.Add(1)
			go func(i int, l *lease.Lease, holder string) {
				defer wg.Done()
				tok, ok, err := l.Acquire(name, holder, time.Hour)
				out[i] = result{holder, tok, ok, err}
			}(i, pair.l, pair.holder)
		}
		wg.Wait()

		winners := 0
		var winner result
		for _, r := range out {
			if r.err != nil {
				t.Fatalf("round %d: Acquire(%s) error: %v", round, r.holder, r.err)
			}
			if r.ok {
				winners++
				winner = r
			}
		}
		if winners != 1 {
			t.Fatalf("round %d: %d winners, want exactly one: %+v", round, winners, out)
		}
		for _, r := range out {
			if r.token != winner.token {
				t.Errorf("round %d: %s reports token %d, winner has %d", round, r.holder, r.token, winner.token)
			}
		}
		holder, token, live, err := la.Holder(name)
		if err != nil || holder != winner.holder || token != winner.token || !live {
			t.Fatalf("round %d: Holder = (%q, %d, live=%v, %v), want (%q, %d, true)", round, holder, token, live, err, winner.holder, winner.token)
		}
	}
}

func TestPGLeaseTakeoverAcrossInstances(t *testing.T) {
	schema := newPGSchema(t)
	dbA := openPGInstance(t, schema)
	dbB := openPGInstance(t, schema)
	base := time.Now().UTC()
	clock := &pgClock{t: base}
	la := lease.New(dbA)
	la.Now = clock.now
	lb := lease.New(dbB)
	lb.Now = clock.now

	tokA, ok, err := la.Acquire("replica-controller", "instance-a", 30*time.Second)
	if err != nil || !ok || tokA != 1 {
		t.Fatalf("A acquire = (%d, %v, %v), want (1, true, nil)", tokA, ok, err)
	}
	// Instance B cannot take a live lease, even though it is on another pool.
	if _, ok, _ := lb.Acquire("replica-controller", "instance-b", 30*time.Second); ok {
		t.Fatal("B took a live lease held by A")
	}
	// A renews on its own pool; the token is unchanged.
	clock.advance(10 * time.Second)
	if tok, ok, err := la.Acquire("replica-controller", "instance-a", 30*time.Second); err != nil || !ok || tok != tokA {
		t.Fatalf("A renew = (%d, %v, %v), want (%d, true, nil)", tok, ok, err, tokA)
	}
	// A stops renewing (crash). After expiry, B takes over and the token moves.
	clock.advance(31 * time.Second)
	tokB, ok, err := lb.Acquire("replica-controller", "instance-b", 30*time.Second)
	if err != nil || !ok || tokB != tokA+1 {
		t.Fatalf("B takeover = (%d, %v, %v), want (%d, true, nil)", tokB, ok, err, tokA+1)
	}
	// The former holder's token is now stale on every operation.
	if err := la.Renew("replica-controller", "instance-a", tokA, 30*time.Second); !errors.Is(err, lease.ErrNotHeld) {
		t.Errorf("stale Renew err = %v, want ErrNotHeld", err)
	}
	if err := la.Release("replica-controller", "instance-a", tokA); !errors.Is(err, lease.ErrNotHeld) {
		t.Errorf("stale Release err = %v, want ErrNotHeld", err)
	}
	// Those rejected calls must not have disturbed B's lease.
	if err := lb.Renew("replica-controller", "instance-b", tokB, 30*time.Second); err != nil {
		t.Errorf("B renew after stale attempts: %v", err)
	}
	if holder, tok, live, _ := la.Holder("replica-controller"); holder != "instance-b" || tok != tokB || !live {
		t.Errorf("Holder = (%q, %d, %v), want (instance-b, %d, true)", holder, tok, live, tokB)
	}
	// Release on the owning instance lets the other take over with no wait.
	if err := lb.Release("replica-controller", "instance-b", tokB); err != nil {
		t.Fatal(err)
	}
	if tok, ok, err := la.Acquire("replica-controller", "instance-a", 30*time.Second); err != nil || !ok || tok != tokB+1 {
		t.Errorf("A after release = (%d, %v, %v), want (%d, true, nil)", tok, ok, err, tokB+1)
	}
}

// Many goroutines on two pools acquire, hold for a while, and sometimes stall
// past the TTL so that others take over. Each successful Acquire is recorded
// with its token. A token is minted once per takeover, so two different holders
// reporting the same token would be two live holders at once.
func TestPGLeaseStressNoOverlappingHolders(t *testing.T) {
	const (
		name     = "stress"
		ttl      = 150 * time.Millisecond
		duration = 5 * time.Second
		perConn  = 2
	)
	schema := newPGSchema(t)
	conns := []*lease.Lease{lease.New(openPGInstance(t, schema)), lease.New(openPGInstance(t, schema))}

	var mu sync.Mutex
	holdersByToken := map[int64]map[string]bool{}
	var errs []error
	var successes int

	deadline := time.Now().Add(duration)
	var wg sync.WaitGroup
	for c, l := range conns {
		for g := 0; g < perConn; g++ {
			holder := fmt.Sprintf("instance-%d-g%d", c, g)
			wg.Add(1)
			go func(l *lease.Lease, holder string, seed int64) {
				defer wg.Done()
				rng := rand.New(rand.NewSource(seed))
				for time.Now().Before(deadline) {
					tok, ok, err := l.Acquire(name, holder, ttl)
					mu.Lock()
					if err != nil {
						errs = append(errs, fmt.Errorf("%s: %w", holder, err))
					}
					if ok {
						successes++
						if holdersByToken[tok] == nil {
							holdersByToken[tok] = map[string]bool{}
						}
						holdersByToken[tok][holder] = true
					}
					mu.Unlock()
					if rng.Intn(3) == 0 {
						// Stall past the TTL: the lease may now be taken over.
						time.Sleep(ttl + 50*time.Millisecond)
					} else {
						time.Sleep(10 * time.Millisecond)
					}
				}
			}(l, holder, int64(c*100+g))
		}
	}
	wg.Wait()

	if len(errs) > 0 {
		t.Fatalf("%d Acquire errors, first: %v", len(errs), errs[0])
	}
	var maxTok int64
	for tok, holders := range holdersByToken {
		if len(holders) != 1 {
			t.Fatalf("token %d was granted to %d holders (%v): overlapping leadership", tok, len(holders), holders)
		}
		if tok > maxTok {
			maxTok = tok
		}
	}
	// Each takeover increments the token by exactly one, so the granted tokens
	// are contiguous from 1. A gap would mean an increment without a grant.
	if int64(len(holdersByToken)) != maxTok {
		t.Errorf("granted tokens: %d distinct, max %d; want contiguous 1..max", len(holdersByToken), maxTok)
	}
	if maxTok < 5 {
		t.Errorf("only %d takeovers in %s: the stall pattern did not exercise takeover", maxTok, duration)
	}
	t.Logf("stress: %d successful acquires, %d takeovers, %d distinct holders over %s", successes, maxTok, len(distinctHolders(holdersByToken)), duration)
}

func distinctHolders(m map[int64]map[string]bool) map[string]bool {
	out := map[string]bool{}
	for _, hs := range m {
		for h := range hs {
			out[h] = true
		}
	}
	return out
}

// pgClock is a settable time source for the lease Now hook.
type pgClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *pgClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *pgClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}
