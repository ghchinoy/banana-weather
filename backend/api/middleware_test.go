package api

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"banana-weather/pkg/database"

	"github.com/go-chi/chi/v5"
)

func TestExtractClientIP(t *testing.T) {
	tests := []struct {
		name       string
		remoteAddr string
		xff        string
		want       string
	}{
		{
			name:       "remote addr ipv4 with port",
			remoteAddr: "192.0.2.10:54321",
			want:       "192.0.2.10",
		},
		{
			name:       "remote addr ipv6 with port",
			remoteAddr: "[2001:db8::1]:443",
			want:       "2001:db8::1",
		},
		{
			name:       "untrusted peer ignores spoofed xff by default",
			remoteAddr: "10.0.0.1:8080",
			xff:        "198.51.100.99, 203.0.113.42",
			want:       "10.0.0.1",
		},
		{
			name:       "malformed xff falls back to valid remote addr",
			remoteAddr: "192.0.2.55:1234",
			xff:        "not-an-ip, also-bad",
			want:       "192.0.2.55",
		},
		{
			name:       "ipv4-mapped ipv6 normalized",
			remoteAddr: "[::ffff:192.0.2.7]:9000",
			want:       "192.0.2.7",
		},
		{
			name:       "unparseable remote addr returns unknown",
			remoteAddr: "not-a-valid-addr",
			xff:        "203.0.113.42",
			want:       "unknown",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/weather", nil)
			req.RemoteAddr = tc.remoteAddr
			if tc.xff != "" {
				req.Header.Set("X-Forwarded-For", tc.xff)
			}
			if got := ExtractClientIP(req); got != tc.want {
				t.Errorf("ExtractClientIP(remote=%q, xff=%q) = %q, want %q", tc.remoteAddr, tc.xff, got, tc.want)
			}
		})
	}
}

func TestExtractClientIPWithConfig(t *testing.T) {
	mustPrefixes := func(cidrs ...string) []netip.Prefix {
		out := make([]netip.Prefix, 0, len(cidrs))
		for _, c := range cidrs {
			out = append(out, netip.MustParsePrefix(c))
		}
		return out
	}

	tests := []struct {
		name       string
		remoteAddr string
		xffHeaders []string
		cfg        TrustedProxyConfig
		want       string
	}{
		{
			name:       "cloud run rightmost xff entry wins over spoofed left entry",
			remoteAddr: "10.0.0.1:8080",
			xffHeaders: []string{"198.51.100.99, 203.0.113.42"},
			cfg:        TrustedProxyConfig{CIDRs: mustPrefixes("10.0.0.0/8")},
			want:       "203.0.113.42",
		},
		{
			name:       "multi-header xff rightmost proxy header wins over spoofed first header",
			remoteAddr: "169.254.1.1:8080",
			xffHeaders: []string{"203.0.113.1", "198.51.100.10"},
			cfg:        TrustedProxyConfig{CIDRs: mustPrefixes("169.254.0.0/16")},
			want:       "198.51.100.10",
		},
		{
			name:       "multi-header xff with comma lists scans all headers right-to-left",
			remoteAddr: "10.0.0.1:8080",
			xffHeaders: []string{"198.51.100.1, 203.0.113.5", "10.0.0.2"},
			cfg:        TrustedProxyConfig{CIDRs: mustPrefixes("10.0.0.0/8")},
			want:       "203.0.113.5",
		},
		{
			name:       "untrusted remote addr ignores single and multiple xff headers",
			remoteAddr: "127.0.0.1:54321",
			xffHeaders: []string{"203.0.113.10", "198.51.100.10"},
			cfg:        TrustedProxyConfig{CIDRs: mustPrefixes("10.0.0.0/8")},
			want:       "127.0.0.1",
		},
		{
			name:       "empty trusted proxy cidrs ignores xff",
			remoteAddr: "10.0.0.1:8080",
			xffHeaders: []string{"203.0.113.42"},
			cfg:        TrustedProxyConfig{},
			want:       "10.0.0.1",
		},
		{
			name:       "trusted proxy cidr skips intermediate trusted proxy hops",
			remoteAddr: "10.0.0.1:8080",
			xffHeaders: []string{"198.51.100.99, 203.0.113.42, 35.191.1.5"},
			cfg:        TrustedProxyConfig{CIDRs: mustPrefixes("10.0.0.0/8", "35.191.0.0/16")},
			want:       "203.0.113.42",
		},
		{
			name:       "configurable hop count skips gclb hop",
			remoteAddr: "169.254.1.1:8080",
			xffHeaders: []string{"198.51.100.99, 203.0.113.42, 34.120.0.1"},
			cfg:        TrustedProxyConfig{CIDRs: mustPrefixes("169.254.0.0/16"), Hops: 1},
			want:       "203.0.113.42",
		},
		{
			name:       "configurable hop count across multiple xff headers",
			remoteAddr: "169.254.1.1:8080",
			xffHeaders: []string{"198.51.100.99, 203.0.113.42", "34.120.0.1"},
			cfg:        TrustedProxyConfig{CIDRs: mustPrefixes("169.254.0.0/16"), Hops: 1},
			want:       "203.0.113.42",
		},
		{
			name:       "all xff entries trusted falls back to remote addr",
			remoteAddr: "10.0.0.1:8080",
			xffHeaders: []string{"10.0.0.3, 10.0.0.2"},
			cfg:        TrustedProxyConfig{CIDRs: mustPrefixes("10.0.0.0/8")},
			want:       "10.0.0.1",
		},
		{
			name:       "hops exceeds xff entries falls back to remote addr",
			remoteAddr: "10.0.0.1:8080",
			xffHeaders: []string{"203.0.113.42, 34.120.0.1"},
			cfg:        TrustedProxyConfig{CIDRs: mustPrefixes("10.0.0.0/8"), Hops: 2},
			want:       "10.0.0.1",
		},
		{
			name:       "ipv4-mapped ipv6 remote addr and xff normalized",
			remoteAddr: "[::ffff:10.0.0.1]:8080",
			xffHeaders: []string{"::ffff:203.0.113.7"},
			cfg:        TrustedProxyConfig{CIDRs: mustPrefixes("10.0.0.0/8")},
			want:       "203.0.113.7",
		},
		{
			name:       "malformed xff from trusted proxy falls back to remote addr",
			remoteAddr: "10.0.0.1:8080",
			xffHeaders: []string{"not-an-ip, also-bad"},
			cfg:        TrustedProxyConfig{CIDRs: mustPrefixes("10.0.0.0/8")},
			want:       "10.0.0.1",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/weather", nil)
			req.RemoteAddr = tc.remoteAddr
			for _, h := range tc.xffHeaders {
				req.Header.Add("X-Forwarded-For", h)
			}
			if got := ExtractClientIPWithConfig(req, tc.cfg); got != tc.want {
				t.Errorf("ExtractClientIPWithConfig(remote=%q, xff=%v, cfg=%+v) = %q, want %q", tc.remoteAddr, tc.xffHeaders, tc.cfg, got, tc.want)
			}
		})
	}
}

