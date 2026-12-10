package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"banana-weather/pkg/database"
	"banana-weather/pkg/weather"

	"github.com/go-chi/chi/v5"
)

// -- Minimal fakes implementing the exported weather interfaces --
// These mirror the fakes in pkg/weather/service_test.go, which are not
// importable from the api package.

type fakeMaps struct {
	resolvedCity string
	err          error
}

func (f *fakeMaps) GetReverseGeocoding(ctx context.Context, lat, lng float64) (string, error) {
	return f.resolvedCity, f.err
}
func (f *fakeMaps) GetCityLocation(ctx context.Context, city string) (string, float64, float64, error) {
	return f.resolvedCity, 0, 0, f.err
}

type fakeGenAI struct {
	imageBase64 string
	videoURI    string
	err         error
	imageCalls  int
	videoCalls  int
}

func (f *fakeGenAI) GenerateImage(ctx context.Context, city, extra string, mode int) (string, error) {
	f.imageCalls++
	return f.imageBase64, f.err
}
func (f *fakeGenAI) GenerateVideo(ctx context.Context, inputURI, prompt string) (string, error) {
	f.videoCalls++
	return f.videoURI, f.err
}

type fakeStorage struct {
	publicURL string
	gsURI     string
	err       error
}

func (f *fakeStorage) UploadImage(ctx context.Context, data, name string) (string, string, error) {
	return f.gsURI, f.publicURL, f.err
}

type fakeDB struct {
	loc *database.Location
	err error
}

func (f *fakeDB) GetLocation(ctx context.Context, id string) (*database.Location, error) {
	return f.loc, f.err
}
func (f *fakeDB) UpsertLocation(ctx context.Context, loc database.Location) error {
	return nil
}

// sseEvent is a single parsed Server-Sent Event.
type sseEvent struct {
	event string
	data  string
}

// parseSSE parses an event-stream body into an ordered slice of events.
// It expects the "event: <name>\ndata: <payload>\n\n" framing used by the handler.
func parseSSE(t *testing.T, body string) []sseEvent {
	t.Helper()
	var events []sseEvent
	for _, block := range strings.Split(strings.TrimSpace(body), "\n\n") {
		block = strings.TrimSpace(block)
		if block == "" {
			continue
		}
		var ev sseEvent
		for _, line := range strings.Split(block, "\n") {
			switch {
			case strings.HasPrefix(line, "event: "):
				ev.event = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: "):
				ev.data = strings.TrimPrefix(line, "data: ")
			default:
				t.Fatalf("unexpected SSE line (bad framing): %q", line)
			}
		}
		events = append(events, ev)
	}
	return events
}

func eventNames(events []sseEvent) []string {
	names := make([]string, len(events))
	for i, e := range events {
		names[i] = e.event
	}
	return names
}

// containsInOrder reports whether want appears as a subsequence of got.
func containsInOrder(got, want []string) bool {
	i := 0
	for _, g := range got {
		if i < len(want) && g == want[i] {
			i++
		}
	}
	return i == len(want)
}

// firstEvent returns the first event with the given name.
func firstEvent(events []sseEvent, name string) (sseEvent, bool) {
	for _, e := range events {
		if e.event == name {
			return e, true
		}
	}
	return sseEvent{}, false
}

