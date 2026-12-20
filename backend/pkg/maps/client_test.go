package maps

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"banana-weather/pkg/database"
	"banana-weather/pkg/weather"

	gmaps "googlemaps.github.io/maps"
)

type mockGeocoder struct {
	mu      sync.Mutex
	calls   int
	handler func(ctx context.Context, r *gmaps.GeocodingRequest) ([]gmaps.GeocodingResult, error)
}

func (m *mockGeocoder) Geocode(ctx context.Context, r *gmaps.GeocodingRequest) ([]gmaps.GeocodingResult, error) {
	m.mu.Lock()
	m.calls++
	h := m.handler
	m.mu.Unlock()
	if h != nil {
		return h(ctx, r)
	}
	return nil, nil
}

func (m *mockGeocoder) callCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.calls
}

func (m *mockGeocoder) resetCalls() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls = 0
}

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock(start time.Time) *fakeClock {
	return &fakeClock{now: start}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func cityResult(formatted string, lat, lng float64) []gmaps.GeocodingResult {
	return []gmaps.GeocodingResult{
		{
			FormattedAddress: formatted,
			Geometry: gmaps.AddressGeometry{
				Location: gmaps.LatLng{Lat: lat, Lng: lng},
			},
		},
	}
}

func reverseResult(city, state, country string) []gmaps.GeocodingResult {
	return []gmaps.GeocodingResult{
		{
			FormattedAddress: fmt.Sprintf("%s, %s, %s", city, state, country),
			AddressComponents: []gmaps.AddressComponent{
				{LongName: city, ShortName: city, Types: []string{"locality"}},
				{LongName: state, ShortName: state, Types: []string{"administrative_area_level_1"}},
				{LongName: country, ShortName: country, Types: []string{"country"}},
			},
		},
	}
}

func TestGetCityLocation_NormalizesAndCaches(t *testing.T) {
	geo := &mockGeocoder{
		handler: func(ctx context.Context, r *gmaps.GeocodingRequest) ([]gmaps.GeocodingResult, error) {
			return cityResult("Paris, France", 48.8566, 2.3522), nil
		},
	}
	svc := newServiceWithGeocoder(geo)

	variants := []string{"Paris", " paris ", "PARIS", "  PaRiS\t\n"}
	for _, q := range variants {
		addr, lat, lng, err := svc.GetCityLocation(t.Context(), q)
		if err != nil {
			t.Fatalf("GetCityLocation(%q) unexpected error: %v", q, err)
		}
		if addr != "Paris, France" || lat != 48.8566 || lng != 2.3522 {
			t.Fatalf("GetCityLocation(%q) = (%q, %f, %f), want (%q, 48.8566, 2.3522)", q, addr, lat, lng, "Paris, France")
		}
	}

	if got := geo.callCount(); got != 1 {
		t.Fatalf("Geocode called %d times for normalized Paris variants, want 1", got)
	}

	// Verify collapsing repeated internal whitespace.
	geo.handler = func(ctx context.Context, r *gmaps.GeocodingRequest) ([]gmaps.GeocodingResult, error) {
		return cityResult("San Francisco, CA, USA", 37.7749, -122.4194), nil
	}
	for _, q := range []string{"San Francisco", "  san   francisco  ", "SAN\t\tFRANCISCO"} {
		addr, _, _, err := svc.GetCityLocation(t.Context(), q)
		if err != nil {
			t.Fatalf("GetCityLocation(%q) unexpected error: %v", q, err)
		}
		if addr != "San Francisco, CA, USA" {
			t.Fatalf("GetCityLocation(%q) = %q, want %q", q, addr, "San Francisco, CA, USA")
		}
	}
	if got := geo.callCount(); got != 2 {
		t.Fatalf("Geocode called %d times total, want 2", got)
	}
}

func TestGetReverseGeocoding_RoundsCoordinatesAndCaches(t *testing.T) {
	geo := &mockGeocoder{
		handler: func(ctx context.Context, r *gmaps.GeocodingRequest) ([]gmaps.GeocodingResult, error) {
			if r.LatLng.Lat > 30 {
				return reverseResult("San Francisco", "CA", "US"), nil
			}
			return reverseResult("Null Island", "", "XX"), nil
		},
	}
	svc := newServiceWithGeocoder(geo)

	// Both pairs round to (37.77, -122.42).
	name1, err := svc.GetReverseGeocoding(t.Context(), 37.7749, -122.4194)
	if err != nil {
		t.Fatalf("GetReverseGeocoding first call error: %v", err)
	}
	name2, err := svc.GetReverseGeocoding(t.Context(), 37.7712, -122.4188)
	if err != nil {
		t.Fatalf("GetReverseGeocoding second call error: %v", err)
	}
	if name1 != "San Francisco, CA" || name2 != name1 {
		t.Fatalf("GetReverseGeocoding names = (%q, %q), want identical %q", name1, name2, "San Francisco, CA")
	}
	if got := geo.callCount(); got != 1 {
		t.Fatalf("Geocode called %d times for same 0.01-degree bucket, want 1", got)
	}

	// Coordinates around 0.0 should normalize -0.00 to 0.00 and share a bucket.
	z1, err := svc.GetReverseGeocoding(t.Context(), -0.001, 0.001)
	if err != nil {
		t.Fatalf("GetReverseGeocoding(-0.001, 0.001) error: %v", err)
	}
	z2, err := svc.GetReverseGeocoding(t.Context(), 0.001, -0.001)
	if err != nil {
		t.Fatalf("GetReverseGeocoding(0.001, -0.001) error: %v", err)
	}
	if z1 != z2 {
		t.Fatalf("zero-bucket names differ: %q vs %q", z1, z2)
	}
	if got := geo.callCount(); got != 2 {
		t.Fatalf("Geocode called %d times after zero-bucket calls, want 2", got)
	}
}

func TestCache_TTLExpirationRefreshesFromGeocoder(t *testing.T) {
	clock := newFakeClock(time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC))
	version := 0
	geo := &mockGeocoder{
		handler: func(ctx context.Context, r *gmaps.GeocodingRequest) ([]gmaps.GeocodingResult, error) {
			version++
			if r.Address != "" {
				return cityResult(fmt.Sprintf("Tokyo v%d", version), 35.6762, 139.6503), nil
			}
			return reverseResult(fmt.Sprintf("Tokyo v%d", version), "TYO", "JP"), nil
		},
	}

	svc := newServiceWithGeocoder(geo, WithCacheTTL(1*time.Hour), withClock(clock.Now))

	addr1, _, _, err := svc.GetCityLocation(t.Context(), "Tokyo")
	if err != nil {
		t.Fatalf("initial GetCityLocation error: %v", err)
	}
	rev1, err := svc.GetReverseGeocoding(t.Context(), 35.6762, 139.6503)
	if err != nil {
		t.Fatalf("initial GetReverseGeocoding error: %v", err)
	}
	if geo.callCount() != 2 {
		t.Fatalf("initial callCount = %d, want 2", geo.callCount())
	}

	// Still fresh before TTL expires.
	clock.Advance(59 * time.Minute)
	addr2, _, _, err := svc.GetCityLocation(t.Context(), "Tokyo")
	if err != nil || addr2 != addr1 {
		t.Fatalf("fresh GetCityLocation = (%q, %v), want (%q, nil)", addr2, err, addr1)
	}
	rev2, err := svc.GetReverseGeocoding(t.Context(), 35.6762, 139.6503)
	if err != nil || rev2 != rev1 {
		t.Fatalf("fresh GetReverseGeocoding = (%q, %v), want (%q, nil)", rev2, err, rev1)
	}
	if geo.callCount() != 2 {
		t.Fatalf("callCount before TTL expiry = %d, want 2", geo.callCount())
	}

	// Advance past TTL: both entries must refresh from Google Maps.
	clock.Advance(2 * time.Minute)
	addr3, _, _, err := svc.GetCityLocation(t.Context(), "Tokyo")
	if err != nil {
		t.Fatalf("refreshed GetCityLocation error: %v", err)
	}
	if addr3 == addr1 {
		t.Fatalf("expected refreshed city result after TTL expiry, still got %q", addr3)
	}
	rev3, err := svc.GetReverseGeocoding(t.Context(), 35.6762, 139.6503)
	if err != nil {
		t.Fatalf("refreshed GetReverseGeocoding error: %v", err)
	}
	if rev3 == rev1 {
		t.Fatalf("expected refreshed reverse geocoding result after TTL expiry, still got %q", rev3)
	}
	if geo.callCount() != 4 {
		t.Fatalf("callCount after TTL expiry = %d, want 4", geo.callCount())
	}
}