type stubPresetsRepo struct{}

func (stubPresetsRepo) GetPresets(context.Context) ([]database.Location, error) {
	return []database.Location{}, nil
}

func TestMountAPIRoutes_EnforcesRateLimitAgainstXFFSpoofing(t *testing.T) {
	h := &Handler{DB: stubPresetsRepo{}}

	t.Run("dual XFF headers from trusted proxy rate-limited by rightmost client IP", func(t *testing.T) {
		r := chi.NewRouter()
		cleanup := MountAPIRoutes(r, h, APIRouteOptions{
			WeatherRatePerMin:    6,
			WeatherRateBurst:     2,
			PresetsRatePerMin:    6,
			PresetsRateBurst:     2,
			MaxConcurrentWeather: 10,
			TrustedProxyCIDRs:    []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")},
		})
		defer cleanup()

		okCount := 0
		tooManyCount := 0
		for i := range 5 {
			req := httptest.NewRequest(http.MethodGet, "/api/presets", nil)
			req.RemoteAddr = "10.0.0.1:8080"
			req.Header.Add("X-Forwarded-For", fmt.Sprintf("203.0.113.%d", i+1))
			req.Header.Add("X-Forwarded-For", "198.51.100.10")
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			switch rec.Code {
			case http.StatusOK:
				okCount++
			case http.StatusTooManyRequests:
				tooManyCount++
			default:
				t.Fatalf("request %d unexpected status = %d", i+1, rec.Code)
			}
		}
		if okCount > 2 || tooManyCount < 3 {
			t.Errorf("dual XFF headers: got %d HTTP 200 and %d HTTP 429, want <=2 200 and >=3 429", okCount, tooManyCount)
		}
	})

	t.Run("direct untrusted peer rotating XFF header rate-limited by RemoteAddr", func(t *testing.T) {
		r := chi.NewRouter()
		cleanup := MountAPIRoutes(r, h, APIRouteOptions{
			WeatherRatePerMin:    6,
			WeatherRateBurst:     2,
			PresetsRatePerMin:    6,
			PresetsRateBurst:     2,
			MaxConcurrentWeather: 10,
			TrustedProxyCIDRs:    []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")},
		})
		defer cleanup()

		okCount := 0
		tooManyCount := 0
		for i := range 5 {
			req := httptest.NewRequest(http.MethodGet, "/api/presets", nil)
			req.RemoteAddr = "127.0.0.1:54321"
			req.Header.Add("X-Forwarded-For", fmt.Sprintf("203.0.113.%d", 10+i))
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			switch rec.Code {
			case http.StatusOK:
				okCount++
			case http.StatusTooManyRequests:
				tooManyCount++
			default:
				t.Fatalf("request %d unexpected status = %d", i+1, rec.Code)
			}
		}
		if okCount > 2 || tooManyCount < 3 {
			t.Errorf("direct untrusted peer: got %d HTTP 200 and %d HTTP 429, want <=2 200 and >=3 429", okCount, tooManyCount)
		}
	})
}

