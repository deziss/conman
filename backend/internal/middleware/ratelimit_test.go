package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// newBoundedRateLimiter builds a limiter that exposes the maxEntries cap to a
// test without forcing 65536 iterations.
func newBoundedRateLimiter(ratePerSec, capacity float64, maxEntries int) *RateLimiter {
	limiter := NewRateLimiter(ratePerSec, capacity)
	limiter.maxEntries = maxEntries
	return limiter
}

func TestRateLimiterAllowsBurstThenBlocks(t *testing.T) {
	tests := []struct {
		name     string
		capacity float64
		allow    int
		deny     int
	}{
		{name: "burst of three", capacity: 3, allow: 3, deny: 2},
		{name: "burst of one", capacity: 1, allow: 1, deny: 1},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Rate is effectively zero so the bucket cannot refill during the
			// loop; the assertion is purely about the burst allowance.
			limiter := NewRateLimiter(0.00001, tt.capacity)

			for i := 0; i < tt.allow; i++ {
				if !limiter.Allow("10.0.0.1") {
					t.Fatalf("request %d of burst %v was denied", i+1, tt.capacity)
				}
			}
			for i := 0; i < tt.deny; i++ {
				if limiter.Allow("10.0.0.1") {
					t.Fatalf("request %d past the burst was allowed (capacity %v)", tt.allow+i+1, tt.capacity)
				}
			}
		})
	}
}

func TestRateLimiterRecoversOverTime(t *testing.T) {
	// 20 tokens/s => one token every 50ms. A 200ms sleep yields ~4 tokens, so
	// the margin below is generous. This is the only timing-sensitive case:
	// refill is driven by the limiter's own clock, so it cannot be injected.
	limiter := NewRateLimiter(20, 3)
	key := "203.0.113.7"

	for i := 0; i < 3; i++ {
		if !limiter.Allow(key) {
			t.Fatalf("burst request %d unexpectedly denied", i+1)
		}
	}
	if limiter.Allow(key) {
		t.Fatal("expected the emptied bucket to deny immediately")
	}

	time.Sleep(200 * time.Millisecond)

	if !limiter.Allow(key) {
		t.Fatal("expected refilled tokens to allow a request after waiting")
	}
}

func TestRateLimiterBucketsAreIsolatedPerClient(t *testing.T) {
	limiter := NewRateLimiter(0.00001, 2)

	if !limiter.Allow("198.51.100.1") || !limiter.Allow("198.51.100.1") {
		t.Fatal("first client should be able to spend its full burst")
	}
	if limiter.Allow("198.51.100.1") {
		t.Fatal("first client should be exhausted")
	}
	if !limiter.Allow("198.51.100.2") {
		t.Fatal("second client was denied by another client's exhausted bucket")
	}
}

func TestRateLimiterStopsAdmittingNewKeysAtMaxEntries(t *testing.T) {
	limiter := newBoundedRateLimiter(0.00001, 5, 3)

	for _, key := range []string{"10.0.0.1", "10.0.0.2", "10.0.0.3"} {
		if !limiter.Allow(key) {
			t.Fatalf("key %s should be admitted while under the cap", key)
		}
	}

	count := func() int {
		limiter.mu.Lock()
		defer limiter.mu.Unlock()
		return len(limiter.buckets)
	}

	if entries := count(); entries != 3 {
		t.Fatalf("bucket map holds %d entries, want the cap of 3", entries)
	}

	if limiter.Allow("10.0.0.4") {
		t.Fatal("a new key was admitted past maxEntries, so the map can grow unbounded")
	}
	if entries := count(); entries != 3 {
		t.Fatalf("saturated limiter grew to %d entries", entries)
	}

	// Keys that already hold a bucket must keep working; saturation of new
	// keys must not starve existing clients.
	if !limiter.Allow("10.0.0.1") {
		t.Fatal("existing key was refused after the limiter saturated")
	}
}

func TestClientIPKeying(t *testing.T) {
	tests := []struct {
		name       string
		remoteAddr string
		forwarded  string
		want       string
	}{
		{name: "IPv4 host port", remoteAddr: "203.0.113.9:5555", want: "203.0.113.9"},
		{name: "IPv6 host port", remoteAddr: "[2001:db8::7]:5555", want: "2001:db8::7"},
		{name: "bare address without port", remoteAddr: "203.0.113.9", want: "203.0.113.9"},
		// X-Forwarded-For is deliberately ignored: with no trusted-proxy list,
		// honouring it would let a caller rotate its limiter key per request.
		{name: "X-Forwarded-For ignored", remoteAddr: "203.0.113.9:5555", forwarded: "198.51.100.4, 70.114.24.1", want: "203.0.113.9"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/login", nil)
			req.RemoteAddr = tt.remoteAddr
			if tt.forwarded != "" {
				req.Header.Set("X-Forwarded-For", tt.forwarded)
			}
			if got := clientIP(req); got != tt.want {
				t.Fatalf("clientIP(%q) = %q, want %q", tt.remoteAddr, got, tt.want)
			}
			if strings.Contains(clientIP(req), "198.51.100.4") {
				t.Fatal("clientIP derived the limiter key from X-Forwarded-For")
			}
		})
	}
}

func TestRateLimiterMiddlewareReturns429AndKeysOnRemoteAddr(t *testing.T) {
	limiter := NewRateLimiter(0.00001, 1)
	calls := 0
	handler := limiter.Middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		w.WriteHeader(http.StatusAccepted)
	}))

	do := func(remoteAddr, forwarded string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", nil)
		req.RemoteAddr = remoteAddr
		if forwarded != "" {
			req.Header.Set("X-Forwarded-For", forwarded)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	if rec := do("203.0.113.10:1234", "198.51.100.99"); rec.Code != http.StatusAccepted {
		t.Fatalf("first request = %d, want 202", rec.Code)
	}

	// Same real source with a spoofed X-Forwarded-For: must still be limited.
	rec := do("203.0.113.10:1234", "198.51.100.100")
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("rotating X-Forwarded-For bypassed the limiter (got %d)", rec.Code)
	}
	if got := rec.Header().Get("Retry-After"); got != "30" {
		t.Errorf("Retry-After = %q, want 30", got)
	}
	if !strings.Contains(rec.Body.String(), "Too many requests") {
		t.Errorf("body = %q, want a rate-limit error", rec.Body.String())
	}
	if calls != 1 {
		t.Fatalf("upstream handler ran %d times, want 1", calls)
	}

	// A different real source gets its own bucket.
	if rec := do("203.0.113.11:1234", ""); rec.Code != http.StatusAccepted {
		t.Fatalf("second client = %d, want 202", rec.Code)
	}
	if calls != 2 {
		t.Fatalf("upstream handler ran %d times, want 2", calls)
	}
}
