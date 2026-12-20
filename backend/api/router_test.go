package api

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"banana-weather/pkg/database"
	"banana-weather/pkg/weather"

	"github.com/go-chi/chi/v5"
)

type echoFakeMaps struct{}

func (e *echoFakeMaps) GetReverseGeocoding(ctx context.Context, lat, lng float64) (string, error) {
	return fmt.Sprintf("%.2f,%.2f", lat, lng), nil
}

func (e *echoFakeMaps) GetCityLocation(ctx context.Context, city string) (string, float64, float64, error) {
	return city, 0, 0, nil
}

type blockingTrackingGenAI struct {
	startedCh chan string
	releaseCh chan struct{}
	ignoreCtx bool

	current  atomic.Int32
	peak     atomic.Int32
	canceled atomic.Int32
	total    atomic.Int32
}

func (g *blockingTrackingGenAI) updatePeak(cur int32) {
	for {
		prev := g.peak.Load()
		if cur <= prev {
			return
		}
		if g.peak.CompareAndSwap(prev, cur) {
			return
		}
	}
}

func (g *blockingTrackingGenAI) GenerateImage(ctx context.Context, city, extra string, mode int) (string, error) {
	g.total.Add(1)
	cur := g.current.Add(1)
	g.updatePeak(cur)
	defer g.current.Add(-1)

	if g.startedCh != nil {
		g.startedCh <- city
	}

	if g.ignoreCtx {
		<-g.releaseCh
		return "img-base64", nil
	}

	select {
	case <-ctx.Done():
		g.canceled.Add(1)
		return "", ctx.Err()
	case <-g.releaseCh:
		return "img-base64", nil
	}
}

func (g *blockingTrackingGenAI) GenerateVideo(ctx context.Context, inputURI, prompt string) (string, error) {
	return "gs://bucket/video.mp4", nil
}

func TestMountAPIRoutes_DisconnectingClientsBoundedAndOrphansCanceled(t *testing.T) {
	const maxConcurrent = 2

	genai := &blockingTrackingGenAI{
		startedCh: make(chan string, 10),
		releaseCh: make(chan struct{}),
	}
	defer close(genai.releaseCh)

	svc := weather.NewService(
		&echoFakeMaps{},
		genai,
		&fakeStorage{publicURL: "http://storage/img.png", gsURI: "gs://bucket/img.png"},
		&fakeDB{err: database.ErrNotFound},
	)
	h := &Handler{Weather: svc}

	r := chi.NewRouter()
	cleanup := MountAPIRoutes(r, h, APIRouteOptions{
		WeatherRatePerMin:    600,
		WeatherRateBurst:     20,
		PresetsRatePerMin:    60,
		PresetsRateBurst:     10,
		MaxConcurrentWeather: maxConcurrent,
	})
	defer cleanup()

	srv := httptest.NewServer(r)
	defer srv.Close()

	client := srv.Client()

	for i := 1; i <= 5; i++ {
		reqCtx, cancel := context.WithCancel(t.Context())
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, fmt.Sprintf("%s/api/weather?city=City%d", srv.URL, i), nil)
		if err != nil {
			cancel()
			t.Fatalf("NewRequest(City%d) error: %v", i, err)
		}
		req.Header.Set("X-Forwarded-For", "198.51.100.10")

		respCh := make(chan *http.Response, 1)
		errCh := make(chan error, 1)
		go func() {
			resp, err := client.Do(req)
			if err != nil {
				errCh <- err
				return
			}
			respCh <- resp
		}()

		select {
		case <-genai.startedCh:
		case err := <-errCh:
			cancel()
			t.Fatalf("request City%d failed before GenerateImage started: %v", i, err)
		case <-time.After(2 * time.Second):
			cancel()
			t.Fatalf("timed out waiting for City%d GenerateImage to start", i)
		}

		cancel()
		select {
		case resp := <-respCh:
			_ = resp.Body.Close()
		case <-errCh:
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for City%d client.Do to unwind", i)
		}

		// Wait briefly for server-side disconnect propagation and orphan cancellation.
		time.Sleep(100 * time.Millisecond)
	}

	if peak := genai.peak.Load(); peak > maxConcurrent {
		t.Errorf("peakConcurrent = %d, want <= %d", peak, maxConcurrent)
	}
	if active := genai.current.Load(); active != 0 {
		t.Errorf("activeAfterDisconnects = %d, want 0", active)
	}
	if canceled := genai.canceled.Load(); canceled != 5 {
		t.Errorf("canceled orphaned flights = %d, want 5", canceled)
	}
}

