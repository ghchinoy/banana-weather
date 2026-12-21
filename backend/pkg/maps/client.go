// Package maps provides geocoding and reverse-geocoding via the Google Maps API.
package maps

import (
	"container/list"
	"context"
	"errors"
	"fmt"
	"log"
	"math"
	"net/url"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
	"googlemaps.github.io/maps"
)

const (
	// DefaultCacheTTL is the default time-to-live for cached geocoding results.
	DefaultCacheTTL = 24 * time.Hour
	// DefaultCacheMaxEntries is the default maximum number of entries stored in the geocoding cache.
	DefaultCacheMaxEntries = 4096
	// defaultGeocodeTimeout bounds upstream Maps RPCs inside shared singleflight calls
	// so a single caller cancelling cannot abort or leave an unbounded upstream request.
	defaultGeocodeTimeout = 15 * time.Second
)

type geocoder interface {
	Geocode(ctx context.Context, r *maps.GeocodingRequest) ([]maps.GeocodingResult, error)
}

type geocodeCacheEntry struct {
	formattedAddress string
	lat              float64
	lng              float64
}

type lruEntry struct {
	key       string
	value     geocodeCacheEntry
	expiresAt time.Time
}

type geocodeCache struct {
	mu         sync.Mutex
	ttl        time.Duration
	maxEntries int
	now        func() time.Time
	order      *list.List
	entries    map[string]*list.Element
}

func newGeocodeCache(ttl time.Duration, maxEntries int, now func() time.Time) *geocodeCache {
	if now == nil {
		now = time.Now
	}
	return &geocodeCache{
		ttl:        ttl,
		maxEntries: maxEntries,
		now:        now,
		order:      list.New(),
		entries:    make(map[string]*list.Element),
	}
}

func (c *geocodeCache) get(key string) (geocodeCacheEntry, bool) {
	if c == nil {
		return geocodeCacheEntry{}, false
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	elem, ok := c.entries[key]
	if !ok {
		return geocodeCacheEntry{}, false
	}

	entry := elem.Value.(*lruEntry)
	if !c.now().Before(entry.expiresAt) {
		c.order.Remove(elem)
		delete(c.entries, key)
		return geocodeCacheEntry{}, false
	}

	c.order.MoveToFront(elem)
	return entry.value, true
}

func (c *geocodeCache) set(key string, value geocodeCacheEntry) {
	if c == nil || c.maxEntries <= 0 || c.ttl <= 0 {
		return
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	expiresAt := c.now().Add(c.ttl)
	if elem, ok := c.entries[key]; ok {
		entry := elem.Value.(*lruEntry)
		entry.value = value
		entry.expiresAt = expiresAt
		c.order.MoveToFront(elem)
		return
	}

	for c.order.Len() >= c.maxEntries {
		oldest := c.order.Back()
		if oldest == nil {
			break
		}
		c.order.Remove(oldest)
		delete(c.entries, oldest.Value.(*lruEntry).key)
	}

	elem := c.order.PushFront(&lruEntry{
		key:       key,
		value:     value,
		expiresAt: expiresAt,
	})
	c.entries[key] = elem
}

func (c *geocodeCache) len() int {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.order.Len()
}

type serviceConfig struct {
	ttl        time.Duration
	maxEntries int
	now        func() time.Time
}

// Option configures a Maps Service.
type Option func(*serviceConfig)

// WithCacheTTL overrides the default cache TTL when ttl is positive.
func WithCacheTTL(ttl time.Duration) Option {
	return func(cfg *serviceConfig) {
		if ttl > 0 {
			cfg.ttl = ttl
		}
	}
}

// WithCacheMaxEntries overrides the default maximum cache entry count when maxEntries is positive.
func WithCacheMaxEntries(maxEntries int) Option {
	return func(cfg *serviceConfig) {
		if maxEntries > 0 {
			cfg.maxEntries = maxEntries
		}
	}
}

func withClock(now func() time.Time) Option {
	return func(cfg *serviceConfig) {
		if now != nil {
			cfg.now = now
		}
	}
}

// Service wraps the Google Maps client for geocoding requests with a bounded in-memory TTL cache.
type Service struct {
	client geocoder
	cache  *geocodeCache
	flight singleflight.Group
}

func newServiceWithGeocoder(client geocoder, opts ...Option) *Service {
	cfg := serviceConfig{
		ttl:        DefaultCacheTTL,
		maxEntries: DefaultCacheMaxEntries,
		now:        time.Now,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	return &Service{
		client: client,
		cache:  newGeocodeCache(cfg.ttl, cfg.maxEntries, cfg.now),
	}
}

// NewService constructs a Maps Service using the provided Google Maps API key.
func NewService(apiKey string, opts ...Option) (*Service, error) {
	if apiKey == "" {
		return nil, fmt.Errorf("GOOGLE_MAPS_API_KEY is empty")
	}

	c, err := maps.NewClient(maps.WithAPIKey(apiKey))
	if err != nil {
		return nil, err
	}
	return newServiceWithGeocoder(c, opts...), nil
}

func normalizeCityKey(city string) string {
	normalized := strings.ToLower(strings.Join(strings.Fields(city), " "))
	return "city:" + normalized
}

func roundCoord(v float64) float64 {
	r := math.Round(v*100) / 100
	if r == 0 {
		return 0
	}
	return r
}

func reverseGeocodeKey(lat, lng float64) string {
	return fmt.Sprintf("rev:%.2f,%.2f", roundCoord(lat), roundCoord(lng))
}

const redactedURLPlaceholder = "[redacted-url]"

func sanitizeURLString(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return redactedURLPlaceholder
	}
	if u.RawQuery != "" {
		q, err := url.ParseQuery(u.RawQuery)
		if err != nil {
			return redactedURLPlaceholder
		}
		for k := range q {
			switch strings.ToLower(k) {
			case "key", "signature":
				q.Set(k, "REDACTED")
			}
		}
		u.RawQuery = q.Encode()
	}
	return u.Redacted()
}

// sanitizeGeocodeError returns a copy of err with sensitive query parameters
// (such as API key and signature) redacted from any *url.Error without mutating
// the original error value.
func sanitizeGeocodeError(err error) error {
	if err == nil {
		return nil
	}
	var urlErr *url.Error
	if !errors.As(err, &urlErr) {
		return err
	}
	return &url.Error{
		Op:  urlErr.Op,
		URL: sanitizeURLString(urlErr.URL),
		Err: sanitizeGeocodeError(urlErr.Err),
	}
}

// GetReverseGeocoding resolves latitude and longitude coordinates to a human-readable city name.
func (s *Service) GetReverseGeocoding(ctx context.Context, lat, lng float64) (string, error) {
	cacheKey := reverseGeocodeKey(lat, lng)
	if cached, ok := s.cache.get(cacheKey); ok {
		log.Printf("Reverse geocoding cache hit for lat: %f, lng: %f -> %q", lat, lng, cached.formattedAddress)
		return cached.formattedAddress, nil
	}

	ch := s.flight.DoChan(cacheKey, func() (any, error) {
		if cached, ok := s.cache.get(cacheKey); ok {
			return cached, nil
		}

		flightCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), defaultGeocodeTimeout)
		defer cancel()

		log.Printf("Reverse geocoding lat: %f, lng: %f", lat, lng)
		r, err := s.client.Geocode(flightCtx, &maps.GeocodingRequest{
			LatLng: &maps.LatLng{Lat: lat, Lng: lng},
		})
		if err != nil {
			err = sanitizeGeocodeError(err)
			log.Printf("Reverse geocoding failed: %v", err)
			return nil, err
		}
		if len(r) == 0 {
			return nil, fmt.Errorf("location not found")
		}

		// Extract city and state from address components of the first result
		var city, state, country string
		for _, component := range r[0].AddressComponents {
			for _, t := range component.Types {
				switch t {
				case "locality":
					city = component.LongName
				case "administrative_area_level_1":
					state = component.ShortName // Use ShortName for state (e.g. CO)
				case "country":
					country = component.ShortName // Use ShortName for country (e.g. US)
				}
			}
		}

		// Construct friendly name
		var friendlyName string
		if city != "" {
			friendlyName = city
			if state != "" {
				friendlyName += ", " + state
			} else if country != "" {
				friendlyName += ", " + country
			}
		}

		// Fallback logic
		if friendlyName == "" {
			// Try to find a result with type 'locality' if components failed
			for _, result := range r {
				for _, t := range result.Types {
					if t == "locality" {
						friendlyName = result.FormattedAddress
						break
					}
				}
				if friendlyName != "" {
					break
				}
			}
		}

		if friendlyName == "" {
			friendlyName = r[0].FormattedAddress
		}

		log.Printf("Reverse geocoding success: %q", friendlyName)
		entry := geocodeCacheEntry{formattedAddress: friendlyName}
		s.cache.set(cacheKey, entry)
		return entry, nil
	})

	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case res := <-ch:
		if res.Err != nil {
			return "", res.Err
		}
		return res.Val.(geocodeCacheEntry).formattedAddress, nil
	}
}