func TestHandleGetWeather_CacheMiss_SSEStream(t *testing.T) {
	genai := &fakeGenAI{imageBase64: "base64data", videoURI: "gs://bucket/video.mp4"}
	svc := weather.NewService(
		&fakeMaps{resolvedCity: "London, UK"},
		genai,
		&fakeStorage{publicURL: "http://storage/image.png", gsURI: "gs://bucket/image.png"},
		&fakeDB{err: fmt.Errorf("not found")}, // cache miss
	)
	h := &Handler{Weather: svc}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/weather?city=London", nil)

	h.HandleGetWeather(rec, req)

	if got := rec.Header().Get("Content-Type"); got != "text/event-stream" {
		t.Fatalf("Content-Type = %q, want text/event-stream", got)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-cache" {
		t.Fatalf("Cache-Control = %q, want no-cache", got)
	}

	events := parseSSE(t, rec.Body.String())
	if len(events) == 0 {
		t.Fatal("HandleGetWeather(city=London) emitted 0 SSE events, want >= 1")
	}

	names := eventNames(events)
	// Cache-miss should drive the full flow: image result then video.
	if !containsInOrder(names, []string{"status", "result", "video"}) {
		t.Fatalf("HandleGetWeather(city=London) event sequence = %v, want subsequence [status result video]", names)
	}

	// The result event carries a JSON WeatherResponse for the generated image.
	result, ok := firstEvent(events, "result")
	if !ok {
		t.Fatalf("HandleGetWeather(city=London) missing result event in sequence %v", names)
	}
	var resp weather.WeatherResponse
	if err := json.Unmarshal([]byte(result.data), &resp); err != nil {
		t.Fatalf("HandleGetWeather(city=London) result data is not valid JSON WeatherResponse: %v (data=%q)", err, result.data)
	}
	if resp.City != "London, UK" {
		t.Errorf("HandleGetWeather(city=London) result city = %q, want %q", resp.City, "London, UK")
	}
	if resp.ImageBase64 != "base64data" {
		t.Errorf("HandleGetWeather(city=London) result image_base64 = %q, want %q", resp.ImageBase64, "base64data")
	}

	// The video event carries the public HTTPS URL derived from the gs:// URI.
	video, ok := firstEvent(events, "video")
	if !ok {
		t.Fatalf("HandleGetWeather(city=London) missing video event in sequence %v", names)
	}
	if want := "https://storage.googleapis.com/bucket/video.mp4"; video.data != want {
		t.Errorf("HandleGetWeather(city=London) video data = %q, want %q", video.data, want)
	}

	if genai.imageCalls != 1 {
		t.Errorf("GenerateImage called %d times, want 1", genai.imageCalls)
	}
	if genai.videoCalls != 1 {
		t.Errorf("GenerateVideo called %d times, want 1", genai.videoCalls)
	}
}

func TestHandleGetWeather_CacheHit_SkipsGeneration(t *testing.T) {
	genai := &fakeGenAI{}
	svc := weather.NewService(
		&fakeMaps{resolvedCity: "Paris, France"},
		genai,
		&fakeStorage{},
		&fakeDB{loc: &database.Location{
			ID:          "paris_france",
			Name:        "Paris, France",
			ImageURL:    "http://cached/image.png",
			VideoURL:    "https://storage.googleapis.com/bucket/cached.mp4",
			LastUpdated: time.Now(), // fresh -> cache hit
		}},
	)
	h := &Handler{Weather: svc}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/weather?city=Paris", nil)

	h.HandleGetWeather(rec, req)

	if got := rec.Header().Get("Content-Type"); got != "text/event-stream" {
		t.Fatalf("Content-Type = %q, want text/event-stream", got)
	}

	events := parseSSE(t, rec.Body.String())
	names := eventNames(events)

	result, ok := firstEvent(events, "result")
	if !ok {
		t.Fatalf("HandleGetWeather(city=Paris) missing result event in sequence %v", names)
	}
	var resp weather.WeatherResponse
	if err := json.Unmarshal([]byte(result.data), &resp); err != nil {
		t.Fatalf("HandleGetWeather(city=Paris) result data is not valid JSON WeatherResponse: %v (data=%q)", err, result.data)
	}
	if resp.ImageURL != "http://cached/image.png" {
		t.Errorf("HandleGetWeather(city=Paris) result image_url = %q, want %q", resp.ImageURL, "http://cached/image.png")
	}

	// Cache hit must serve the cached video and never invoke generation.
	if _, ok := firstEvent(events, "video"); !ok {
		t.Errorf("HandleGetWeather(city=Paris) missing cached video event in sequence %v", names)
	}
	if genai.imageCalls != 0 {
		t.Errorf("GenerateImage called %d times on cache hit, want 0", genai.imageCalls)
	}
	if genai.videoCalls != 0 {
		t.Errorf("GenerateVideo called %d times on cache hit, want 0", genai.videoCalls)
	}
}

