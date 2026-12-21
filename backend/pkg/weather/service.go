// Package weather orchestrates geocoding, caching, and GenAI media generation.
package weather

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"banana-weather/pkg/database"
	"banana-weather/pkg/genai"
)

// MapService defines the geocoding operations required by the weather orchestrator.
type MapService interface {
	GetReverseGeocoding(ctx context.Context, lat, lng float64) (string, error)
	GetCityLocation(ctx context.Context, city string) (string, float64, float64, error)
}

// GenAIService defines the image and video generation operations required by the weather orchestrator.
type GenAIService interface {
	GenerateImage(ctx context.Context, city string, extraContext string, promptMode int) ([]byte, string, string, error)
	GenerateVideo(ctx context.Context, inputImageURI string, inputImageMIMEType string, prompt string) (string, error)
}

// StorageService defines the Cloud Storage upload operations required by the weather orchestrator.
type StorageService interface {
	UploadImage(ctx context.Context, data []byte, fileName string, mimeType string) (string, string, error)
}

// LocationRepo defines the persistence operations required by the weather orchestrator.
type LocationRepo interface {
	GetLocation(ctx context.Context, id string) (*database.Location, error)
	UpsertLocation(ctx context.Context, loc database.Location) error
}

// cacheUpserter is an optional interface implemented by repositories (such as
// *database.Client) that provide a preset-safe transactional cache upsert.
type cacheUpserter interface {
	UpsertCachedLocation(ctx context.Context, loc database.Location) error
}

// ErrTooManyFlights is returned when starting a new cache-miss weather flight
// would exceed the configured maximum number of concurrent active flights.
var ErrTooManyFlights = errors.New("too many concurrent weather flights")

const (
	defaultFlightTimeout       = 5 * time.Minute
	flightSubscriberBufferSize = 16
)

type flightEvent struct {
	event string
	data  string
}

type flightSubscriber struct {
	ch chan flightEvent
}

// weatherFlight coordinates a single in-flight generation pipeline for one locID
// and broadcasts SSE events to all subscribed callers.
type weatherFlight struct {
	mu sync.Mutex

	latestStatus  string
	hasStatus     bool
	resultPayload string
	hasResult     bool
	videoURL      string
	hasVideo      bool
	errorMsg      string
	hasError      bool

	done   bool
	err    error
	cancel context.CancelFunc

	subscribers map[*flightSubscriber]struct{}
}

func newWeatherFlight(cancel context.CancelFunc) *weatherFlight {
	return &weatherFlight{
		cancel:      cancel,
		subscribers: make(map[*flightSubscriber]struct{}),
	}
}

func (f *weatherFlight) subscribe() (*flightSubscriber, []flightEvent) {
	f.mu.Lock()
	defer f.mu.Unlock()

	var replay []flightEvent
	if f.hasResult {
		replay = append(replay, flightEvent{event: "result", data: f.resultPayload})
	}
	if f.hasStatus {
		replay = append(replay, flightEvent{event: "status", data: f.latestStatus})
	}
	if f.hasVideo {
		replay = append(replay, flightEvent{event: "video", data: f.videoURL})
	}
	if f.hasError {
		replay = append(replay, flightEvent{event: "error", data: f.errorMsg})
	}

	sub := &flightSubscriber{
		ch: make(chan flightEvent, flightSubscriberBufferSize),
	}
	if f.done {
		close(sub.ch)
		return sub, replay
	}
	f.subscribers[sub] = struct{}{}
	return sub, replay
}

func (f *weatherFlight) unsubscribe(sub *flightSubscriber) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.done {
		return false
	}
	delete(f.subscribers, sub)
	if len(f.subscribers) == 0 {
		if f.cancel != nil {
			f.cancel()
		}
		return true
	}
	return false
}

func (f *weatherFlight) broadcast(event, data string) {
	f.mu.Lock()
	if f.done {
		f.mu.Unlock()
		return
	}

	switch event {
	case "status":
		f.latestStatus = data
		f.hasStatus = true
	case "result":
		f.resultPayload = data
		f.hasResult = true
		f.latestStatus = ""
		f.hasStatus = false
	case "video":
		f.videoURL = data
		f.hasVideo = true
		f.latestStatus = ""
		f.hasStatus = false
	case "error":
		f.errorMsg = data
		f.hasError = true
		f.latestStatus = ""
		f.hasStatus = false
	}

	ev := flightEvent{event: event, data: data}
	for sub := range f.subscribers {
		select {
		case sub.ch <- ev:
		default:
			// Non-blocking send: drop events for slow subscribers so they cannot
			// stall the leader or other followers.
		}
	}
	f.mu.Unlock()
}

