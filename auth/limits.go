// Copyright 2026 Google LLC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package auth

import (
	"container/list"
	"math"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// DefaultRequestsPerMinute is the default sustained per-IP rate limit.
	DefaultRequestsPerMinute = 60.0

	// DefaultRateLimitBurst is the default token-bucket burst size per IP.
	DefaultRateLimitBurst = 20

	// DefaultMaxTrackedIPs caps distinct client IP buckets in memory so
	// attacker IP churn cannot leak memory.
	DefaultMaxTrackedIPs = 10000

	// DefaultRateLimitIdleTTL is how long an idle IP bucket is retained before
	// lazy eviction.
	DefaultRateLimitIdleTTL = 10 * time.Minute

	// DefaultMaxConcurrentSessions is the default active session cap when
	// NewSessionCap receives <= 0.
	DefaultMaxConcurrentSessions = 100
)

// RateLimitConfig configures an IPRateLimiter.
type RateLimitConfig struct {
	// RequestsPerMinute is the sustained token refill rate per client IP.
	// Defaults to DefaultRequestsPerMinute (60) when <= 0.
	RequestsPerMinute float64

	// Burst is the maximum token bucket capacity per client IP.
	// Defaults to DefaultRateLimitBurst (20) when <= 0.
	Burst int

	// MaxTrackedIPs caps the number of distinct IP buckets retained in memory.
	// When full, idle buckets are swept first and then the least-recently-used
	// IP is evicted. Defaults to DefaultMaxTrackedIPs (10000) when <= 0.
	MaxTrackedIPs int

	// IdleTTL is how long an idle IP bucket is retained before lazy eviction.
	// Defaults to DefaultRateLimitIdleTTL (10m) when <= 0.
	IdleTTL time.Duration

	// TrustProxyHeaders enables reading X-Forwarded-For / X-Real-IP when
	// running behind a trusted reverse proxy such as Cloud Run or Google Cloud
	// Load Balancing. Defaults to false (uses r.RemoteAddr only) so direct
	// clients cannot spoof their IP address.
	TrustProxyHeaders bool

	// TrustedProxyHops selects which entry from the right of X-Forwarded-For
	// corresponds to the real client IP when TrustProxyHeaders is true.
	// All X-Forwarded-For header lines are joined in order before selecting
	// from the right. Defaults to 1 (the rightmost IP appended by the immediate
	// trusted proxy, preventing client-prepended or duplicate-header
	// X-Forwarded-For spoofing).
	TrustedProxyHops int

	// Now optionally overrides time.Now for deterministic unit testing.
	Now func() time.Time
}

type ipBucket struct {
	ip         string
	tokens     float64
	lastRefill time.Time
	lastSeen   time.Time
}

// IPRateLimiter enforces a per-IP token-bucket rate limit with bounded memory
// (LRU + idle TTL eviction) and zero background goroutines.
type IPRateLimiter struct {
	refillPerSec      float64
	burst             float64
	maxTrackedIPs     int
	idleTTL           time.Duration
	trustProxyHeaders bool
	trustedProxyHops  int
	now               func() time.Time

	mu      sync.Mutex
	buckets map[string]*list.Element
	lru     *list.List // front = most recently seen, back = least recently seen
}

// NewIPRateLimiter constructs an IPRateLimiter with defaults applied for unset
// fields.
func NewIPRateLimiter(cfg RateLimitConfig) *IPRateLimiter {
	rpm := cfg.RequestsPerMinute
	if rpm <= 0 {
		rpm = DefaultRequestsPerMinute
	}
	burst := cfg.Burst
	if burst <= 0 {
		burst = DefaultRateLimitBurst
	}
	maxIPs := cfg.MaxTrackedIPs
	if maxIPs <= 0 {
		maxIPs = DefaultMaxTrackedIPs
	}
	idleTTL := cfg.IdleTTL
	if idleTTL <= 0 {
		idleTTL = DefaultRateLimitIdleTTL
	}
	hops := cfg.TrustedProxyHops
	if hops <= 0 {
		hops = 1
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	return &IPRateLimiter{
		refillPerSec:      rpm / 60.0,
		burst:             float64(burst),
		maxTrackedIPs:     maxIPs,
		idleTTL:           idleTTL,
		trustProxyHeaders: cfg.TrustProxyHeaders,
		trustedProxyHops:  hops,
		now:               nowFn,
		buckets:           make(map[string]*list.Element),
		lru:               list.New(),
	}
}

// Allow consumes one token for ip if available. When denied, retryAfter reports
// how long the caller should wait before retrying.
func (l *IPRateLimiter) Allow(ip string) (bool, time.Duration) {
	if ip == "" {
		ip = "unknown"
	}
	now := l.now()

	l.mu.Lock()
	defer l.mu.Unlock()

	l.sweepIdleLocked(now, 64)

	var bucket *ipBucket
	if elem, ok := l.buckets[ip]; ok {
		bucket = elem.Value.(*ipBucket)
		l.lru.MoveToFront(elem)
		elapsed := now.Sub(bucket.lastRefill).Seconds()
		if elapsed > 0 {
			bucket.tokens = math.Min(l.burst, bucket.tokens+elapsed*l.refillPerSec)
			bucket.lastRefill = now
		}
		bucket.lastSeen = now
	} else {
		for len(l.buckets) >= l.maxTrackedIPs && l.lru.Len() > 0 {
			oldest := l.lru.Back()
			oldBucket := oldest.Value.(*ipBucket)
			delete(l.buckets, oldBucket.ip)
			l.lru.Remove(oldest)
		}
		bucket = &ipBucket{
			ip:         ip,
			tokens:     l.burst,
			lastRefill: now,
			lastSeen:   now,
		}
		elem := l.lru.PushFront(bucket)
		l.buckets[ip] = elem
	}

	if bucket.tokens >= 1.0 {
		bucket.tokens -= 1.0
		return true, 0
	}

	deficit := 1.0 - bucket.tokens
	waitSec := math.Ceil(deficit / l.refillPerSec)
	if waitSec < 1 {
		waitSec = 1
	}
	return false, time.Duration(waitSec) * time.Second
}

// TrackedIPs returns the number of client IP buckets currently held in memory.
func (l *IPRateLimiter) TrackedIPs() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.sweepIdleLocked(l.now(), len(l.buckets))
	return len(l.buckets)
}

