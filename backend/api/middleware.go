package api

import (
	"container/list"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/time/rate"
)

// ExtractClientIP resolves the client IP address for per-IP rate limiting.
//
// Behind direct Cloud Run (*.run.app), Google Front End (GFE) appends the
// connecting client IP as the rightmost entry of X-Forwarded-For, so we pick
// the rightmost valid IP address in X-Forwarded-For and fall back to RemoteAddr.
// Note: if an external Cloud Load Balancer (GCLB) is placed in front of Cloud Run,
// GCLB appends its own proxy IP to the right and this hop selection should be
// adjusted accordingly.
func ExtractClientIP(r *http.Request) string {
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		parts := strings.Split(xff, ",")
		for i := len(parts) - 1; i >= 0; i-- {
			candidate := strings.TrimSpace(parts[i])
			if addr, ok := parseIP(candidate); ok {
				return addr
			}
		}
	}

	if addr, ok := parseIP(r.RemoteAddr); ok {
		return addr
	}
	return "unknown"
}

func parseIP(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", false
	}
	if host, _, err := net.SplitHostPort(s); err == nil {
		s = host
	}
	addr, err := netip.ParseAddr(s)
	if err != nil {
		return "", false
	}
	return addr.Unmap().String(), true
}

// RateLimitConfig configures an IPRateLimiter.
type RateLimitConfig struct {
	RequestsPerMin  float64
	Burst           int
	TTL             time.Duration
	CleanupInterval time.Duration
	MaxEntries      int
	Now             func() time.Time
}

type ipLimiterEntry struct {
	ip       string
	limiter  *rate.Limiter
	lastSeen time.Time
}

// IPRateLimiter enforces bounded per-IP token-bucket rate limits with O(1) LRU eviction.
type IPRateLimiter struct {
	limit      rate.Limit
	burst      int
	ttl        time.Duration
	maxEntries int
	now        func() time.Time

	mu      sync.Mutex
	order   *list.List
	entries map[string]*list.Element

	stopOnce sync.Once
	stopCh   chan struct{}
}

// NewIPRateLimiter constructs an IPRateLimiter and starts its background expiry sweeper.
// Call Close when shutting down to stop the sweeper goroutine.
func NewIPRateLimiter(cfg RateLimitConfig) *IPRateLimiter {
	if cfg.RequestsPerMin <= 0 {
		cfg.RequestsPerMin = 6
	}
	if cfg.Burst <= 0 {
		cfg.Burst = 1
	}
	if cfg.TTL <= 0 {
		cfg.TTL = 10 * time.Minute
	}
	if cfg.CleanupInterval <= 0 {
		cfg.CleanupInterval = time.Minute
	}
	if cfg.MaxEntries <= 0 {
		cfg.MaxEntries = 10000
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	rl := &IPRateLimiter{
		limit:      rate.Limit(cfg.RequestsPerMin / 60.0),
		burst:      cfg.Burst,
		ttl:        cfg.TTL,
		maxEntries: cfg.MaxEntries,
		now:        nowFn,
		order:      list.New(),
		entries:    make(map[string]*list.Element),
		stopCh:     make(chan struct{}),
	}

	go rl.cleanupLoop(cfg.CleanupInterval)
	return rl
}

func (rl *IPRateLimiter) cleanupLoop(interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			rl.mu.Lock()
			rl.evictExpiredLocked(rl.now())
			rl.mu.Unlock()
		case <-rl.stopCh:
			return
		}
	}
}

// Close stops the background cleanup goroutine. Safe to call multiple times.
func (rl *IPRateLimiter) Close() {
	rl.stopOnce.Do(func() {
		close(rl.stopCh)
	})
}

func (rl *IPRateLimiter) evictExpiredLocked(now time.Time) {
	for back := rl.order.Back(); back != nil; {
		prev := back.Prev()
		entry := back.Value.(*ipLimiterEntry)
		if now.Sub(entry.lastSeen) <= rl.ttl {
			// List is ordered most-recently-seen at front, oldest at back.
			break
		}
		rl.order.Remove(back)
		delete(rl.entries, entry.ip)
		back = prev
	}
}

func (rl *IPRateLimiter) getLimiter(ip string) *rate.Limiter {
	now := rl.now()

	rl.mu.Lock()
	defer rl.mu.Unlock()

	if elem, ok := rl.entries[ip]; ok {
		entry := elem.Value.(*ipLimiterEntry)
		entry.lastSeen = now
		rl.order.MoveToFront(elem)
		return entry.limiter
	}

	rl.evictExpiredLocked(now)
	for rl.order.Len() >= rl.maxEntries {
		oldest := rl.order.Back()
		if oldest == nil {
			break
		}
		rl.order.Remove(oldest)
		delete(rl.entries, oldest.Value.(*ipLimiterEntry).ip)
	}

	entry := &ipLimiterEntry{
		ip:       ip,
		limiter:  rate.NewLimiter(rl.limit, rl.burst),
		lastSeen: now,
	}
	elem := rl.order.PushFront(entry)
	rl.entries[ip] = elem
	return entry.limiter
}

// Allow reports whether a request from ip may proceed.
func (rl *IPRateLimiter) Allow(ip string) bool {
	return rl.getLimiter(ip).Allow()
}

// Middleware wraps next with per-IP rate limiting, returning HTTP 429 on exhaustion.
func (rl *IPRateLimiter) Middleware(next http.Handler) http.Handler {
	retryAfter := strconv.Itoa(max(1, int(time.Second/time.Duration(float64(time.Second)*float64(rl.limit)))))
	if rl.limit >= 1 {
		retryAfter = "1"
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !rl.Allow(ExtractClientIP(r)) {
			setSecurityHeaders(w)
			w.Header().Set("Retry-After", retryAfter)
			http.Error(w, "Rate limit exceeded. Please try again later.", http.StatusTooManyRequests)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// ConcurrencyLimit caps the number of simultaneously executing requests on a route,
// returning HTTP 429 Too Many Requests when capacity is reached.
func ConcurrencyLimit(maxConcurrent int) func(http.Handler) http.Handler {
	if maxConcurrent <= 0 {
		return func(next http.Handler) http.Handler { return next }
	}
	sem := make(chan struct{}, maxConcurrent)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
				next.ServeHTTP(w, r)
			default:
				setSecurityHeaders(w)
				w.Header().Set("Retry-After", "5")
				http.Error(w, "Server busy. Please try again shortly.", http.StatusTooManyRequests)
			}
		})
	}
}