func (f *weatherFlight) finish(err error) {
	f.mu.Lock()
	f.done = true
	f.err = err
	for sub := range f.subscribers {
		close(sub.ch)
	}
	f.subscribers = nil
	f.mu.Unlock()
}

func (f *weatherFlight) getErr() error {
	f.mu.Lock()
	err := f.err
	f.mu.Unlock()
	return err
}

// Service coordinates geocoding, Firestore caching, and GenAI media generation.
type Service struct {
	Maps    MapService
	GenAI   GenAIService
	Storage StorageService
	DB      LocationRepo

	mu            sync.Mutex
	flights       map[string]*weatherFlight
	activeFlights int
	maxFlights    int
	flightTimeout time.Duration
}

// NewService constructs a weather orchestration Service from its dependencies.
func NewService(m MapService, g GenAIService, s StorageService, db LocationRepo) *Service {
	return &Service{
		Maps:          m,
		GenAI:         g,
		Storage:       s,
		DB:            db,
		flights:       make(map[string]*weatherFlight),
		flightTimeout: defaultFlightTimeout,
	}
}

// SetMaxFlights configures the maximum number of concurrent active generation flights.
// Values <= 0 disable the cap (unlimited).
func (s *Service) SetMaxFlights(max int) {
	s.mu.Lock()
	s.maxFlights = max
	s.mu.Unlock()
}

// MaxFlights returns the configured maximum number of concurrent active flights (<= 0 means unlimited).
func (s *Service) MaxFlights() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.maxFlights
}

// WeatherResponse mirrors the JSON response expected by the frontend.
type WeatherResponse struct {
	City        string    `json:"city"`
	ImageBase64 string    `json:"image_base64,omitempty"`
	ImageURL    string    `json:"image_url,omitempty"`
	AltText     string    `json:"alt_text,omitempty"`
	LastUpdated time.Time `json:"last_updated"`
}

// StatusCallback is a function that sends real-time updates to the client.
type StatusCallback func(event string, data string)

// ValidateLocationID checks that a location or preset ID does not contain path separators or traversal sequences.
func ValidateLocationID(id string) error {
	trimmed := strings.TrimSpace(id)
	if trimmed == "" {
		return fmt.Errorf("location id cannot be empty")
	}
	if strings.Contains(trimmed, "/") || strings.Contains(trimmed, "\\") || strings.Contains(trimmed, "..") {
		return fmt.Errorf("location id %q must not contain path separators or '..'", id)
	}
	return nil
}

func sanitizeID(s string) string {
	var result []rune
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			result = append(result, r)
		} else {
			result = append(result, '_')
		}
	}
	return string(result)
}

const (
	maxCityQueryLength = 200
	maxCoordLength     = 32
)

