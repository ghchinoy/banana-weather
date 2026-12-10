package weather

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"banana-weather/pkg/database"
)

// -- Mocks --

type MockMapService struct {
	ResolvedCity string
	Err          error
}

func (m *MockMapService) GetReverseGeocoding(ctx context.Context, lat, lng float64) (string, error) {
	return m.ResolvedCity, m.Err
}
func (m *MockMapService) GetCityLocation(ctx context.Context, city string) (string, float64, float64, error) {
	return m.ResolvedCity, 0, 0, m.Err
}

type MockGenAI struct {
	ImageBase64 string
	VideoURI    string
	Err         error
}

func (m *MockGenAI) GenerateImage(ctx context.Context, city string, extra string, mode int) (string, error) {
	return m.ImageBase64, m.Err
}
func (m *MockGenAI) GenerateVideo(ctx context.Context, inputURI, prompt string) (string, error) {
	return m.VideoURI, m.Err
}

type MockStorage struct {
	PublicURL string
	GsURI     string
	Err       error
}

func (m *MockStorage) UploadImage(ctx context.Context, data, name string) (string, string, error) {
	return m.GsURI, m.PublicURL, m.Err
}

type MockDB struct {
	Loc *database.Location
	Err error
}

func (m *MockDB) GetLocation(ctx context.Context, id string) (*database.Location, error) {
	return m.Loc, m.Err
}
func (m *MockDB) UpsertLocation(ctx context.Context, loc database.Location) error {
	return nil
}

// -- Tests --

func TestGetWeatherFlow_CacheHit(t *testing.T) {
	ctx := t.Context()

	// Setup Mocks
	maps := &MockMapService{ResolvedCity: "Paris, France"}
	genai := &MockGenAI{}
	storage := &MockStorage{}

	// Pre-existing location in DB (Fresh)
	db := &MockDB{
		Loc: &database.Location{
			ID:          "paris_france",
			Name:        "Paris, France",
			ImageURL:    "http://cached/image.png",
			LastUpdated: time.Now(), // Fresh
		},
	}

	svc := NewService(maps, genai, storage, db)

	// Capture events
	var events []string
	callback := func(event, data string) {
		events = append(events, event)
	}

	if err := svc.GetWeatherFlow(ctx, "Paris", "", "", callback); err != nil {
		t.Fatalf("GetWeatherFlow(Paris) = %v, want nil", err)
	}

	// Verify "Loading cached forecast..." event
	foundCacheMsg := false
	for _, e := range events {
		if e == "result" {
			foundCacheMsg = true
		}
	}
	if !foundCacheMsg {
		t.Errorf("GetWeatherFlow(Paris) events = %v, want 'result' event for cache hit", events)
	}
}

func TestGetWeatherFlow_CacheMiss(t *testing.T) {
	ctx := t.Context()

	// Setup Mocks
	maps := &MockMapService{ResolvedCity: "London, UK"}
	genai := &MockGenAI{ImageBase64: "base64data", VideoURI: "gs://bucket/video.mp4"}
	storage := &MockStorage{PublicURL: "http://storage/image.png", GsURI: "gs://bucket/image.png"}

	// DB returns error (Not Found)
	db := &MockDB{Err: fmt.Errorf("not found")}

	svc := NewService(maps, genai, storage, db)

	var events []string
	callback := func(event, data string) {
		events = append(events, event)
	}

	if err := svc.GetWeatherFlow(ctx, "London", "", "", callback); err != nil {
		t.Fatalf("GetWeatherFlow(London) = %v, want nil", err)
	}

	// Verify events
	expected := []string{"status", "status", "status", "result", "status", "status", "status", "video"}
	if len(events) < len(expected) {
		t.Errorf("GetWeatherFlow(London) len(events) = %d, want >= %d", len(events), len(expected))
	}
}

