// Package weather orchestrates geocoding, caching, and GenAI media generation.
package weather

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"banana-weather/pkg/database"

	"golang.org/x/sync/singleflight"
)

const (
	defaultGeoCacheTTL        = 15 * time.Minute
	defaultGeoCacheMaxEntries = 1000
	defaultGenerationTimeout  = 3 * time.Minute
	locationCacheTTL          = 3 * time.Hour
)

type geoCacheEntry struct {
	formattedCity string
	expiresAt     time.Time
}

type imagePhaseResult struct {
	fromCache   bool
	imageBase64 string
	imageURL    string
	videoURL    string
	gsURI       string
	lastUpdated time.Time
	loc         database.Location
}

// MapService defines the geocoding operations required by the weather orchestrator.
type MapService interface {
	GetReverseGeocoding(ctx context.Context, lat, lng float64) (string, error)
	GetCityLocation(ctx context.Context, city string) (string, float64, float64, error)
}

// GenAIService defines the image and video generation operations required by the weather orchestrator.
type GenAIService interface {
	GenerateImage(ctx context.Context, city string, extraContext string, promptMode int) (string, error)
	GenerateVideo(ctx context.Context, inputImageURI string, prompt string) (string, error)
}

// StorageService defines the Cloud Storage upload operations required by the weather orchestrator.
type StorageService interface {
	UploadImage(ctx context.Context, base64Data string, fileName string) (string, string, error)
}

// LocationRepo defines the persistence operations required by the weather orchestrator.
type LocationRepo interface {
	GetLocation(ctx context.Context, id string) (*database.Location, error)
	UpsertLocation(ctx context.Context, loc database.Location) error
}

// Service coordinates geocoding, Firestore caching, and GenAI media generation.
type Service struct {
	Maps    MapService
	GenAI   GenAIService
	Storage StorageService
	DB      LocationRepo

	GeoCacheTTL        time.Duration
	GeoCacheMaxEntries int

	geoMu      sync.RWMutex
	geoCache   map[string]geoCacheEntry
	geoGroup   singleflight.Group
	imageGroup singleflight.Group
	videoGroup singleflight.Group
}

// NewService constructs a weather orchestration Service from its dependencies.
func NewService(m MapService, g GenAIService, s StorageService, db LocationRepo) *Service {
	return &Service{
		Maps:               m,
		GenAI:              g,
		Storage:            s,
		DB:                 db,
		GeoCacheTTL:        defaultGeoCacheTTL,
		GeoCacheMaxEntries: defaultGeoCacheMaxEntries,
		geoCache:           make(map[string]geoCacheEntry),
	}
}

func (s *Service) geoTTL() time.Duration {
	if s.GeoCacheTTL > 0 {
		return s.GeoCacheTTL
	}
	return defaultGeoCacheTTL
}

func (s *Service) geoMaxEntries() int {
	if s.GeoCacheMaxEntries > 0 {
		return s.GeoCacheMaxEntries
	}
	return defaultGeoCacheMaxEntries
}

func normalizeCityQuery(q string) string {
	return strings.Join(strings.Fields(strings.ToLower(strings.TrimSpace(q))), " ")
}

func (s *Service) lookupGeoCache(normKey string) (string, bool) {
	s.geoMu.RLock()
	defer s.geoMu.RUnlock()
	if s.geoCache == nil {
		return "", false
	}
	entry, ok := s.geoCache[normKey]
	if !ok || time.Now().After(entry.expiresAt) {
		return "", false
	}
	return entry.formattedCity, true
}

func (s *Service) storeGeoCache(normKey, formattedCity string) {
	s.geoMu.Lock()
	defer s.geoMu.Unlock()
	if s.geoCache == nil {
		s.geoCache = make(map[string]geoCacheEntry)
	}
	now := time.Now()
	maxEntries := s.geoMaxEntries()
	if len(s.geoCache) >= maxEntries {
		for k, v := range s.geoCache {
			if now.After(v.expiresAt) {
				delete(s.geoCache, k)
			}
		}
	}
	if len(s.geoCache) >= maxEntries {
		var oldestKey string
		var oldestExpiry time.Time
		first := true
		for k, v := range s.geoCache {
			if first || v.expiresAt.Before(oldestExpiry) {
				oldestKey = k
				oldestExpiry = v.expiresAt
				first = false
			}
		}
		if !first {
			delete(s.geoCache, oldestKey)
		}
	}
	s.geoCache[normKey] = geoCacheEntry{
		formattedCity: formattedCity,
		expiresAt:     now.Add(s.geoTTL()),
	}
}