func TestMountAPIRoutes_FlightCapEnforcedEvenAfterClientDisconnects(t *testing.T) {
	const maxConcurrent = 2

	// Simulate slow-to-unwind GenAI calls that remain active briefly even after HTTP disconnect.
	genai := &blockingTrackingGenAI{
		startedCh: make(chan string, 10),
		releaseCh: make(chan struct{}),
		ignoreCtx: true,
	}

	svc := weather.NewService(
		&echoFakeMaps{},
		genai,
		&fakeStorage{publicURL: "http://storage/img.png", gsURI: "gs://bucket/img.png"},
		&fakeDB{err: database.ErrNotFound},
	)
	h := &Handler{Weather: svc}

	r := chi.NewRouter()
	cleanup := MountAPIRoutes(r, h, APIRouteOptions{
		WeatherRatePerMin:    600,
		WeatherRateBurst:     20,
		PresetsRatePerMin:    60,
		PresetsRateBurst:     10,
		MaxConcurrentWeather: maxConcurrent,
	})
	defer cleanup()

	srv := httptest.NewServer(r)
	defer srv.Close()

	client := srv.Client()

	// Start 2 flights and disconnect both HTTP clients immediately after GenerateImage starts.
	// This frees the HTTP ConcurrencyLimit middleware slots while the 2 GenAI calls are still active.
	var wg sync.WaitGroup
	for i := 1; i <= 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			reqCtx, cancel := context.WithCancel(t.Context())
			defer cancel()
			req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, fmt.Sprintf("%s/api/weather?city=SlowCity%d", srv.URL, idx), nil)
			if err != nil {
				t.Errorf("NewRequest(SlowCity%d) error: %v", idx, err)
				return
			}
			req.Header.Set("X-Forwarded-For", fmt.Sprintf("203.0.113.%d", idx))
			resp, err := client.Do(req)
			if err == nil {
				_ = resp.Body.Close()
			}
		}(i)
	}

	for range 2 {
		select {
		case <-genai.startedCh:
		case <-time.After(2 * time.Second):
			close(genai.releaseCh)
			t.Fatal("timed out waiting for 2 slow flights to start")
		}
	}

	// Wait a moment for the HTTP handlers to observe disconnects if applicable,
	// then send a 3rd distinct city. Service flight cap must reject it without starting a 3rd GenerateImage.
	resp, err := client.Get(srv.URL + "/api/weather?city=OverflowCity")
	if err != nil {
		close(genai.releaseCh)
		t.Fatalf("GET OverflowCity error: %v", err)
	}
	bodyBytes, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		close(genai.releaseCh)
		t.Fatalf("ReadAll OverflowCity error: %v", err)
	}

	if resp.StatusCode == http.StatusOK {
		events := parseSSE(t, string(bodyBytes))
		errEv, ok := firstEvent(events, "error")
		if !ok || errEv.data != "Server busy. Please try again shortly." {
			t.Errorf("OverflowCity SSE error event = (%v, %q), want (true, %q)", ok, errEv.data, "Server busy. Please try again shortly.")
		}
	} else if resp.StatusCode != http.StatusTooManyRequests {
		t.Errorf("OverflowCity status = %d, want 200 (with SSE error) or 429", resp.StatusCode)
	}

	if peak := genai.peak.Load(); peak > maxConcurrent {
		t.Errorf("peakConcurrent = %d, want <= %d", peak, maxConcurrent)
	}
	if total := genai.total.Load(); total != maxConcurrent {
		t.Errorf("total GenerateImage calls = %d, want %d", total, maxConcurrent)
	}

	close(genai.releaseCh)
	wg.Wait()
}
