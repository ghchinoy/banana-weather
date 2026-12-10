package api

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/time/rate"
)

func TestExtractClientIP(t *testing.T) {
	cases := []struct {
		name       string
		xff        []string
		remoteAddr string
		want       string
	}{
		{
			name:       "uses rightmost X-Forwarded-For entry ignoring spoofed leftmost",
			xff:        []string{"1.2.3.4, 198.51.100.42"},
			remoteAddr: "10.0.0.1:12345",
			want:       "198.51.100.42",
		},
		{
			name:       "handles multiple X-Forwarded-For header lines",
			xff:        []string{"1.2.3.4", "203.0.113.9"},
			remoteAddr: "10.0.0.1:12345",
			want:       "203.0.113.9",
		},
		{
			name:       "ignores trailing empty entries in X-Forwarded-For",
			xff:        []string{"1.2.3.4, 198.51.100.7,  "},
			remoteAddr: "10.0.0.1:12345",
			want:       "198.51.100.7",
		},
		{
			name:       "falls back to RemoteAddr host without port",
			remoteAddr: "192.0.2.10:54321",
			want:       "192.0.2.10",
		},
		{
			name:       "falls back to IPv6 RemoteAddr host",
			remoteAddr: "[::1]:54321",
			want:       "::1",
		},
		{
			name:       "falls back to bare RemoteAddr without port",
			remoteAddr: "192.0.2.15",
			want:       "192.0.2.15",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/weather", nil)
			req.RemoteAddr = tc.remoteAddr
			for _, v := range tc.xff {
				req.Header.Add("X-Forwarded-For", v)
			}
			if got := ExtractClientIP(req); got != tc.want {
				t.Errorf("ExtractClientIP() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestIPRateLimiter_BurstAndRetryAfter(t *testing.T) {
	rl := NewIPRateLimiter(IPRateLimiterOptions{
		Rate:  rate.Limit(0.1), // 1 req per 10s
		Burst: 3,
	})
	defer rl.Close()

	var downstreamCalls atomic.Int32
	handler := rl.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		downstreamCalls.Add(1)
		w.WriteHeader(http.StatusOK)
	}))

	// First 3 requests from IP A succeed; 4th is rate-limited with 429 and Retry-After.
	for i := 0; i < 4; i++ {
		req := httptest.NewRequest(http.MethodGet, "/api/weather", nil)
		req.Header.Set("X-Forwarded-For", fmt.Sprintf("spoof-%d, 198.51.100.1", i))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if i < 3 {
			if rec.Code != http.StatusOK {
				t.Fatalf("request %d status = %d, want 200", i, rec.Code)
			}
		} else {
			if rec.Code != http.StatusTooManyRequests {
				t.Fatalf("request %d status = %d, want 429", i, rec.Code)
			}
			if retry := rec.Header().Get("Retry-After"); retry == "" {
				t.Error("expected Retry-After header on 429 response")
			}
		}
	}

	if got := downstreamCalls.Load(); got != 3 {
		t.Errorf("downstream called %d times, want 3", got)
	}

	// A different real client IP should still be allowed.
	reqB := httptest.NewRequest(http.MethodGet, "/api/weather", nil)
	reqB.Header.Set("X-Forwarded-For", "198.51.100.2")
	recB := httptest.NewRecorder()
	handler.ServeHTTP(recB, reqB)
	if recB.Code != http.StatusOK {
		t.Errorf("distinct IP status = %d, want 200", recB.Code)
	}
}

func TestIPRateLimiter_BoundedMapAndTTLEviction(t *testing.T) {
	now := time.Now()
	rl := NewIPRateLimiter(IPRateLimiterOptions{
		Rate:            rate.Limit(1),
		Burst:           1,
		TTL:             1 * time.Minute,
		CleanupInterval: 1 * time.Hour,
		MaxEntries:      5,
	})
	defer rl.Close()
	rl.now = func() time.Time { return now }

	for i := 0; i < 20; i++ {
		now = now.Add(1 * time.Second)
		rl.getLimiter(fmt.Sprintf("203.0.113.%d", i))
	}

	rl.mu.Lock()
	size := len(rl.limiters)
	rl.mu.Unlock()
	if size > 5 {
		t.Fatalf("limiters map size = %d, want <= 5", size)
	}

	// Advance past TTL and evict.
	now = now.Add(2 * time.Minute)
	rl.evictExpired()

	rl.mu.Lock()
	afterEvict := len(rl.limiters)
	rl.mu.Unlock()
	if afterEvict != 0 {
		t.Fatalf("limiters map size after TTL eviction = %d, want 0", afterEvict)
	}
}

func TestConcurrencyLimit(t *testing.T) {
	started := make(chan struct{}, 2)
	release := make(chan struct{})

	handler := ConcurrencyLimit(2)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started <- struct{}{}
		<-release
		w.WriteHeader(http.StatusOK)
	}))

	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req := httptest.NewRequest(http.MethodGet, "/api/weather", nil)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Errorf("in-flight request status = %d, want 200", rec.Code)
			}
		}()
	}

	// Wait for both slots to be occupied.
	<-started
	<-started

	// 3rd concurrent request must be rejected immediately with 429 and Retry-After.
	req3 := httptest.NewRequest(http.MethodGet, "/api/weather", nil)
	rec3 := httptest.NewRecorder()
	handler.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusTooManyRequests {
		t.Fatalf("3rd concurrent request status = %d, want 429", rec3.Code)
	}
	if rec3.Header().Get("Retry-After") == "" {
		t.Error("expected Retry-After header on concurrency limit rejection")
	}

	close(release)
	wg.Wait()

	// After slots are freed, a subsequent request succeeds.
	req4 := httptest.NewRequest(http.MethodGet, "/api/weather", nil)
	rec4 := httptest.NewRecorder()
	handler.ServeHTTP(rec4, req4)
	if rec4.Code != http.StatusOK {
		t.Errorf("post-release request status = %d, want 200", rec4.Code)
	}
}

