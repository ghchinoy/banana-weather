package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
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

func TestHandleGetWeather_PreventsLogInjection(t *testing.T) {
	svc := weather.NewService(
		&fakeMaps{resolvedCity: "Paris, France"},
		&fakeGenAI{},
		&fakeStorage{},
		&fakeDB{loc: &database.Location{
			ID:          "paris_france",
			Name:        "Paris, France",
			ImageURL:    "http://cached/image.png",
			LastUpdated: time.Now(),
		}},
	)
	h := &Handler{Weather: svc}

	origOut := log.Writer()
	t.Cleanup(func() { log.SetOutput(origOut) })

	tests := []struct {
		name          string
		query         string
		forgedPrefix  string
		wantLogSubstr string
	}{
		{
			name:          "newline in city query",
			query:         "/api/weather?city=Paris%0AFORGED_CITY_LOG_ENTRY",
			forgedPrefix:  "FORGED_CITY_LOG_ENTRY",
			wantLogSubstr: `"Paris\nFORGED_CITY_LOG_ENTRY"`,
		},
		{
			name:          "newline in lat query",
			query:         "/api/weather?lat=10%0AFORGED_LAT_LOG_ENTRY&lng=20",
			forgedPrefix:  "FORGED_LAT_LOG_ENTRY",
			wantLogSubstr: `"10\nFORGED_LAT_LOG_ENTRY"`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var logBuf bytes.Buffer
			log.SetOutput(&logBuf)

			rec := httptest.NewRecorder()
			req := httptest.NewRequest("GET", tc.query, nil)
			h.HandleGetWeather(rec, req)

			logs := logBuf.String()
			for _, line := range strings.Split(logs, "\n") {
				if strings.HasPrefix(line, tc.forgedPrefix) {
					t.Fatalf("forged log line injected: %q", line)
				}
			}
			if !strings.Contains(logs, tc.wantLogSubstr) {
				t.Errorf("logs = %q, want quoted substring %q", logs, tc.wantLogSubstr)
			}
		})
	}
}

func TestHandleGetWeather_RejectsOversizedCoordinatesBeforeLogging(t *testing.T) {
	svc := weather.NewService(
		&fakeMaps{resolvedCity: "Paris, France"},
		&fakeGenAI{},
		&fakeStorage{},
		&fakeDB{err: fmt.Errorf("not found")},
	)
	h := &Handler{Weather: svc}

	origOut := log.Writer()
	t.Cleanup(func() { log.SetOutput(origOut) })

	oversized := strings.Repeat("9", 500)
	queries := []string{
		"/api/weather?lat=" + oversized + "&lng=20",
		"/api/weather?lat=10&lng=" + oversized,
		"/api/weather?lat=" + oversized,
	}

	for _, query := range queries {
		var logBuf bytes.Buffer
		log.SetOutput(&logBuf)

		rec := httptest.NewRecorder()
		req := httptest.NewRequest("GET", query, nil)
		h.HandleGetWeather(rec, req)

		if strings.Contains(logBuf.String(), oversized) {
			t.Fatalf("oversized coordinate string was written to logs")
		}

		events := parseSSE(t, rec.Body.String())
		errEv, ok := firstEvent(events, "error")
		if !ok || errEv.data != "Invalid coordinates provided." {
			t.Errorf("error event = (%v, %q), want (true, %q)", ok, errEv.data, "Invalid coordinates provided.")
		}
	}
}

func TestHandleGetWeather_PreservesUnicodeCityInLogs(t *testing.T) {
	svc := weather.NewService(
		&fakeMaps{resolvedCity: "München, Germany"},
		&fakeGenAI{},
		&fakeStorage{},
		&fakeDB{loc: &database.Location{
			ID:          "m_nchen_germany",
			Name:        "München, Germany",
			ImageURL:    "http://cached/image.png",
			LastUpdated: time.Now(),
		}},
	)
	h := &Handler{Weather: svc}

	origOut := log.Writer()
	t.Cleanup(func() { log.SetOutput(origOut) })

	var logBuf bytes.Buffer
	log.SetOutput(&logBuf)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/weather?city=M%C3%BCnchen", nil)
	h.HandleGetWeather(rec, req)

	if !strings.Contains(logBuf.String(), `"München"`) {
		t.Errorf("logs = %q, want readable Unicode city %q", logBuf.String(), `"München"`)
	}
}