func TestCache_BoundedMaxEntriesAndLRUEviction(t *testing.T) {
	geo := &mockGeocoder{
		handler: func(ctx context.Context, r *gmaps.GeocodingRequest) ([]gmaps.GeocodingResult, error) {
			return cityResult(r.Address+", Country", 1.0, 2.0), nil
		},
	}

	const maxEntries = 3
	svc := newServiceWithGeocoder(geo, WithCacheMaxEntries(maxEntries))

	// Populate A, B, C (LRU order: C most recent, A least recent).
	for _, city := range []string{"Alpha", "Beta", "Gamma"} {
		if _, _, _, err := svc.GetCityLocation(t.Context(), city); err != nil {
			t.Fatalf("GetCityLocation(%q) error: %v", city, err)
		}
	}
	if got := svc.cache.len(); got != maxEntries {
		t.Fatalf("cache len = %d, want %d", got, maxEntries)
	}

	// Touch Alpha so it becomes most recently used; Beta is now least recently used.
	if _, _, _, err := svc.GetCityLocation(t.Context(), "Alpha"); err != nil {
		t.Fatalf("GetCityLocation(Alpha) error: %v", err)
	}
	if geo.callCount() != 3 {
		t.Fatalf("callCount after Alpha hit = %d, want 3", geo.callCount())
	}

	// Insert Delta: should evict Beta, keeping Alpha, Gamma, Delta.
	if _, _, _, err := svc.GetCityLocation(t.Context(), "Delta"); err != nil {
		t.Fatalf("GetCityLocation(Delta) error: %v", err)
	}
	if got := svc.cache.len(); got != maxEntries {
		t.Fatalf("cache len after eviction = %d, want %d", got, maxEntries)
	}
	if geo.callCount() != 4 {
		t.Fatalf("callCount after Delta = %d, want 4", geo.callCount())
	}

	// Alpha and Gamma must still be cached (0 additional Geocode calls).
	for _, city := range []string{"Alpha", "Gamma"} {
		if _, _, _, err := svc.GetCityLocation(t.Context(), city); err != nil {
			t.Fatalf("GetCityLocation(%q) error: %v", city, err)
		}
	}
	if geo.callCount() != 4 {
		t.Fatalf("callCount after Alpha/Gamma hits = %d, want 4", geo.callCount())
	}

	// Beta was evicted, so requesting it triggers a new Geocode call.
	if _, _, _, err := svc.GetCityLocation(t.Context(), "Beta"); err != nil {
		t.Fatalf("GetCityLocation(Beta) error: %v", err)
	}
	if geo.callCount() != 5 {
		t.Fatalf("callCount after Beta miss = %d, want 5", geo.callCount())
	}
	if got := svc.cache.len(); got > maxEntries {
		t.Fatalf("cache len = %d, exceeds bound %d", got, maxEntries)
	}
}