func TestGetWeatherFlow_InvalidCoordinates(t *testing.T) {
	ctx := t.Context()
	svc := NewService(&MockMapService{}, &MockGenAI{}, &MockStorage{}, &MockDB{})

	var errorMsg string
	callback := func(event, data string) {
		if event == "error" {
			errorMsg = data
		}
	}

	if err := svc.GetWeatherFlow(ctx, "", "999.0", "-122.4", callback); err == nil {
		t.Fatal("GetWeatherFlow(lat=999.0) = nil, want error for out-of-range latitude")
	}
	if errorMsg != "Invalid coordinates provided." {
		t.Errorf("GetWeatherFlow(lat=999.0) error event = %q, want %q", errorMsg, "Invalid coordinates provided.")
	}
}

func TestGetWeatherFlow_DoesNotLeakSensitiveMapsError(t *testing.T) {
	ctx := t.Context()
	maps := &MockMapService{Err: fmt.Errorf("Get https://maps.googleapis.com/maps/api/geocode/json?key=AIzaSecretKey123: dial tcp timeout")}
	svc := NewService(maps, &MockGenAI{}, &MockStorage{}, &MockDB{})

	var errorMsg string
	callback := func(event, data string) {
		if event == "error" {
			errorMsg = data
		}
	}

	if err := svc.GetWeatherFlow(ctx, "Atlantis", "", "", callback); err == nil {
		t.Fatal("GetWeatherFlow(Atlantis) = nil, want error from Maps service")
	}
	if errorMsg != "Failed to find city." {
		t.Errorf("GetWeatherFlow(Atlantis) error event = %q, want sanitized %q", errorMsg, "Failed to find city.")
	}
}

func TestValidateLocationID(t *testing.T) {
	if err := ValidateLocationID("tokyo_japan"); err != nil {
		t.Errorf("ValidateLocationID(\"tokyo_japan\") = %v, want nil", err)
	}
	for _, bad := range []string{"", "../secret", "foo/bar", "foo\\bar"} {
		if err := ValidateLocationID(bad); err == nil {
			t.Errorf("ValidateLocationID(%q) = nil, want error", bad)
		}
	}
}

type countingMaps struct {
	resolvedCity string
	delay        time.Duration
	cityCalls    atomic.Int32
}

func (m *countingMaps) GetReverseGeocoding(ctx context.Context, lat, lng float64) (string, error) {
	return m.resolvedCity, nil
}

func (m *countingMaps) GetCityLocation(ctx context.Context, city string) (string, float64, float64, error) {
	m.cityCalls.Add(1)
	if m.delay > 0 {
		select {
		case <-time.After(m.delay):
		case <-ctx.Done():
			return "", 0, 0, ctx.Err()
		}
	}
	if m.resolvedCity != "" {
		return m.resolvedCity, 0, 0, nil
	}
	return city, 0, 0, nil
}

type countingGenAI struct {
	imageBase64 string
	videoURI    string
	imageDelay  time.Duration
	videoDelay  time.Duration
	imageCalls  atomic.Int32
	videoCalls  atomic.Int32
}