// GetWeatherFlow orchestrates the entire weather generation process (Maps -> Cache -> AI -> Storage)
func (s *Service) GetWeatherFlow(ctx context.Context, cityQuery, latStr, lngStr string, sendStatus StatusCallback) error {
	var formattedCity string
	var err error

	cityQuery = strings.TrimSpace(cityQuery)
	if len(cityQuery) > maxCityQueryLength {
		sendStatus("error", "City name is too long.")
		return fmt.Errorf("city query exceeds max length (%d)", maxCityQueryLength)
	}
	if len(latStr) > maxCoordLength || len(lngStr) > maxCoordLength {
		sendStatus("error", "Invalid coordinates provided.")
		return fmt.Errorf("coordinates exceed max length (%d)", maxCoordLength)
	}

	log.Printf("Weather Flow Started. City: %q, Lat: %q, Lng: %q", cityQuery, latStr, lngStr)
	sendStatus("status", "Identifying location...")

	// 1. Resolve Location
	if latStr != "" && lngStr != "" {
		// Handle Coordinates
		lat, latErr := strconv.ParseFloat(latStr, 64)
		lng, lngErr := strconv.ParseFloat(lngStr, 64)
		if latErr != nil || lngErr != nil || math.IsNaN(lat) || math.IsInf(lat, 0) || math.IsNaN(lng) || math.IsInf(lng, 0) || lat < -90 || lat > 90 || lng < -180 || lng > 180 {
			sendStatus("error", "Invalid coordinates provided.")
			return fmt.Errorf("invalid coordinates lat=%q lng=%q", latStr, lngStr)
		}

		formattedCity, err = s.Maps.GetReverseGeocoding(ctx, lat, lng)
		if err != nil {
			log.Printf("Error reverse geocoding: %v", err)
			sendStatus("error", "Failed to resolve location from coordinates.")
			return err
		}
	} else {
		// Handle City Name (or default)
		if cityQuery == "" {
			cityQuery = "San Francisco"
		}

		// Resolve City
		formattedCity, _, _, err = s.Maps.GetCityLocation(ctx, cityQuery)
		if err != nil {
			log.Printf("Error resolving location for city %q: %v", cityQuery, err)
			sendStatus("error", "Failed to find city.")
			return err
		}
	}

	log.Printf("Resolved location to: %q", formattedCity)
	sendStatus("status", "Found location: "+formattedCity)

	// 2. Check for an already-active flight before querying cache so late followers
	// joining after partial image persistence still receive the in-flight video event.
	locID := sanitizeID(formattedCity)
	if f, sub, replay := s.subscribeActiveFlight(locID); f != nil {
		return s.streamFlight(ctx, locID, f, sub, replay, sendStatus)
	}

	// 3. Cache Check
	cachedLoc, lookupErr := s.DB.GetLocation(ctx, locID)
	if lookupErr == nil && cachedLoc != nil {
		// Curated presets are authoritative regardless of age; non-presets use a 3-hour TTL.
		if (cachedLoc.IsPreset && cachedLoc.ImageURL != "") || (!cachedLoc.IsPreset && time.Since(cachedLoc.LastUpdated) < 3*time.Hour) {
			if cachedLoc.IsPreset {
				log.Printf("Preset Hit for %q", formattedCity)
			} else {
				log.Printf("Cache Hit for %q", formattedCity)
			}
			sendStatus("status", "Loading cached forecast...")

			resp := WeatherResponse{
				City:        formattedCity,
				ImageURL:    cachedLoc.ImageURL,
				AltText:     cachedLoc.AltText,
				LastUpdated: cachedLoc.LastUpdated,
			}
			jsonData, _ := json.Marshal(resp)
			sendStatus("result", string(jsonData))

			if cachedLoc.VideoURL != "" {
				sendStatus("video", cachedLoc.VideoURL)
			}
			return nil
		}
	}

	// Only persist generated media back to the cache if we know the target ID
	// is not an admin-curated preset (never overwrite on preset hit or transient lookup error).
	allowCacheWrite := true
	if cachedLoc != nil && cachedLoc.IsPreset {
		allowCacheWrite = false
		log.Printf("Skipping cache write for curated preset %s", locID)
	} else if lookupErr != nil && !database.IsNotFound(lookupErr) {
		allowCacheWrite = false
		log.Printf("Warning: skipping cache write for %s after lookup error: %v", locID, lookupErr)
	}

	// 4. Coalesce concurrent cache misses into a single shared flight per locID.
	f, sub, replay, flightCtx, isLeader, err := s.getOrStartFlight(locID)
	if err != nil {
		if errors.Is(err, ErrTooManyFlights) {
			sendStatus("error", "Server busy. Please try again shortly.")
		}
		return err
	}
	if isLeader {
		go s.runFlight(flightCtx, locID, formattedCity, allowCacheWrite, f)
	}
	return s.streamFlight(ctx, locID, f, sub, replay, sendStatus)
}

func (s *Service) subscribeActiveFlight(locID string) (*weatherFlight, *flightSubscriber, []flightEvent) {
	s.mu.Lock()
	defer s.mu.Unlock()

	f := s.flights[locID]
	if f == nil {
		return nil, nil, nil
	}
	sub, replay := f.subscribe()
	return f, sub, replay
}