func TestCache_ErrorsNeverCached(t *testing.T) {
	t.Run("city transient error and not found", func(t *testing.T) {
		attempt := 0
		geo := &mockGeocoder{
			handler: func(ctx context.Context, r *gmaps.GeocodingRequest) ([]gmaps.GeocodingResult, error) {
				attempt++
				switch attempt {
				case 1:
					return nil, errors.New("dial tcp timeout")
				case 2:
					return nil, nil // triggers "city not found"
				default:
					return cityResult("Atlantis, Ocean", 0, 0), nil
				}
			},
		}
		svc := newServiceWithGeocoder(geo)

		if _, _, _, err := svc.GetCityLocation(t.Context(), "Atlantis"); err == nil {
			t.Fatal("attempt 1: expected transient error, got nil")
		}
		if _, _, _, err := svc.GetCityLocation(t.Context(), "Atlantis"); err == nil || err.Error() != "city not found" {
			t.Fatalf("attempt 2: err = %v, want 'city not found'", err)
		}
		if svc.cache.len() != 0 {
			t.Fatalf("cache len after errors = %d, want 0", svc.cache.len())
		}

		// Recovery must succeed and then be cached.
		addr, _, _, err := svc.GetCityLocation(t.Context(), "Atlantis")
		if err != nil || addr != "Atlantis, Ocean" {
			t.Fatalf("attempt 3: got (%q, %v), want (%q, nil)", addr, err, "Atlantis, Ocean")
		}
		if geo.callCount() != 3 {
			t.Fatalf("callCount = %d, want 3", geo.callCount())
		}
	})

	t.Run("reverse geocoding transient error and not found", func(t *testing.T) {
		attempt := 0
		geo := &mockGeocoder{
			handler: func(ctx context.Context, r *gmaps.GeocodingRequest) ([]gmaps.GeocodingResult, error) {
				attempt++
				switch attempt {
				case 1:
					return nil, context.DeadlineExceeded
				case 2:
					return nil, nil // triggers "location not found"
				default:
					return reverseResult("Denver", "CO", "US"), nil
				}
			},
		}
		svc := newServiceWithGeocoder(geo)

		if _, err := svc.GetReverseGeocoding(t.Context(), 39.7392, -104.9903); err == nil {
			t.Fatal("attempt 1: expected timeout error, got nil")
		}
		if _, err := svc.GetReverseGeocoding(t.Context(), 39.7392, -104.9903); err == nil || err.Error() != "location not found" {
			t.Fatalf("attempt 2: err = %v, want 'location not found'", err)
		}
		if svc.cache.len() != 0 {
			t.Fatalf("cache len after reverse errors = %d, want 0", svc.cache.len())
		}

		name, err := svc.GetReverseGeocoding(t.Context(), 39.7392, -104.9903)
		if err != nil || name != "Denver, CO" {
			t.Fatalf("attempt 3: got (%q, %v), want (%q, nil)", name, err, "Denver, CO")
		}
		if geo.callCount() != 3 {
			t.Fatalf("callCount = %d, want 3", geo.callCount())
		}
	})
}