func (g *countingGenAI) GenerateImage(ctx context.Context, city, extra string, mode int) (string, error) {
	g.imageCalls.Add(1)
	if g.imageDelay > 0 {
		select {
		case <-time.After(g.imageDelay):
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	return g.imageBase64, nil
}

func (g *countingGenAI) GenerateVideo(ctx context.Context, inputURI, prompt string) (string, error) {
	g.videoCalls.Add(1)
	if g.videoDelay > 0 {
		select {
		case <-time.After(g.videoDelay):
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	return g.videoURI, nil
}

type countingStorage struct {
	publicURL   string
	gsURI       string
	uploadCalls atomic.Int32
}

func (s *countingStorage) UploadImage(ctx context.Context, data, name string) (string, string, error) {
	s.uploadCalls.Add(1)
	return s.gsURI, s.publicURL, nil
}

type memoryDB struct {
	mu   sync.RWMutex
	locs map[string]database.Location
}

func (d *memoryDB) GetLocation(ctx context.Context, id string) (*database.Location, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	if loc, ok := d.locs[id]; ok {
		copyLoc := loc
		return &copyLoc, nil
	}
	return nil, fmt.Errorf("not found")
}

func (d *memoryDB) UpsertLocation(ctx context.Context, loc database.Location) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.locs == nil {
		d.locs = make(map[string]database.Location)
	}
	d.locs[loc.ID] = loc
	return nil
}

func TestGetWeatherFlow_SingleflightDeduplicatesConcurrentMisses(t *testing.T) {
	maps := &countingMaps{resolvedCity: "Austin, TX, USA", delay: 30 * time.Millisecond}
	genai := &countingGenAI{
		imageBase64: "img-b64",
		videoURI:    "gs://bucket/austin.mp4",
		imageDelay:  50 * time.Millisecond,
		videoDelay:  50 * time.Millisecond,
	}
	storage := &countingStorage{publicURL: "https://storage.googleapis.com/bucket/austin.png", gsURI: "gs://bucket/austin.png"}
	db := &memoryDB{}

	svc := NewService(maps, genai, storage, db)

	const concurrency = 10
	var wg sync.WaitGroup
	var gotResult atomic.Int32
	var gotVideo atomic.Int32

	for i := 0; i < concurrency; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var sawResult, sawVideo bool
			cb := func(event, data string) {
				if event == "result" {
					sawResult = true
				}
				if event == "video" && data == "https://storage.googleapis.com/bucket/austin.mp4" {
					sawVideo = true
				}
			}
			if err := svc.GetWeatherFlow(t.Context(), "Austin", "", "", cb); err != nil {
				t.Errorf("GetWeatherFlow(Austin) error = %v", err)
				return
			}
			if sawResult {
				gotResult.Add(1)
			}
			if sawVideo {
				gotVideo.Add(1)
			}
		}()
	}
	wg.Wait()

	if c := maps.cityCalls.Load(); c != 1 {
		t.Errorf("Maps.GetCityLocation called %d times, want 1", c)
	}
	if c := genai.imageCalls.Load(); c != 1 {
		t.Errorf("GenAI.GenerateImage called %d times, want 1", c)
	}
	if c := storage.uploadCalls.Load(); c != 1 {
		t.Errorf("Storage.UploadImage called %d times, want 1", c)
	}
	if c := genai.videoCalls.Load(); c != 1 {
		t.Errorf("GenAI.GenerateVideo called %d times, want 1", c)
	}
	if r := gotResult.Load(); r != concurrency {
		t.Errorf("clients receiving result = %d, want %d", r, concurrency)
	}
	if v := gotVideo.Load(); v != concurrency {
		t.Errorf("clients receiving video = %d, want %d", v, concurrency)
	}
}

func TestGetWeatherFlow_NormalizedGeoCacheSkipsRepeatedMapsCalls(t *testing.T) {
	maps := &countingMaps{resolvedCity: "Paris, France"}
	db := &MockDB{
		Loc: &database.Location{
			ID:          "paris_france",
			Name:        "Paris, France",
			ImageURL:    "http://cached/paris.png",
			LastUpdated: time.Now(),
		},
	}
	svc := NewService(maps, &MockGenAI{}, &MockStorage{}, db)

	noop := func(event, data string) {}
	for _, query := range []string{"Paris", "  paris  ", "PARIS", "paris"} {
		if err := svc.GetWeatherFlow(t.Context(), query, "", "", noop); err != nil {
			t.Fatalf("GetWeatherFlow(%q) error = %v", query, err)
		}
	}

	if got := maps.cityCalls.Load(); got != 1 {
		t.Errorf("Maps.GetCityLocation called %d times for normalized variants, want 1", got)
	}
}

func TestGetWeatherFlow_RespectsContextDeadline(t *testing.T) {
	maps := &countingMaps{resolvedCity: "Tokyo, Japan"}
	genai := &countingGenAI{
		imageBase64: "img",
		imageDelay:  2 * time.Second,
	}
	svc := NewService(maps, genai, &countingStorage{}, &memoryDB{})

	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()

	var errorEvent string
	err := svc.GetWeatherFlow(ctx, "Tokyo", "", "", func(event, data string) {
		if event == "error" {
			errorEvent = data
		}
	})
	if err == nil {
		t.Fatal("GetWeatherFlow() = nil, want context deadline exceeded error")
	}
	if errorEvent != "Request timed out." {
		t.Errorf("error event = %q, want %q", errorEvent, "Request timed out.")
	}
}