// ClientIP determines the normalized client IP for r according to
// TrustProxyHeaders and TrustedProxyHops.
func (l *IPRateLimiter) ClientIP(r *http.Request) string {
	if l.trustProxyHeaders {
		if xff := joinHeaderValues(r.Header.Values("X-Forwarded-For")); xff != "" {
			if ip := parseForwardedFor(xff, l.trustedProxyHops); ip != "" {
				return ip
			}
		}
		if xri := strings.TrimSpace(r.Header.Get("X-Real-IP")); xri != "" {
			if addr, err := netip.ParseAddr(xri); err == nil {
				return addr.Unmap().String()
			}
		}
	}
	host := strings.TrimSpace(r.RemoteAddr)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	if addr, err := netip.ParseAddr(host); err == nil {
		return addr.Unmap().String()
	}
	return host
}

// Middleware wraps next and rejects requests exceeding the per-IP rate limit
// with 429 Too Many Requests and a Retry-After header.
func (l *IPRateLimiter) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ip := l.ClientIP(r)
		allowed, retryAfter := l.Allow(ip)
		if !allowed {
			secs := int(math.Ceil(retryAfter.Seconds()))
			if secs < 1 {
				secs = 1
			}
			w.Header().Set("Retry-After", strconv.Itoa(secs))
			http.Error(w, "Too Many Requests", http.StatusTooManyRequests)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (l *IPRateLimiter) sweepIdleLocked(now time.Time, limit int) {
	for swept := 0; swept < limit && l.lru.Len() > 0; swept++ {
		oldest := l.lru.Back()
		bucket := oldest.Value.(*ipBucket)
		if now.Sub(bucket.lastSeen) <= l.idleTTL {
			return
		}
		delete(l.buckets, bucket.ip)
		l.lru.Remove(oldest)
	}
}

func joinHeaderValues(values []string) string {
	var nonEmpty []string
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			nonEmpty = append(nonEmpty, trimmed)
		}
	}
	return strings.Join(nonEmpty, ",")
}

func parseForwardedFor(header string, hops int) string {
	var ips []string
	for _, part := range strings.Split(header, ",") {
		cand := strings.TrimSpace(part)
		if cand == "" {
			continue
		}
		if addr, err := netip.ParseAddr(cand); err == nil {
			ips = append(ips, addr.Unmap().String())
		}
	}
	if len(ips) == 0 {
		return ""
	}
	idx := len(ips) - hops
	if idx < 0 {
		idx = 0
	}
	return ips[idx]
}

// SessionCap limits the number of concurrent in-flight HTTP or upgraded
// WebSocket sessions handled by a server to protect Gemini Live API quota.
type SessionCap struct {
	max    int64
	active atomic.Int64
}

// NewSessionCap constructs a SessionCap allowing at most maxConcurrent active
// sessions simultaneously. When maxConcurrent <= 0, it defaults to
// DefaultMaxConcurrentSessions (100).
func NewSessionCap(maxConcurrent int) *SessionCap {
	if maxConcurrent <= 0 {
		maxConcurrent = DefaultMaxConcurrentSessions
	}
	return &SessionCap{max: int64(maxConcurrent)}
}

// Active returns the current number of in-flight sessions.
func (c *SessionCap) Active() int64 {
	return c.active.Load()
}

// Max returns the configured maximum concurrent sessions.
func (c *SessionCap) Max() int {
	return int(c.max)
}

func (c *SessionCap) tryAcquire() bool {
	for {
		cur := c.active.Load()
		if cur >= c.max {
			return false
		}
		if c.active.CompareAndSwap(cur, cur+1) {
			return true
		}
	}
}

// Middleware wraps next, rejecting requests with 503 Service Unavailable and a
// Retry-After header when Active() has reached Max(). In-flight slots are
// always released via defer, including when next panics.
func (c *SessionCap) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !c.tryAcquire() {
			w.Header().Set("Retry-After", "5")
			http.Error(w, "Service Unavailable: concurrent session limit reached", http.StatusServiceUnavailable)
			return
		}
		defer c.active.Add(-1)
		next.ServeHTTP(w, r)
	})
}

// SessionCapMiddleware is a convenience wrapper around
// NewSessionCap(maxConcurrent).Middleware(next).
func SessionCapMiddleware(maxConcurrent int, next http.Handler) http.Handler {
	return NewSessionCap(maxConcurrent).Middleware(next)
}