func TestOptionalAuthMiddleware(t *testing.T) {
	okHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	t.Run("disabled when token is empty", func(t *testing.T) {
		h := OptionalAuthMiddleware("")(okHandler)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/weather", nil))
		if rec.Code != http.StatusOK {
			t.Errorf("status = %d, want 200", rec.Code)
		}
	})

	t.Run("enforces token when configured", func(t *testing.T) {
		h := OptionalAuthMiddleware("top-secret")(okHandler)

		// Missing token -> 401
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/weather", nil))
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("missing token status = %d, want 401", rec.Code)
		}

		// Wrong token -> 401
		reqWrong := httptest.NewRequest(http.MethodGet, "/api/weather", nil)
		reqWrong.Header.Set("Authorization", "Bearer wrong")
		recWrong := httptest.NewRecorder()
		h.ServeHTTP(recWrong, reqWrong)
		if recWrong.Code != http.StatusUnauthorized {
			t.Errorf("wrong token status = %d, want 401", recWrong.Code)
		}

		// Valid Bearer token -> 200
		reqBearer := httptest.NewRequest(http.MethodGet, "/api/weather", nil)
		reqBearer.Header.Set("Authorization", "Bearer top-secret")
		recBearer := httptest.NewRecorder()
		h.ServeHTTP(recBearer, reqBearer)
		if recBearer.Code != http.StatusOK {
			t.Errorf("valid Bearer status = %d, want 200", recBearer.Code)
		}

		// Valid X-API-Key -> 200
		reqKey := httptest.NewRequest(http.MethodGet, "/api/weather", nil)
		reqKey.Header.Set("X-API-Key", "top-secret")
		recKey := httptest.NewRecorder()
		h.ServeHTTP(recKey, reqKey)
		if recKey.Code != http.StatusOK {
			t.Errorf("valid X-API-Key status = %d, want 200", recKey.Code)
		}

		// Valid X-Firebase-AppCheck -> 200
		reqAppCheck := httptest.NewRequest(http.MethodGet, "/api/weather", nil)
		reqAppCheck.Header.Set("X-Firebase-AppCheck", "top-secret")
		recAppCheck := httptest.NewRecorder()
		h.ServeHTTP(recAppCheck, reqAppCheck)
		if recAppCheck.Code != http.StatusOK {
			t.Errorf("valid X-Firebase-AppCheck status = %d, want 200", recAppCheck.Code)
		}
	})
}