// detachedFlightContext derives a context that is not canceled if one individual
// caller disconnects, while remaining bounded by the caller's deadline (or defaultGenerationTimeout).
func detachedFlightContext(ctx context.Context) (context.Context, context.CancelFunc) {
	base := context.WithoutCancel(ctx)
	if dl, ok := ctx.Deadline(); ok {
		return context.WithDeadline(base, dl)
	}
	return context.WithTimeout(base, defaultGenerationTimeout)
}

func (s *Service) resolveCity(ctx context.Context, cityQuery string) (string, error) {
	normKey := normalizeCityQuery(cityQuery)
	if cached, ok := s.lookupGeoCache(normKey); ok {
		return cached, nil
	}

	ch := s.geoGroup.DoChan(normKey, func() (any, error) {
		if cached, ok := s.lookupGeoCache(normKey); ok {
			return cached, nil
		}
		geoCtx, cancel := detachedFlightContext(ctx)
		defer cancel()

		formatted, _, _, err := s.Maps.GetCityLocation(geoCtx, cityQuery)
		if err != nil {
			return "", err
		}
		s.storeGeoCache(normKey, formatted)
		return formatted, nil
	})

	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case res := <-ch:
		if res.Err != nil {
			return "", res.Err
		}
		return res.Val.(string), nil
	}
}