func TestService_SingleflightDeduplicatesConcurrentMissesAndReleasesLock(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var slowCalls atomic.Int32

	geo := &mockGeocoder{
		handler: func(ctx context.Context, r *gmaps.GeocodingRequest) ([]gmaps.GeocodingResult, error) {
			if r.Address == "WarmCity" {
				return cityResult("WarmCity, Earth", 10, 20), nil
			}
			if slowCalls.Add(1) == 1 {
				close(started)
			}
			<-release
			return cityResult("Paris, France", 48.8566, 2.3522), nil
		},
	}
	svc := newServiceWithGeocoder(geo)

	// Warm one entry in the cache.
	if _, _, _, err := svc.GetCityLocation(t.Context(), "WarmCity"); err != nil {
		t.Fatalf("warming WarmCity failed: %v", err)
	}

	// Launch concurrent misses for normalized variants of "Paris".
	const workers = 10
	inputs := []string{"Paris", " paris ", "PARIS", "Paris", "  paris  ", "PARIS", "paris", "Paris", " paris", "paris "}
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		q := inputs[i]
		go func() {
			defer wg.Done()
			addr, _, _, err := svc.GetCityLocation(t.Context(), q)
			if err != nil {
				errs <- err
				return
			}
			if addr != "Paris, France" {
				errs <- fmt.Errorf("got %q, want Paris, France", addr)
			}
		}()
	}

	// Wait until the single in-flight Geocode call has started.
	<-started

	// Verify cache mutex is NOT held across network I/O by serving a WarmCity cache hit while Paris is blocked.
	hitDone := make(chan error, 1)
	go func() {
		addr, _, _, err := svc.GetCityLocation(t.Context(), "WarmCity")
		if err != nil {
			hitDone <- err
			return
		}
		if addr != "WarmCity, Earth" {
			hitDone <- fmt.Errorf("WarmCity = %q, want WarmCity, Earth", addr)
			return
		}
		hitDone <- nil
	}()

	select {
	case err := <-hitDone:
		if err != nil {
			t.Fatalf("WarmCity hit while Paris in-flight failed: %v", err)
		}
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("cache hit blocked while another key was calling Geocode; mutex held across I/O")
	}

	close(release)
	wg.Wait()
	close(errs)

	for err := range errs {
		t.Fatalf("concurrent GetCityLocation error: %v", err)
	}
	if got := slowCalls.Load(); got != 1 {
		t.Fatalf("concurrent misses invoked Geocode %d times, want 1 (singleflight deduplication)", got)
	}
}

