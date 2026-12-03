package middleware

import (
	"net"
	"net/http"
	"sync"
	"time"
)

// tokenBucket is a minimal rate limiter token bucket.
type tokenBucket struct {
	tokens     float64
	lastRefill time.Time
}

// RateLimiter is a per-key (client IP) token-bucket limiter. It exists to
// slow brute-force attempts against the public login endpoint; the whole
// server previously had no request-rate limiting at all.
type RateLimiter struct {
	mu         sync.Mutex
	buckets    map[string]*tokenBucket
	rate       float64 // tokens per second
	capacity   float64
	lastSweep  time.Time
	maxEntries int
}

// NewRateLimiter returns a limiter allowing sustained `rate` requests/second
// per key with burst capacity `capacity`.
func NewRateLimiter(ratePerSec float64, capacity float64) *RateLimiter {
	return &RateLimiter{
		buckets:    make(map[string]*tokenBucket),
		rate:       ratePerSec,
		capacity:   capacity,
		lastSweep:  time.Now(),
		maxEntries: 65536,
	}
}

// Allow consumes one token for key, returning false when the bucket is empty.
func (l *RateLimiter) Allow(key string) bool {
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()

	// Periodic sweep of idle buckets to bound memory.
	if now.Sub(l.lastSweep) > 10*time.Minute {
		for k, b := range l.buckets {
			if now.Sub(b.lastRefill) > 30*time.Minute {
				delete(l.buckets, k)
			}
		}
		l.lastSweep = now
	}

	b, ok := l.buckets[key]
	if !ok {
		if len(l.buckets) >= l.maxEntries {
			// Limiter map saturated: refuse new keys rather than grow
			// unbounded (existing keys are unaffected).
			return false
		}
		b = &tokenBucket{tokens: l.capacity, lastRefill: now}
		l.buckets[key] = b
	}
	elapsed := now.Sub(b.lastRefill).Seconds()
	b.lastRefill = now
	b.tokens += elapsed * l.rate
	if b.tokens > l.capacity {
		b.tokens = l.capacity
	}
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

// clientIP extracts the remote IP for limiter keying. Reverse-proxy headers
// (X-Forwarded-For) are deliberately NOT consulted: no trusted-proxy list is
// configured, so trusting them would let attackers rotate their limiter key
// per request. Deployments behind a proxy should enforce per-source identity
// at the proxy until RealIP + trusted proxies are wired up.
func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// Middleware returns an http middleware that responds 429 when the caller's
// bucket is empty.
func (l *RateLimiter) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !l.Allow(clientIP(r)) {
			w.Header().Set("Retry-After", "30")
			http.Error(w, `{"error":"Too many requests"}`, http.StatusTooManyRequests)
			return
		}
		next.ServeHTTP(w, r)
	})
}
