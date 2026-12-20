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

// TrustedProxyConfig controls when and how X-Forwarded-For headers are trusted.
// When CIDRs is empty, X-Forwarded-For is ignored and r.RemoteAddr is used directly.
type TrustedProxyConfig struct {
	// CIDRs lists trusted proxy network prefixes (e.g. 169.254.0.0/16, 10.0.0.0/8).
	// X-Forwarded-For is only consulted when r.RemoteAddr matches one of these CIDRs.
	CIDRs []netip.Prefix
	// Hops is the number of additional trusted proxy hops to skip from the right
	// of X-Forwarded-For (beyond the direct r.RemoteAddr proxy).
	// For direct Cloud Run (*.run.app), GFE appends the client IP as the rightmost
	// X-Forwarded-For entry, so Hops should be 0.
	// For Cloud Load Balancer (GCLB) in front of Cloud Run, GCLB adds one extra
	// hop to the right of the client IP, so Hops should be 1 (or GCLB's proxy
	// CIDRs can be included in CIDRs).
	Hops int
}

// ExtractClientIP resolves the client IP address from r.RemoteAddr without
// trusting X-Forwarded-For headers. Use ExtractClientIPWithConfig when running
// behind a configured reverse proxy or load balancer.
func ExtractClientIP(r *http.Request) string {
	return ExtractClientIPWithConfig(r, TrustedProxyConfig{})
}

// ExtractClientIPWithConfig resolves the client IP address for per-IP rate limiting.
//
// When r.RemoteAddr is not in cfg.CIDRs (or cfg.CIDRs is empty), X-Forwarded-For
// headers are ignored and the normalized r.RemoteAddr IP is returned.
// When r.RemoteAddr is trusted, all X-Forwarded-For header lines are scanned
// right-to-left across comma-separated entries, skipping cfg.Hops valid proxy
// entries and any entries matching cfg.CIDRs, and returning the first untrusted
// valid IP. Falls back to normalized r.RemoteAddr (or "unknown" if unparseable).
func ExtractClientIPWithConfig(r *http.Request, cfg TrustedProxyConfig) string {
	remoteAddr, ok := parseAddr(r.RemoteAddr)
	if !ok {
		return "unknown"
	}
	if len(cfg.CIDRs) == 0 || !isTrustedProxy(remoteAddr, cfg.CIDRs) {
		return remoteAddr.String()
	}

	hopsToSkip := cfg.Hops
	if hopsToSkip < 0 {
		hopsToSkip = 0
	}

	xffValues := r.Header.Values("X-Forwarded-For")
	for i := len(xffValues) - 1; i >= 0; i-- {
		line := xffValues[i]
		for {
			var candidate string
			if idx := strings.LastIndexByte(line, ','); idx >= 0 {
				candidate = line[idx+1:]
				line = line[:idx]
			} else {
				candidate = line
				line = ""
			}
			if addr, ok := parseAddr(candidate); ok {
				if hopsToSkip > 0 {
					hopsToSkip--
				} else if !isTrustedProxy(addr, cfg.CIDRs) {
					return addr.String()
				}
			}
			if line == "" {
				break
			}
		}
	}

	return remoteAddr.String()
}

func isTrustedProxy(addr netip.Addr, cidrs []netip.Prefix) bool {
	for _, p := range cidrs {
		if !p.IsValid() {
			continue
		}
		if normalizePrefix(p).Contains(addr) {
			return true
		}
	}
	return false
}

func normalizePrefix(p netip.Prefix) netip.Prefix {
	if !p.IsValid() {
		return p
	}
	if addr := p.Addr(); addr.Is4In6() && p.Bits() >= 96 {
		return netip.PrefixFrom(addr.Unmap(), p.Bits()-96).Masked()
	}
	return p.Masked()
}

func parseAddr(raw string) (netip.Addr, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return netip.Addr{}, false
	}
	if host, _, err := net.SplitHostPort(s); err == nil {
		s = host
	}
	addr, err := netip.ParseAddr(s)
	if err != nil {
		return netip.Addr{}, false
	}
	return addr.Unmap(), true
}

func parseIP(raw string) (string, bool) {
	addr, ok := parseAddr(raw)
	if !ok {
		return "", false
	}
	return addr.String(), true
}

// RateLimitConfig configures an IPRateLimiter.
type RateLimitConfig struct {
	RequestsPerMin    float64
	Burst             int
	TTL               time.Duration
	CleanupInterval   time.Duration
	MaxEntries        int
	Now               func() time.Time
	TrustedProxyCIDRs []netip.Prefix
	TrustedProxyHops  int
}

type ipLimiterEntry struct {
	ip       string
	limiter  *rate.Limiter
	lastSeen time.Time
}

// IPRateLimiter enforces bounded per-IP token-bucket rate limits with O(1) LRU eviction.
type IPRateLimiter struct {
	limit          rate.Limit
	burst          int
	ttl            time.Duration
	maxEntries     int
	now            func() time.Time
	trustedProxies TrustedProxyConfig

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

	var trustedCIDRs []netip.Prefix
	if len(cfg.TrustedProxyCIDRs) > 0 {
		trustedCIDRs = make([]netip.Prefix, 0, len(cfg.TrustedProxyCIDRs))
		for _, p := range cfg.TrustedProxyCIDRs {
			if p.IsValid() {
				trustedCIDRs = append(trustedCIDRs, normalizePrefix(p))
			}
		}
	}
	trustedHops := cfg.TrustedProxyHops
	if trustedHops < 0 {
		trustedHops = 0
	}

	rl := &IPRateLimiter{
		limit:      rate.Limit(cfg.RequestsPerMin / 60.0),
		burst:      cfg.Burst,
		ttl:        cfg.TTL,
		maxEntries: cfg.MaxEntries,
		now:        nowFn,
		trustedProxies: TrustedProxyConfig{
			CIDRs: trustedCIDRs,
			Hops:  trustedHops,
		},
		order:   list.New(),
		entries: make(map[string]*list.Element),
		stopCh:  make(chan struct{}),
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
		if !rl.Allow(ExtractClientIPWithConfig(r, rl.trustedProxies)) {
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