func (s *Service) getOrStartFlight(locID string) (*weatherFlight, *flightSubscriber, []flightEvent, context.Context, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.flights == nil {
		s.flights = make(map[string]*weatherFlight)
	}
	if f := s.flights[locID]; f != nil {
		sub, replay := f.subscribe()
		return f, sub, replay, nil, false, nil
	}
	if s.maxFlights > 0 && s.activeFlights >= s.maxFlights {
		return nil, nil, nil, nil, false, ErrTooManyFlights
	}

	timeout := s.flightTimeout
	if timeout <= 0 {
		timeout = defaultFlightTimeout
	}
	flightCtx, cancel := context.WithTimeout(context.Background(), timeout)

	f := newWeatherFlight(cancel)
	s.flights[locID] = f
	s.activeFlights++
	sub, replay := f.subscribe()
	return f, sub, replay, flightCtx, true, nil
}

func (s *Service) unsubscribeFlight(locID string, f *weatherFlight, sub *flightSubscriber) {
	s.mu.Lock()
	orphaned := f.unsubscribe(sub)
	if orphaned && s.flights[locID] == f {
		delete(s.flights, locID)
	}
	s.mu.Unlock()
}

func (s *Service) finishFlight(locID string, f *weatherFlight, err error) {
	s.mu.Lock()
	if s.flights[locID] == f {
		delete(s.flights, locID)
	}
	s.activeFlights--
	s.mu.Unlock()

	f.finish(err)
}

func (s *Service) runFlight(flightCtx context.Context, locID, formattedCity string, allowCacheWrite bool, f *weatherFlight) {
	if f.cancel != nil {
		defer f.cancel()
	}

	var flightErr error
	defer func() {
		if r := recover(); r != nil {
			log.Printf("Panic in weather flight for %s: %v", locID, r)
			f.broadcast("error", "Failed to generate weather forecast.")
			flightErr = fmt.Errorf("weather flight panic: %v", r)
		}
		s.finishFlight(locID, f, flightErr)
	}()

	if err := flightCtx.Err(); err != nil {
		flightErr = err
		return
	}

	flightErr = s.executeGenerationPipeline(flightCtx, locID, formattedCity, allowCacheWrite, f.broadcast)
}

func (s *Service) streamFlight(ctx context.Context, locID string, f *weatherFlight, sub *flightSubscriber, replay []flightEvent, sendStatus StatusCallback) error {
	handleCtxDone := func() error {
		s.unsubscribeFlight(locID, f, sub)
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			sendStatus("error", "Request timed out.")
		}
		return ctx.Err()
	}

	if ctx.Err() != nil {
		return handleCtxDone()
	}

	for _, ev := range replay {
		if ctx.Err() != nil {
			return handleCtxDone()
		}
		sendStatus(ev.event, ev.data)
	}

	for {
		select {
		case <-ctx.Done():
			return handleCtxDone()
		case ev, ok := <-sub.ch:
			if !ok {
				return f.getErr()
			}
			sendStatus(ev.event, ev.data)
		}
	}
}