type slowGenAI struct {
	delay      time.Duration
	imageCalls atomic.Int32
}

func (s *slowGenAI) GenerateImage(ctx context.Context, city, extra string, mode int) (string, error) {
	s.imageCalls.Add(1)
	select {
	case <-time.After(s.delay):
		return "base64data", nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (s *slowGenAI) GenerateVideo(ctx context.Context, inputURI, prompt string) (string, error) {
	return "gs://bucket/video.mp4", nil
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

	if elapsed > time.Second {
		t.Fatalf("HandleGetWeather(timeout=60ms) elapsed = %v, want < 1s", elapsed)
	}
	events := parseSSE(t, rec.Body.String())
	errEv, ok := firstEvent(events, "error")
	if !ok || errEv.data != "Request timed out." {
		t.Errorf("HandleGetWeather(timeout=60ms) error event = (%v, %q), want (true, %q)", ok, errEv.data, "Request timed out.")
	}
}

func TestMountAPIRoutes_CoalescesAcrossIPsAndRateLimitsSingleIP(t *testing.T) {
	genai := &slowGenAI{delay: 40 * time.Millisecond}
	svc := weather.NewService(
		&fakeMaps{resolvedCity: "Osaka, Japan"},
		genai,
		&fakeStorage{publicURL: "http://storage/osaka.png", gsURI: "gs://bucket/osaka.png"},
		&fakeDB{err: fmt.Errorf("not found")},
	)
	h := &Handler{Weather: svc}

	r := chi.NewRouter()
	cleanup := MountAPIRoutes(r, h, APIRouteOptions{
		WeatherRatePerMin: 6,
		WeatherRateBurst:  2,
		PresetsRatePerMin: 60,
		PresetsRateBurst:  10,
	})
	defer cleanup()

	// Phase 1: 5 concurrent callers from distinct IPs coalesce onto 1 GenerateImage call.
	var wg sync.WaitGroup
	codes := make([]int, 5)
	for i := range 5 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			req := httptest.NewRequest(http.MethodGet, "/api/weather?city=Osaka", nil)
			req.Header.Set("X-Forwarded-For", fmt.Sprintf("203.0.113.%d", idx+1))
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			codes[idx] = rec.Code
		}(i)
	}
	wg.Wait()

	for i, code := range codes {
		if code != http.StatusOK {
			t.Errorf("distinct-IP caller %d status = %d, want 200", i, code)
		}
	}
	if got := genai.imageCalls.Load(); got != 1 {
		t.Errorf("GenerateImage calls across 5 concurrent callers = %d, want 1", got)
	}

	// Phase 2: Same IP exhausts burst=2 on 3rd request -> HTTP 429.
	for i := range 2 {
		req := httptest.NewRequest(http.MethodGet, "/api/weather?city=Osaka", nil)
		req.Header.Set("X-Forwarded-For", "198.51.100.77")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("burst request %d status = %d, want 200", i+1, rec.Code)
		}
	}
	req3 := httptest.NewRequest(http.MethodGet, "/api/weather?city=Osaka", nil)
	req3.Header.Set("X-Forwarded-For", "198.51.100.77")
	rec3 := httptest.NewRecorder()
	r.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusTooManyRequests {
		t.Errorf("3rd request from same IP status = %d, want 429", rec3.Code)
	}
}

type memLocationRepo struct {
	mu          sync.Mutex
	locs        map[string]database.Location
	upsertCalls int
}

func (m *memLocationRepo) GetLocation(ctx context.Context, id string) (*database.Location, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	loc, ok := m.locs[id]
	if !ok {
		return nil, database.ErrNotFound
	}
	copied := loc
	return &copied, nil
}

func (m *memLocationRepo) UpsertLocation(ctx context.Context, loc database.Location) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.upsertCalls++
	if m.locs == nil {
		m.locs = make(map[string]database.Location)
	}
	m.locs[loc.ID] = loc
	return nil
}