func TestSanitizeSSEField_StripsCRLF(t *testing.T) {
	got := sanitizeSSEField("London\r\nevent: injected\ndata: payload")
	want := "London  event: injected data: payload"
	if got != want {
		t.Errorf("sanitizeSSEField(multiline) = %q, want %q", got, want)
	}
}

type slowGenAI struct {
	delay time.Duration
}

func (s *slowGenAI) GenerateImage(ctx context.Context, city, extra string, mode int) (string, error) {
	select {
	case <-time.After(s.delay):
		return "base64", nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (s *slowGenAI) GenerateVideo(ctx context.Context, inputURI, prompt string) (string, error) {
	return "", nil
}

func TestHandleGetWeather_EnforcesRequestDeadline(t *testing.T) {
	svc := weather.NewService(
		&fakeMaps{resolvedCity: "Berlin, Germany"},
		&slowGenAI{delay: 5 * time.Second},
		&fakeStorage{},
		&fakeDB{err: fmt.Errorf("not found")},
	)
	h := &Handler{
		Weather:        svc,
		WeatherTimeout: 60 * time.Millisecond,
	}

	start := time.Now()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/weather?city=Berlin", nil)
	h.HandleGetWeather(rec, req)
	elapsed := time.Since(start)

	if elapsed > 1*time.Second {
		t.Fatalf("HandleGetWeather took %v, expected cancellation near 60ms deadline", elapsed)
	}

	events := parseSSE(t, rec.Body.String())
	errEv, ok := firstEvent(events, "error")
	if !ok {
		t.Fatalf("expected error SSE event on deadline exceeded, got events %v", eventNames(events))
	}
	if errEv.data != "Request timed out." {
		t.Errorf("error event = %q, want %q", errEv.data, "Request timed out.")
	}
}

type trackingMaps struct {
	calls atomic.Int32
	delay time.Duration
}

func (m *trackingMaps) GetReverseGeocoding(ctx context.Context, lat, lng float64) (string, error) {
	m.calls.Add(1)
	return "Coord City", nil
}

func (m *trackingMaps) GetCityLocation(ctx context.Context, city string) (string, float64, float64, error) {
	m.calls.Add(1)
	if m.delay > 0 {
		time.Sleep(m.delay)
	}
	return city + ", USA", 0, 0, nil
}

type trackingGenAI struct {
	imageCalls atomic.Int32
	videoCalls atomic.Int32
	delay      time.Duration
}

func (g *trackingGenAI) GenerateImage(ctx context.Context, city, extra string, mode int) (string, error) {
	g.imageCalls.Add(1)
	if g.delay > 0 {
		time.Sleep(g.delay)
	}
	return "img-b64", nil
}

func (g *trackingGenAI) GenerateVideo(ctx context.Context, inputURI, prompt string) (string, error) {
	g.videoCalls.Add(1)
	if g.delay > 0 {
		time.Sleep(g.delay)
	}
	return "gs://bucket/video.mp4", nil
}

type trackingStorage struct {
	uploadCalls atomic.Int32
}

func (s *trackingStorage) UploadImage(ctx context.Context, data, name string) (string, string, error) {
	s.uploadCalls.Add(1)
	return "gs://bucket/img.png", "https://storage.googleapis.com/bucket/img.png", nil
}

type trackingDB struct {
	mu          sync.RWMutex
	locs        map[string]database.Location
	getCalls    atomic.Int32
	presetCalls atomic.Int32
}

func (d *trackingDB) GetLocation(ctx context.Context, id string) (*database.Location, error) {
	d.getCalls.Add(1)
	d.mu.RLock()
	defer d.mu.RUnlock()
	if loc, ok := d.locs[id]; ok {
		c := loc
		return &c, nil
	}
	return nil, fmt.Errorf("not found")
}

func (d *trackingDB) UpsertLocation(ctx context.Context, loc database.Location) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.locs == nil {
		d.locs = make(map[string]database.Location)
	}
	d.locs[loc.ID] = loc
	return nil
}

func (d *trackingDB) GetPresets(ctx context.Context) ([]database.Location, error) {
	d.presetCalls.Add(1)
	return []database.Location{{ID: "tokyo", Name: "Tokyo, Japan"}}, nil
}

func TestAPIRoutes_TwoPhaseDeduplicationAndRateLimitProof(t *testing.T) {
	mapsSvc := &trackingMaps{delay: 20 * time.Millisecond}
	genaiSvc := &trackingGenAI{delay: 40 * time.Millisecond}
	storageSvc := &trackingStorage{}
	dbSvc := &trackingDB{}

	weatherSvc := weather.NewService(mapsSvc, genaiSvc, storageSvc, dbSvc)
	h := &Handler{
		DB:             dbSvc,
		Weather:        weatherSvc,
		WeatherTimeout: 10 * time.Second,
	}

	r := chi.NewRouter()
	cleanup := MountAPIRoutes(r, h, DefaultRouteOptions())
	defer cleanup()

	ts := httptest.NewServer(r)
	defer ts.Close()
	client := ts.Client()

	// Phase 1: 10 concurrent unauthenticated requests for the same uncached city
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, err := client.Get(ts.URL + "/api/weather?city=Austin")
			if err != nil {
				t.Errorf("Phase 1 GET failed: %v", err)
				return
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
		}()
	}
	wg.Wait()

	if img := genaiSvc.imageCalls.Load(); img != 1 {
		t.Errorf("Phase 1 GenerateImage calls = %d, want 1", img)
	}
	if vid := genaiSvc.videoCalls.Load(); vid != 1 {
		t.Errorf("Phase 1 GenerateVideo calls = %d, want 1", vid)
	}
	if up := storageSvc.uploadCalls.Load(); up != 1 {
		t.Errorf("Phase 1 UploadImage calls = %d, want 1", up)
	}

	// Reset counters for Phase 2 (burst for a fresh client IP)
	mapsSvc.calls.Store(0)
	genaiSvc.imageCalls.Store(0)
	genaiSvc.videoCalls.Store(0)
	storageSvc.uploadCalls.Store(0)
	dbSvc.getCalls.Store(0)

	// Phase 2: 10 rapid sequential requests for distinct cities from a single IP
	const burstLimit = 5
	var okCount, rateLimitedCount int
	for i := 0; i < 10; i++ {
		req, _ := http.NewRequest(http.MethodGet, fmt.Sprintf("%s/api/weather?city=City%d", ts.URL, i), nil)
		req.Header.Set("X-Forwarded-For", "198.51.100.99")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("Phase 2 GET %d failed: %v", i, err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()

		switch resp.StatusCode {
		case http.StatusOK:
			okCount++
		case http.StatusTooManyRequests:
			rateLimitedCount++
			if resp.Header.Get("Retry-After") == "" {
				t.Errorf("Phase 2 request %d missing Retry-After header", i)
			}
		default:
			t.Errorf("Phase 2 request %d unexpected status %d", i, resp.StatusCode)
		}
	}

	if okCount != burstLimit {
		t.Errorf("Phase 2 200 OK count = %d, want %d", okCount, burstLimit)
	}
	if rateLimitedCount != 10-burstLimit {
		t.Errorf("Phase 2 429 Too Many Requests count = %d, want %d", rateLimitedCount, 10-burstLimit)
	}
	// Verify rate-limited requests never invoked paid downstream services.
	if got := mapsSvc.calls.Load(); got != burstLimit {
		t.Errorf("Phase 2 Maps calls = %d, want %d (excess must not reach Maps)", got, burstLimit)
	}
	if got := genaiSvc.imageCalls.Load(); got != burstLimit {
		t.Errorf("Phase 2 GenerateImage calls = %d, want %d (excess must not reach GenAI)", got, burstLimit)
	}
	if got := storageSvc.uploadCalls.Load(); got != burstLimit {
		t.Errorf("Phase 2 UploadImage calls = %d, want %d (excess must not reach Storage)", got, burstLimit)
	}

	// Verify /api/presets has a higher burst allowance than /api/weather.
	for i := 0; i < 10; i++ {
		req, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/presets", nil)
		req.Header.Set("X-Forwarded-For", "198.51.100.99")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("presets GET %d failed: %v", i, err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("presets request %d status = %d, want 200 (more lenient than /api/weather)", i, resp.StatusCode)
		}
	}
}