func TestRegression_WarmRepeatLookupMustNotBypassCache(t *testing.T) {
	geo := &mockGeocoder{
		handler: func(ctx context.Context, r *gmaps.GeocodingRequest) ([]gmaps.GeocodingResult, error) {
			if r.Address != "" {
				return cityResult("San Francisco, CA, USA", 37.7749, -122.4194), nil
			}
			return reverseResult("San Francisco", "CA", "US"), nil
		},
	}
	svc := newServiceWithGeocoder(geo)

	// Warm city cache.
	if _, _, _, err := svc.GetCityLocation(t.Context(), "San Francisco"); err != nil {
		t.Fatalf("warm city lookup error: %v", err)
	}
	// Warm reverse cache.
	if _, err := svc.GetReverseGeocoding(t.Context(), 37.7749, -122.4194); err != nil {
		t.Fatalf("warm reverse lookup error: %v", err)
	}
	geo.resetCalls()

	// Repeat warm lookups must never invoke the underlying geocoder.
	for i := 0; i < 5; i++ {
		if _, _, _, err := svc.GetCityLocation(t.Context(), "  san francisco "); err != nil {
			t.Fatalf("repeat city lookup %d error: %v", i, err)
		}
		if _, err := svc.GetReverseGeocoding(t.Context(), 37.7720, -122.4180); err != nil {
			t.Fatalf("repeat reverse lookup %d error: %v", i, err)
		}
	}
	if got := geo.callCount(); got != 0 {
		t.Fatalf("regression: warm repeat lookups bypassed cache and called Geocode %d times, want 0", got)
	}
}

type countingRepo struct {
	mu       sync.Mutex
	getCalls int
	loc      *database.Location
}

func (r *countingRepo) GetLocation(ctx context.Context, id string) (*database.Location, error) {
	r.mu.Lock()
	r.getCalls++
	loc := r.loc
	r.mu.Unlock()
	return loc, nil
}

func (r *countingRepo) UpsertLocation(ctx context.Context, loc database.Location) error {
	return nil
}

func (r *countingRepo) calls() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.getCalls
}

func (r *countingRepo) reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.getCalls = 0
}

type noopGenAI struct{}

func (noopGenAI) GenerateImage(ctx context.Context, city, extra string, mode int) ([]byte, string, error) {
	return nil, "", errors.New("should not generate on cache hit")
}

func (noopGenAI) GenerateVideo(ctx context.Context, inputURI, mimeType, prompt string) (string, error) {
	return "", errors.New("should not generate video on cache hit")
}