func (s *Service) executeGenerationPipeline(ctx context.Context, locID, formattedCity string, allowCacheWrite bool, sendStatus StatusCallback) error {
	// Double-check cache in case a preceding flight completed right before we became leader.
	if cachedLoc, err := s.DB.GetLocation(ctx, locID); err == nil && cachedLoc != nil {
		if cachedLoc.IsPreset {
			allowCacheWrite = false
		}
		if (cachedLoc.IsPreset && cachedLoc.ImageURL != "") || (!cachedLoc.IsPreset && time.Since(cachedLoc.LastUpdated) < 3*time.Hour) {
			log.Printf("Cache Hit for %q (flight re-check)", formattedCity)
			sendStatus("status", "Loading cached forecast...")
			resp := WeatherResponse{
				City:        formattedCity,
				ImageURL:    cachedLoc.ImageURL,
				AltText:     cachedLoc.AltText,
				LastUpdated: cachedLoc.LastUpdated,
			}
			jsonData, _ := json.Marshal(resp)
			sendStatus("result", string(jsonData))
			if cachedLoc.VideoURL != "" {
				sendStatus("video", cachedLoc.VideoURL)
			}
			return nil
		}
	}

	if err := ctx.Err(); err != nil {
		return err
	}

	// Generate Image
	sendStatus("status", fmt.Sprintf("Getting a banana image of the weather for %s...", formattedCity))

	// Use formattedCity to ensure the AI gets the full context
	// Defaulting to Random prompt style (0) for standard web flow
	imgBytes, mimeType, altText, err := s.GenAI.GenerateImage(ctx, formattedCity, "", 0)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			log.Printf("Weather flight canceled during image generation for %q", formattedCity)
			return err
		}
		log.Printf("Error generating image for %q: %v", formattedCity, err)
		sendStatus("error", "Failed to generate image for location.")
		return err
	}
	log.Printf("Successfully generated image for: %q (%d bytes, %s)", formattedCity, len(imgBytes), mimeType)

	// If Storage is unavailable, fall back to broadcasting base64 inline and skip video generation.
	if s.Storage == nil {
		log.Printf("Storage service not available, falling back to inline base64 and skipping video generation.")
		resp := WeatherResponse{
			City:        formattedCity,
			ImageBase64: base64.StdEncoding.EncodeToString(imgBytes),
			AltText:     altText,
			LastUpdated: time.Now(),
		}
		jsonData, _ := json.Marshal(resp)
		sendStatus("result", string(jsonData))
		return nil
	}

	sendStatus("status", "Preparing for animation...")

	// Upload raw image bytes to GCS first so SSE broadcasts only a compact image_url.
	fileName := fmt.Sprintf("image_%d%s", time.Now().UnixNano(), genai.ImageExtensionForMIME(mimeType))
	gsURI, publicImageURL, err := s.Storage.UploadImage(ctx, imgBytes, fileName, mimeType)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			log.Printf("Weather flight canceled during image upload for %q", formattedCity)
			return err
		}
		log.Printf("Failed to upload image to storage, falling back to inline base64: %v", err)
		resp := WeatherResponse{
			City:        formattedCity,
			ImageBase64: base64.StdEncoding.EncodeToString(imgBytes),
			AltText:     altText,
			LastUpdated: time.Now(),
		}
		jsonData, _ := json.Marshal(resp)
		sendStatus("result", string(jsonData))
		return nil
	}

	// Release raw image bytes before broadcasting and entering the Veo polling loop.
	imgBytes = nil

	// Broadcast compact URL-only result event to frontend.
	now := time.Now()
	resp := WeatherResponse{
		City:        formattedCity,
		ImageURL:    publicImageURL,
		AltText:     altText,
		LastUpdated: now,
	}
	jsonData, _ := json.Marshal(resp)
	sendStatus("result", string(jsonData))

	// Upsert DB with Image URL (Partial Save)
	currentLoc := database.Location{
		ID:          locID,
		Name:        formattedCity,
		CityQuery:   formattedCity,
		ImageURL:    publicImageURL,
		AltText:     altText,
		IsPreset:    false,
		LastUpdated: now,
	}
	if allowCacheWrite {
		if err := s.upsertCachedLocation(ctx, currentLoc); err != nil {
			log.Printf("Warning: failed to upsert location image URL for %s: %v", locID, err)
		}
	}

	if err := ctx.Err(); err != nil {
		return err
	}

	sendStatus("status", "Animating (Veo 3.1)... this may take a minute.")

	// Call Veo
	videoGsURI, err := s.GenAI.GenerateVideo(ctx, gsURI, mimeType, "")
	if err != nil {
		if errors.Is(err, context.Canceled) {
			log.Printf("Weather flight canceled during video generation for %q", formattedCity)
			return err
		}
		log.Printf("Veo generation failed: %v", err)
		sendStatus("error", "Video generation failed (Beta). Enjoy the image!")
		return nil
	}

	sendStatus("status", "Finalizing video...")

	// Convert gs://bucket/path to https://storage.googleapis.com/bucket/path safely
	publicVideoURL := "https://storage.googleapis.com/" + strings.TrimPrefix(videoGsURI, "gs://")

	log.Printf("Video available at: %s", publicVideoURL)
	sendStatus("video", publicVideoURL)

	// Final Upsert with Video URL
	currentLoc.VideoURL = publicVideoURL
	if allowCacheWrite {
		if err := s.upsertCachedLocation(ctx, currentLoc); err != nil {
			log.Printf("Warning: failed to upsert location video URL for %s: %v", locID, err)
		}
	}

	return nil
}

func (s *Service) upsertCachedLocation(ctx context.Context, loc database.Location) error {
	if cu, ok := s.DB.(cacheUpserter); ok {
		return cu.UpsertCachedLocation(ctx, loc)
	}
	return s.DB.UpsertLocation(ctx, loc)
}
