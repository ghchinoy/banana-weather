package api

import (
	"crypto/subtle"
	"math"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/time/rate"
)

const (
	defaultLimiterTTL             = 10 * time.Minute
	defaultLimiterCleanupInterval = 1 * time.Minute
	defaultLimiterMaxEntries      = 10000
	defaultConcurrencyRetryAfter  = 5
)

// ExtractClientIP resolves the client IP safely behind Cloud Run / Google Front End.
// Cloud Run appends the true client IP as the rightmost entry of X-Forwarded-For,
// so we select the rightmost non-empty entry rather than trusting spoofable leftmost values.
func ExtractClientIP(r *http.Request) string {
	if xffValues := r.Header.Values("X-Forwarded-For"); len(xffValues) > 0 {
		joined := strings.Join(xffValues, ",")
		parts := strings.Split(joined, ",")
		for i := len(parts) - 1; i >= 0; i-- {
			candidate := strings.TrimSpace(parts[i])
			if candidate != "" {
				return candidate
			}
		}
	}

	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err == nil && host != "" {
		return host
	}
	return strings.TrimSpace(r.RemoteAddr)
}

type ipLimiterEntry struct {
	limiter  *rate.Limiter
	lastSeen time.Time
}

// IPRateLimiterOptions configures an IPRateLimiter.
type IPRateLimiterOptions struct {
	Rate            rate.Limit
	Burst           int
	TTL             time.Duration
	CleanupInterval time.Duration
	MaxEntries      int
}

// IPRateLimiter enforces per-IP token-bucket rate limits with bounded memory and TTL eviction.
type IPRateLimiter struct {
	rate            rate.Limit
	burst           int
	ttl             time.Duration
	cleanupInterval time.Duration
	maxEntries      int

	mu       sync.Mutex
	limiters map[string]*ipLimiterEntry
	now      func() time.Time

	stopCh   chan struct{}
	stopOnce sync.Once
}

// NewIPRateLimiter constructs an IPRateLimiter and starts its background stale-entry cleanup loop.
// Call Close when shutting down to stop the background goroutine.
func NewIPRateLimiter(opts IPRateLimiterOptions) *IPRateLimiter {
	ttl := opts.TTL
	if ttl <= 0 {
		ttl = defaultLimiterTTL
	}
	cleanupInterval := opts.CleanupInterval
	if cleanupInterval <= 0 {
		cleanupInterval = defaultLimiterCleanupInterval
	}
	maxEntries := opts.MaxEntries
	if maxEntries <= 0 {
		maxEntries = defaultLimiterMaxEntries
	}
	burst := opts.Burst
	if burst < 1 {
		burst = 1
	}

	rl := &IPRateLimiter{
		rate:            opts.Rate,
		burst:           burst,
		ttl:             ttl,
		cleanupInterval: cleanupInterval,
		maxEntries:      maxEntries,
		limiters:        make(map[string]*ipLimiterEntry),
		now:             time.Now,
		stopCh:          make(chan struct{}),
	}

	go rl.cleanupLoop()
	return rl
}

// Close stops the background cleanup goroutine.
func (rl *IPRateLimiter) Close() {
	rl.stopOnce.Do(func() {
		close(rl.stopCh)
	})
}

func (rl *IPRateLimiter) cleanupLoop() {
	ticker := time.NewTicker(rl.cleanupInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			rl.evictExpired()
		case <-rl.stopCh:
			return
		}
	}
}

func (rl *IPRateLimiter) evictExpired() {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	rl.evictExpiredLocked(rl.now())
}

func (rl *IPRateLimiter) evictExpiredLocked(now time.Time) {
	cutoff := now.Add(-rl.ttl)
	for ip, entry := range rl.limiters {
		if entry.lastSeen.Before(cutoff) {
			delete(rl.limiters, ip)
		}
	}
}

func (rl *IPRateLimiter) getLimiter(ip string) *rate.Limiter {
	rl.mu.Lock()
	defer rl.mu.Unlock()

	now := rl.now()
	if entry, ok := rl.limiters[ip]; ok {
		entry.lastSeen = now
		return entry.limiter
	}

	if len(rl.limiters) >= rl.maxEntries {
		rl.evictExpiredLocked(now)
	}
	if len(rl.limiters) >= rl.maxEntries {
		// Evict the least-recently-seen entry to keep memory strictly bounded.
		var oldestIP string
		var oldestTime time.Time
		first := true
		for k, entry := range rl.limiters {
			if first || entry.lastSeen.Before(oldestTime) {
				oldestIP = k
				oldestTime = entry.lastSeen
				first = false
			}
		}
		if !first {
			delete(rl.limiters, oldestIP)
		}
	}

	limiter := rate.NewLimiter(rl.rate, rl.burst)
	rl.limiters[ip] = &ipLimiterEntry{
		limiter:  limiter,
		lastSeen: now,
	}
	return limiter
}

func (rl *IPRateLimiter) retryAfterSeconds() int {
	if rl.rate <= 0 {
		return 60
	}
	secs := int(math.Ceil(1.0 / float64(rl.rate)))
	if secs < 1 {
		secs = 1
	}
	return secs
}

// Middleware returns an HTTP middleware that enforces the per-IP rate limit.
func (rl *IPRateLimiter) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ip := ExtractClientIP(r)
		if !rl.getLimiter(ip).Allow() {
			setSecurityHeaders(w)
			w.Header().Set("Retry-After", strconv.Itoa(rl.retryAfterSeconds()))
			http.Error(w, "Too Many Requests", http.StatusTooManyRequests)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// ConcurrencyLimit returns an HTTP middleware that caps the number of simultaneously
// in-flight requests using a non-blocking bounded semaphore channel.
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
				w.Header().Set("Retry-After", strconv.Itoa(defaultConcurrencyRetryAfter))
				http.Error(w, "Server busy, please try again shortly", http.StatusTooManyRequests)
			}
		})
	}
}

// OptionalAuthMiddleware enforces a shared secret or Firebase App Check token when token is non-empty.
// When token is empty, all requests pass through unmodified.
func OptionalAuthMiddleware(expectedToken string) func(http.Handler) http.Handler {
	expected := strings.TrimSpace(expectedToken)
	if expected == "" {
		return func(next http.Handler) http.Handler { return next }
	}
	expectedBytes := []byte(expected)

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			provided := extractAuthToken(r)
			if provided == "" || subtle.ConstantTimeCompare([]byte(provided), expectedBytes) != 1 {
				setSecurityHeaders(w)
				w.Header().Set("WWW-Authenticate", `Bearer realm="banana-weather"`)
				http.Error(w, "Unauthorized", http.StatusUnauthorized)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func extractAuthToken(r *http.Request) string {
	if auth := strings.TrimSpace(r.Header.Get("Authorization")); auth != "" {
		if len(auth) > 7 && strings.EqualFold(auth[:7], "Bearer ") {
			return strings.TrimSpace(auth[7:])
		}
	}
	if key := strings.TrimSpace(r.Header.Get("X-API-Key")); key != "" {
		return key
	}
	if appCheck := strings.TrimSpace(r.Header.Get("X-Firebase-AppCheck")); appCheck != "" {
		return appCheck
	}
	return ""
}
