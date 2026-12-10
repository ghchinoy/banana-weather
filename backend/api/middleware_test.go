package api

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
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
			name:       "cloud run rightmost xff entry wins over spoofed left entry",
			remoteAddr: "10.0.0.1:8080",
			xff:        "198.51.100.99, 203.0.113.42",
			want:       "203.0.113.42",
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