func TestIPRateLimiter_BurstEvictionAndTTL(t *testing.T) {
	var mu sync.Mutex
	current := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	now := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return current
	}
	advance := func(d time.Duration) {
		mu.Lock()
		current = current.Add(d)
		mu.Unlock()
	}

	rl := NewIPRateLimiter(RateLimitConfig{
		RequestsPerMin:  6,
		Burst:           2,
		TTL:             time.Minute,
		CleanupInterval: time.Hour,
		MaxEntries:      2,
		Now:             now,
	})
	defer rl.Close()

	// Burst of 2 allowed, 3rd rejected.
	if !rl.Allow("203.0.113.1") || !rl.Allow("203.0.113.1") {
		t.Fatal("IPRateLimiter.Allow(203.0.113.1) rejected within burst=2")
	}
	if rl.Allow("203.0.113.1") {
		t.Fatal("IPRateLimiter.Allow(203.0.113.1) allowed 3rd request over burst=2")
	}

	// Fill capacity with a second IP, then insert a third to evict LRU (203.0.113.1).
	if !rl.Allow("203.0.113.2") {
		t.Fatal("IPRateLimiter.Allow(203.0.113.2) rejected first request")
	}
	if !rl.Allow("203.0.113.3") {
		t.Fatal("IPRateLimiter.Allow(203.0.113.3) rejected first request")
	}

	rl.mu.Lock()
	gotLen := len(rl.entries)
	_, hasEvicted := rl.entries["203.0.113.1"]
	rl.mu.Unlock()
	if gotLen != 2 {
		t.Fatalf("IPRateLimiter len(entries) = %d, want 2", gotLen)
	}
	if hasEvicted {
		t.Error("IPRateLimiter failed to evict LRU entry 203.0.113.1 at MaxEntries=2")
	}

	// Advance past TTL and verify expired entries are evicted on next lookup.
	advance(2 * time.Minute)
	rl.Allow("203.0.113.4")
	rl.mu.Lock()
	gotLenAfterTTL := len(rl.entries)
	rl.mu.Unlock()
	if gotLenAfterTTL != 1 {
		t.Errorf("IPRateLimiter len(entries) after TTL = %d, want 1", gotLenAfterTTL)
	}
}

func TestIPRateLimiter_MiddlewareReturns429WithSecurityHeaders(t *testing.T) {
	rl := NewIPRateLimiter(RateLimitConfig{
		RequestsPerMin: 6,
		Burst:          1,
	})
	defer rl.Close()

	handler := rl.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	req1 := httptest.NewRequest(http.MethodGet, "/api/weather", nil)
	req1.RemoteAddr = "198.51.100.1:1234"
	rec1 := httptest.NewRecorder()
	handler.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("first request status = %d, want 200", rec1.Code)
	}

	req2 := httptest.NewRequest(http.MethodGet, "/api/weather", nil)
	req2.RemoteAddr = "198.51.100.1:1234"
	rec2 := httptest.NewRecorder()
	handler.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusTooManyRequests {
		t.Fatalf("second request status = %d, want 429", rec2.Code)
	}
	if rec2.Header().Get("Retry-After") == "" {
		t.Error("429 response missing Retry-After header")
	}
	if rec2.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Errorf("429 response ACAO = %q, want *", rec2.Header().Get("Access-Control-Allow-Origin"))
	}
}

func TestConcurrencyLimit(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var active atomic.Int32

	mw := ConcurrencyLimit(1)
	handler := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		active.Add(1)
		close(started)
		<-release
		w.WriteHeader(http.StatusOK)
	}))

	var wg sync.WaitGroup
	wg.Add(1)
	rec1 := httptest.NewRecorder()
	go func() {
		defer wg.Done()
		handler.ServeHTTP(rec1, httptest.NewRequest(http.MethodGet, "/api/weather", nil))
	}()

	<-started

	rec2 := httptest.NewRecorder()
	handler.ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/api/weather", nil))
	if rec2.Code != http.StatusTooManyRequests {
		t.Fatalf("second concurrent request status = %d, want 429", rec2.Code)
	}
	if rec2.Header().Get("Retry-After") != "5" {
		t.Errorf("429 concurrency Retry-After = %q, want 5", rec2.Header().Get("Retry-After"))
	}

	close(release)
	wg.Wait()

	if rec1.Code != http.StatusOK {
		t.Fatalf("first concurrent request status = %d, want 200", rec1.Code)
	}
	if active.Load() != 1 {
		t.Errorf("active handler count = %d, want 1", active.Load())
	}
}