func TestHandleGetWeather_StaleCuratedPreset_PreservesPreset(t *testing.T) {
	origPreset := database.Location{
		ID:          "singapore",
		Name:        "Singapore (Curated)",
		Category:    "Cities",
		ImageURL:    "https://storage.googleapis.com/curated/singapore.png",
		VideoURL:    "",
		IsPreset:    true,
		LastUpdated: time.Now().Add(-4 * time.Hour),
	}
	repo := &memLocationRepo{
		locs: map[string]database.Location{
			origPreset.ID: origPreset,
		},
	}
	genai := &fakeGenAI{imageBase64: "generatedbase64", videoURI: "gs://bucket/generated.mp4"}
	storage := &fakeStorage{publicURL: "https://storage.googleapis.com/bucket/generated.png", gsURI: "gs://bucket/generated.png"}
	svc := weather.NewService(&fakeMaps{resolvedCity: "Singapore"}, genai, storage, repo)
	h := &Handler{Weather: svc}

	r := chi.NewRouter()
	r.Get("/api/weather", h.HandleGetWeather)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/weather?city=Singapore", nil)
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/weather?city=Singapore status = %d, want 200", rec.Code)
	}

	events := parseSSE(t, rec.Body.String())
	result, ok := firstEvent(events, "result")
	if !ok {
		t.Fatalf("GET /api/weather?city=Singapore missing result event in %v", eventNames(events))
	}
	var resp weather.WeatherResponse
	if err := json.Unmarshal([]byte(result.data), &resp); err != nil {
		t.Fatalf("GET /api/weather?city=Singapore invalid result JSON: %v", err)
	}
	if resp.ImageURL != origPreset.ImageURL {
		t.Errorf("GET /api/weather?city=Singapore image_url = %q, want %q", resp.ImageURL, origPreset.ImageURL)
	}
	if _, hasVideo := firstEvent(events, "video"); hasVideo {
		t.Errorf("GET /api/weather?city=Singapore emitted unexpected video event for preset with empty VideoURL")
	}
	if genai.imageCalls != 0 || genai.videoCalls != 0 {
		t.Errorf("GenAI called (image=%d, video=%d), want (0, 0)", genai.imageCalls, genai.videoCalls)
	}
	if repo.upsertCalls != 0 {
		t.Errorf("UpsertLocation called %d times, want 0", repo.upsertCalls)
	}
	stored, err := repo.GetLocation(t.Context(), origPreset.ID)
	if err != nil {
		t.Fatalf("GetLocation(%q) = %v, want nil", origPreset.ID, err)
	}
	if !stored.IsPreset || stored.Category != "Cities" {
		t.Errorf("stored preset mutated: %+v", stored)
	}
}

type echoFakeMaps struct{}

func (echoFakeMaps) GetReverseGeocoding(ctx context.Context, lat, lng float64) (string, error) {
	return fmt.Sprintf("%.2f,%.2f", lat, lng), nil
}

func (echoFakeMaps) GetCityLocation(ctx context.Context, city string) (string, float64, float64, error) {
	return city, 0, 0, nil
}

type gatedGenAI struct {
	mu         sync.Mutex
	started    map[string]chan struct{}
	gates      map[string]chan struct{}
	imageCalls atomic.Int32
}