// GetCityLocation resolves a city query to its formatted address and coordinates.
func (s *Service) GetCityLocation(ctx context.Context, city string) (string, float64, float64, error) {
	cacheKey := normalizeCityKey(city)
	if cached, ok := s.cache.get(cacheKey); ok {
		log.Printf("Geocoding cache hit for city: %q -> %q", city, cached.formattedAddress)
		return cached.formattedAddress, cached.lat, cached.lng, nil
	}

	ch := s.flight.DoChan(cacheKey, func() (any, error) {
		if cached, ok := s.cache.get(cacheKey); ok {
			return cached, nil
		}

		flightCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), defaultGeocodeTimeout)
		defer cancel()

		log.Printf("Geocoding city: %q", city)
		r, err := s.client.Geocode(flightCtx, &maps.GeocodingRequest{
			Address: city,
		})
		if err != nil {
			err = sanitizeGeocodeError(err)
			log.Printf("Geocoding failed: %v", err)
			return nil, err
		}
		if len(r) == 0 {
			log.Printf("Geocoding found no results for: %q", city)
			return nil, fmt.Errorf("city not found")
		}

		formattedAddress := r[0].FormattedAddress
		lat := r[0].Geometry.Location.Lat
		lng := r[0].Geometry.Location.Lng

		log.Printf("Geocoding success: %q (Lat: %f, Lng: %f)", formattedAddress, lat, lng)

		entry := geocodeCacheEntry{
			formattedAddress: formattedAddress,
			lat:              lat,
			lng:              lng,
		}
		s.cache.set(cacheKey, entry)
		return entry, nil
	})

	select {
	case <-ctx.Done():
		return "", 0, 0, ctx.Err()
	case res := <-ch:
		if res.Err != nil {
			return "", 0, 0, res.Err
		}
		entry := res.Val.(geocodeCacheEntry)
		return entry.formattedAddress, entry.lat, entry.lng, nil
	}
}