func TestWeatherFlow_WarmCacheHitRPCs(t *testing.T) {
	geo := &mockGeocoder{
		handler: func(ctx context.Context, r *gmaps.GeocodingRequest) ([]gmaps.GeocodingResult, error) {
			if r.Address != "" {
				return cityResult("Paris, France", 48.8566, 2.3522), nil
			}
			return reverseResult("San Francisco", "CA", "US"), nil
		},
	}
	mapsSvc := newServiceWithGeocoder(geo)
	repo := &countingRepo{
		loc: &database.Location{
			ID:          "paris_france",
			Name:        "Paris, France",
			ImageURL:    "https://storage.googleapis.com/bucket/paris.png",
			VideoURL:    "https://storage.googleapis.com/bucket/paris.mp4",
			LastUpdated: time.Now(),
		},
	}

	weatherSvc := weather.NewService(mapsSvc, noopGenAI{}, nil, repo)
	noopCallback := func(event, data string) {}

	// 1. Cold city request: maps=1, db=1 (2 upstream RPCs).
	if err := weatherSvc.GetWeatherFlow(t.Context(), "Paris", "", "", noopCallback); err != nil {
		t.Fatalf("cold city GetWeatherFlow error: %v", err)
	}
	if geo.callCount() != 1 || repo.calls() != 1 {
		t.Fatalf("cold city RPCs = (maps=%d, db=%d), want (maps=1, db=1)", geo.callCount(), repo.calls())
	}

	// 2. Warm repeat city request with different casing/whitespace: maps=0, db=1 (1 upstream RPC).
	geo.resetCalls()
	repo.reset()
	if err := weatherSvc.GetWeatherFlow(t.Context(), "  PARIS ", "", "", noopCallback); err != nil {
		t.Fatalf("warm city GetWeatherFlow error: %v", err)
	}
	if geo.callCount() != 0 || repo.calls() != 1 {
		t.Fatalf("warm city RPCs = (maps=%d, db=%d), want (maps=0, db=1)", geo.callCount(), repo.calls())
	}

	// 3. Cold coordinate request: maps=1, db=1 (2 upstream RPCs).
	geo.resetCalls()
	repo.reset()
	if err := weatherSvc.GetWeatherFlow(t.Context(), "", "37.7749", "-122.4194", noopCallback); err != nil {
		t.Fatalf("cold coord GetWeatherFlow error: %v", err)
	}
	if geo.callCount() != 1 || repo.calls() != 1 {
		t.Fatalf("cold coord RPCs = (maps=%d, db=%d), want (maps=1, db=1)", geo.callCount(), repo.calls())
	}

	// 4. Warm repeat coordinate request within same 0.01-degree cell: maps=0, db=1 (1 upstream RPC).
	geo.resetCalls()
	repo.reset()
	if err := weatherSvc.GetWeatherFlow(t.Context(), "", "37.7712", "-122.4188", noopCallback); err != nil {
		t.Fatalf("warm coord GetWeatherFlow error: %v", err)
	}
	if geo.callCount() != 0 || repo.calls() != 1 {
		t.Fatalf("warm coord RPCs = (maps=%d, db=%d), want (maps=0, db=1)", geo.callCount(), repo.calls())
	}
}

func TestGetCityLocation_LeaderCancelDoesNotFailWaiter(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})

	geo := &mockGeocoder{
		handler: func(ctx context.Context, r *gmaps.GeocodingRequest) ([]gmaps.GeocodingResult, error) {
			close(started)
			select {
			case <-release:
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				return cityResult("Tokyo, Japan", 35.6762, 139.6503), nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		},
	}
	svc := newServiceWithGeocoder(geo)

	leaderCtx, cancelLeader := context.WithCancel(t.Context())
	leaderErrCh := make(chan error, 1)
	go func() {
		_, _, _, err := svc.GetCityLocation(leaderCtx, "Tokyo")
		leaderErrCh <- err
	}()

	<-started

	waiterResCh := make(chan struct {
		city string
		err  error
	}, 1)
	go func() {
		city, _, _, err := svc.GetCityLocation(t.Context(), "tokyo")
		waiterResCh <- struct {
			city string
			err  error
		}{city: city, err: err}
	}()

	// Give the waiter a moment to attach to the in-flight singleflight call, then cancel leader.
	time.Sleep(20 * time.Millisecond)
	cancelLeader()

	if err := <-leaderErrCh; !errors.Is(err, context.Canceled) {
		t.Fatalf("leader GetCityLocation error = %v, want context.Canceled", err)
	}

	close(release)

	res := <-waiterResCh
	if res.err != nil {
		t.Fatalf("waiter GetCityLocation error = %v, want nil", res.err)
	}
	if res.city != "Tokyo, Japan" {
		t.Errorf("waiter GetCityLocation city = %q, want %q", res.city, "Tokyo, Japan")
	}
	if geo.callCount() != 1 {
		t.Errorf("upstream Geocode call count = %d, want 1", geo.callCount())
	}
}