func (g *gatedGenAI) GenerateImage(ctx context.Context, city, extra string, mode int) (string, error) {
	g.imageCalls.Add(1)
	g.mu.Lock()
	startedCh := g.started[city]
	gateCh := g.gates[city]
	g.mu.Unlock()

	if startedCh != nil {
		select {
		case <-startedCh:
		default:
			close(startedCh)
		}
	}
	if gateCh != nil {
		select {
		case <-gateCh:
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	return "img-" + city, nil
}

func (g *gatedGenAI) GenerateVideo(ctx context.Context, inputURI, prompt string) (string, error) {
	return "gs://bucket/video.mp4", nil
}

func TestMountAPIRoutes_CachedRequestsSucceedWhileGenerationSaturated(t *testing.T) {
	const maxConcurrent = 2

	gate1 := make(chan struct{})
	gate2 := make(chan struct{})
	started1 := make(chan struct{})
	started2 := make(chan struct{})

	genai := &gatedGenAI{
		started: map[string]chan struct{}{
			"Uncached1": started1,
			"Uncached2": started2,
		},
		gates: map[string]chan struct{}{
			"Uncached1": gate1,
			"Uncached2": gate2,
		},
	}
	repo := &memLocationRepo{
		locs: map[string]database.Location{
			"paris": {
				ID:          "paris",
				Name:        "Paris",
				ImageURL:    "https://storage.googleapis.com/bucket/paris.png",
				VideoURL:    "https://storage.googleapis.com/bucket/paris.mp4",
				IsPreset:    true,
				LastUpdated: time.Now(),
			},
		},
	}
	svc := weather.NewService(
		echoFakeMaps{},
		genai,
		&fakeStorage{publicURL: "https://storage.googleapis.com/bucket/img.png", gsURI: "gs://bucket/img.png"},
		repo,
		weather.WithMaxConcurrentGenerations(maxConcurrent),
	)
	h := &Handler{Weather: svc}

	r := chi.NewRouter()
	cleanup := MountAPIRoutes(r, h, APIRouteOptions{
		WeatherRatePerMin: 600,
		WeatherRateBurst:  50,
		PresetsRatePerMin: 600,
		PresetsRateBurst:  50,
	})
	defer cleanup()

	// Saturate all maxConcurrent generation slots with distinct uncached cities.
	rec1 := httptest.NewRecorder()
	rec2 := httptest.NewRecorder()
	doneUncached := make(chan struct{}, 2)
	go func() {
		req := httptest.NewRequest(http.MethodGet, "/api/weather?city=Uncached1", nil)
		req.Header.Set("X-Forwarded-For", "203.0.113.1")
		r.ServeHTTP(rec1, req)
		doneUncached <- struct{}{}
	}()
	go func() {
		req := httptest.NewRequest(http.MethodGet, "/api/weather?city=Uncached2", nil)
		req.Header.Set("X-Forwarded-For", "203.0.113.2")
		r.ServeHTTP(rec2, req)
		doneUncached <- struct{}{}
	}()

	<-started1
	<-started2

	// While generation capacity is full, cached /api/weather requests must still return HTTP 200.
	const cachedCallers = 5
	var wg sync.WaitGroup
	cachedRecs := make([]*httptest.ResponseRecorder, cachedCallers)
	for i := range cachedCallers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/api/weather?city=Paris", nil)
			req.Header.Set("X-Forwarded-For", fmt.Sprintf("203.0.113.%d", 10+idx))
			r.ServeHTTP(rec, req)
			cachedRecs[idx] = rec
		}(i)
	}
	wg.Wait()

	for i, rec := range cachedRecs {
		if rec.Code != http.StatusOK {
			t.Fatalf("cached caller %d status = %d, want 200", i, rec.Code)
		}
		events := parseSSE(t, rec.Body.String())
		if _, ok := firstEvent(events, "result"); !ok {
			t.Errorf("cached caller %d missing result event; got %v", i, eventNames(events))
		}
		if _, ok := firstEvent(events, "video"); !ok {
			t.Errorf("cached caller %d missing video event; got %v", i, eventNames(events))
		}
	}

	// An extra distinct uncached city receives an SSE error event (not HTTP 429) without starting generation.
	rec3 := httptest.NewRecorder()
	req3 := httptest.NewRequest(http.MethodGet, "/api/weather?city=Uncached3", nil)
	req3.Header.Set("X-Forwarded-For", "203.0.113.3")
	r.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusOK {
		t.Errorf("Uncached3 while full status = %d, want 200 (SSE stream with error event)", rec3.Code)
	}
	events3 := parseSSE(t, rec3.Body.String())
	if errEv, ok := firstEvent(events3, "error"); !ok || errEv.data == "" {
		t.Errorf("Uncached3 while full missing SSE error event; got %v", events3)
	}
	if got := genai.imageCalls.Load(); got != maxConcurrent {
		t.Errorf("GenerateImage calls while full = %d, want %d", got, maxConcurrent)
	}

	// Release active flights and verify both finish cleanly.
	close(gate1)
	close(gate2)
	<-doneUncached
	<-doneUncached

	if rec1.Code != http.StatusOK || rec2.Code != http.StatusOK {
		t.Errorf("uncached flight statuses = (%d, %d), want (200, 200)", rec1.Code, rec2.Code)
	}
}