// WeatherResponse mirrors the JSON response expected by the frontend.
type WeatherResponse struct {
	City        string    `json:"city"`
	ImageBase64 string    `json:"image_base64,omitempty"`
	ImageURL    string    `json:"image_url,omitempty"`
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

const maxCityQueryLength = 200

// GetWeatherFlow orchestrates the entire weather generation process (Maps -> Cache -> AI -> Storage)
func (s *Service) GetWeatherFlow(ctx context.Context, cityQuery, latStr, lngStr string, sendStatus StatusCallback) error {
	var formattedCity string
	var err error

	cityQuery = strings.TrimSpace(cityQuery)
	if len(cityQuery) > maxCityQueryLength {
		sendStatus("error", "City name is too long.")
		return fmt.Errorf("city query exceeds max length (%d)", maxCityQueryLength)
	}

	log.Printf("Weather Flow Started. City: %s, Lat: %s, Lng: %s", cityQuery, latStr, lngStr)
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

		// Resolve City (with short-lived normalized in-memory cache + singleflight)
		formattedCity, err = s.resolveCity(ctx, cityQuery)
		if err != nil {
			log.Printf("Error resolving location for city %q: %v", cityQuery, err)
			if ctx.Err() != nil {
				sendStatus("error", "Request timed out.")
			} else {
				sendStatus("error", "Failed to find city.")
			}
			return err
		}
	}

	log.Printf("Resolved location to: %s", formattedCity)
	sendStatus("status", "Found location: "+formattedCity)

	// 2. Cache Check
	locID := sanitizeID(formattedCity)
	cachedLoc, err := s.DB.GetLocation(ctx, locID)
	// Cache hit if exists and fresh (< 3 hours)
	if err == nil && cachedLoc != nil && time.Since(cachedLoc.LastUpdated) < locationCacheTTL {
		log.Printf("Cache Hit for %s", formattedCity)
		sendStatus("status", "Loading cached forecast...")

		resp := WeatherResponse{
			City:        formattedCity,
			ImageURL:    cachedLoc.ImageURL,
			LastUpdated: cachedLoc.LastUpdated,
		}
		jsonData, _ := json.Marshal(resp)
		sendStatus("result", string(jsonData))

		if cachedLoc.VideoURL != "" {
			sendStatus("video", cachedLoc.VideoURL)
		}
		return nil
	}

	// 3. Generate Image & Upload (deduplicated per locID via singleflight)
	sendStatus("status", fmt.Sprintf("Getting a banana image of the weather for %s...", formattedCity))

	imgCh := s.imageGroup.DoChan(locID, func() (any, error) {
		genCtx, cancel := detachedFlightContext(ctx)
		defer cancel()

		// Double-check DB cache inside the flight in case a prior flight just finished.
		if cached, dbErr := s.DB.GetLocation(genCtx, locID); dbErr == nil && cached != nil && time.Since(cached.LastUpdated) < locationCacheTTL {
			return &imagePhaseResult{
				fromCache:   true,
				imageURL:    cached.ImageURL,
				videoURL:    cached.VideoURL,
				lastUpdated: cached.LastUpdated,
				loc:         *cached,
			}, nil
		}

		// Use formattedCity to ensure the AI gets the full context.
		// Defaulting to Random prompt style (0) for standard web flow.
		imgBase64, genErr := s.GenAI.GenerateImage(genCtx, formattedCity, "", 0)
		if genErr != nil {
			log.Printf("Error generating image for %q: %v", formattedCity, genErr)
			return nil, genErr
		}
		log.Printf("Successfully generated image for: %s", formattedCity)

		now := time.Now()
		res := &imagePhaseResult{
			imageBase64: imgBase64,
			lastUpdated: now,
		}

		if s.Storage == nil {
			log.Printf("Storage service not available, skipping video generation.")
			return res, nil
		}

		// Upload Image
		fileName := fmt.Sprintf("image_%d.png", now.UnixNano())
		gsURI, publicImageURL, upErr := s.Storage.UploadImage(genCtx, imgBase64, fileName)
		if upErr != nil {
			log.Printf("Failed to upload image for video gen: %v", upErr)
			// Do not error out the user here; they still receive the generated image.
			return res, nil
		}

		// Upsert DB with Image URL (Partial Save)
		currentLoc := database.Location{
			ID:          locID,
			Name:        formattedCity,
			CityQuery:   formattedCity,
			ImageURL:    publicImageURL,
			IsPreset:    false,
			LastUpdated: now,
		}
		if upsertErr := s.DB.UpsertLocation(genCtx, currentLoc); upsertErr != nil {
			log.Printf("Warning: failed to upsert location image URL for %s: %v", locID, upsertErr)
		}

		res.imageURL = publicImageURL
		res.gsURI = gsURI
		res.loc = currentLoc
		return res, nil
	})

	var imgRes *imagePhaseResult
	select {
	case <-ctx.Done():
		sendStatus("error", "Request timed out.")
		return ctx.Err()
	case sfRes := <-imgCh:
		if sfRes.Err != nil {
			sendStatus("error", "Failed to generate image for location.")
			return sfRes.Err
		}
		imgRes = sfRes.Val.(*imagePhaseResult)
	}

	if imgRes.fromCache {
		sendStatus("status", "Loading cached forecast...")
		resp := WeatherResponse{
			City:        formattedCity,
			ImageURL:    imgRes.imageURL,
			LastUpdated: imgRes.lastUpdated,
		}
		jsonData, _ := json.Marshal(resp)
		sendStatus("result", string(jsonData))

		if imgRes.videoURL != "" {
			sendStatus("video", imgRes.videoURL)
		}
		return nil
	}

	// Send Image to Frontend immediately (Base64)
	resp := WeatherResponse{
		City:        formattedCity,
		ImageBase64: imgRes.imageBase64,
		LastUpdated: imgRes.lastUpdated,
	}
	jsonData, _ := json.Marshal(resp)
	sendStatus("result", string(jsonData))

	// 4. Generate Video (If Storage succeeded)
	if s.Storage == nil || imgRes.gsURI == "" {
		return nil
	}

	sendStatus("status", "Preparing for animation...")
	sendStatus("status", "Animating (Veo 3.1)... this may take a minute.")

	vidCh := s.videoGroup.DoChan(locID, func() (any, error) {
		genCtx, cancel := detachedFlightContext(ctx)
		defer cancel()

		// Re-check DB in case video was already persisted by a concurrent flight.
		if cached, dbErr := s.DB.GetLocation(genCtx, locID); dbErr == nil && cached != nil && cached.VideoURL != "" && time.Since(cached.LastUpdated) < locationCacheTTL {
			return cached.VideoURL, nil
		}

		videoGsURI, vidErr := s.GenAI.GenerateVideo(genCtx, imgRes.gsURI, "")
		if vidErr != nil {
			log.Printf("Veo generation failed: %v", vidErr)
			return "", vidErr
		}

		// Convert gs://bucket/path to https://storage.googleapis.com/bucket/path safely
		publicVideoURL := "https://storage.googleapis.com/" + strings.TrimPrefix(videoGsURI, "gs://")
		log.Printf("Video available at: %s", publicVideoURL)

		// Final Upsert with Video URL
		finalLoc := imgRes.loc
		finalLoc.VideoURL = publicVideoURL
		if upsertErr := s.DB.UpsertLocation(genCtx, finalLoc); upsertErr != nil {
			log.Printf("Warning: failed to upsert location video URL for %s: %v", locID, upsertErr)
		}

		return publicVideoURL, nil
	})

	select {
	case <-ctx.Done():
		sendStatus("error", "Request timed out.")
		return ctx.Err()
	case sfRes := <-vidCh:
		if sfRes.Err != nil {
			sendStatus("error", "Video generation failed (Beta). Enjoy the image!")
			return nil
		}
		sendStatus("status", "Finalizing video...")
		sendStatus("video", sfRes.Val.(string))
		return nil
	}
}
