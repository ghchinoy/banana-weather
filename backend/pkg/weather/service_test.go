package weather

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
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
	db := &MockDB{Err: database.ErrNotFound}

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

func TestGetWeatherFlow_OversizedCoordinates(t *testing.T) {
	ctx := t.Context()
	svc := NewService(&MockMapService{}, &MockGenAI{}, &MockStorage{}, &MockDB{})

	origOut := log.Writer()
	t.Cleanup(func() { log.SetOutput(origOut) })

	var logBuf bytes.Buffer
	log.SetOutput(&logBuf)

	oversized := strings.Repeat("1", maxCoordLength+1)
	var errorMsg string
	callback := func(event, data string) {
		if event == "error" {
			errorMsg = data
		}
	}

	if err := svc.GetWeatherFlow(ctx, "", oversized, "20", callback); err == nil {
		t.Fatal("GetWeatherFlow(oversized lat) = nil, want error")
	}
	if errorMsg != "Invalid coordinates provided." {
		t.Errorf("error event = %q, want %q", errorMsg, "Invalid coordinates provided.")
	}
	if strings.Contains(logBuf.String(), oversized) {
		t.Errorf("oversized coordinate was logged: %q", logBuf.String())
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

// -- Thread-safe mocks for flight broadcaster tests --

type concurrentGenAI struct {
	mu          sync.Mutex
	imageBase64 string
	videoURI    string
	imageErr    error
	videoErr    error

	imageDelay time.Duration
	videoDelay time.Duration

	onImageStart func()
	imageGate    chan struct{}
	onVideoStart func()
	videoGate    chan struct{}

	imageCalls atomic.Int32
	videoCalls atomic.Int32
}

func (g *concurrentGenAI) GenerateImage(ctx context.Context, city, extra string, mode int) (string, error) {
	g.imageCalls.Add(1)
	if g.onImageStart != nil {
		g.onImageStart()
	}
	if g.imageGate != nil {
		select {
		case <-g.imageGate:
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	if g.imageDelay > 0 {
		select {
		case <-time.After(g.imageDelay):
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.imageBase64, g.imageErr
}

func (g *concurrentGenAI) GenerateVideo(ctx context.Context, inputURI, prompt string) (string, error) {
	g.videoCalls.Add(1)
	if g.onVideoStart != nil {
		g.onVideoStart()
	}
	if g.videoGate != nil {
		select {
		case <-g.videoGate:
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	if g.videoDelay > 0 {
		select {
		case <-time.After(g.videoDelay):
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.videoURI, g.videoErr
}

type concurrentStorage struct {
	gsURI       string
	publicURL   string
	err         error
	uploadCalls atomic.Int32
}

func (s *concurrentStorage) UploadImage(ctx context.Context, data, name string) (string, string, error) {
	s.uploadCalls.Add(1)
	return s.gsURI, s.publicURL, s.err
}

type concurrentDB struct {
	mu           sync.Mutex
	store        map[string]database.Location
	persistWrite bool
	upsertCalls  atomic.Int32
	lastUpsert   database.Location
}

func (d *concurrentDB) GetLocation(ctx context.Context, id string) (*database.Location, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.store != nil {
		if loc, ok := d.store[id]; ok {
			copyLoc := loc
			return &copyLoc, nil
		}
	}
	return nil, database.ErrNotFound
}

func (d *concurrentDB) UpsertLocation(ctx context.Context, loc database.Location) error {
	d.upsertCalls.Add(1)
	d.mu.Lock()
	defer d.mu.Unlock()
	d.lastUpsert = loc
	if d.persistWrite {
		if d.store == nil {
			d.store = make(map[string]database.Location)
		}
		d.store[loc.ID] = loc
	}
	return nil
}

type recordedEvent struct {
	event string
	data  string
}

func findEventData(events []recordedEvent, name string) (string, bool) {
	for _, ev := range events {
		if ev.event == name {
			return ev.data, true
		}
	}
	return "", false
}

func TestGetWeatherFlow_ConcurrentCacheMiss_CoalescesIntoSingleFlight(t *testing.T) {
	const callers = 5

	maps := &MockMapService{ResolvedCity: "London, UK"}
	genai := &concurrentGenAI{
		imageBase64: "shared-base64-image",
		videoURI:    "gs://bucket/london_video.mp4",
		imageDelay:  80 * time.Millisecond,
	}
	storage := &concurrentStorage{
		gsURI:     "gs://bucket/london_image.png",
		publicURL: "https://storage.googleapis.com/bucket/london_image.png",
	}
	db := &concurrentDB{}
	svc := NewService(maps, genai, storage, db)

	results := make([][]recordedEvent, callers)
	errs := make([]error, callers)

	startGate := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(callers)

	for i := range callers {
		go func(idx int) {
			defer wg.Done()
			<-startGate
			var evs []recordedEvent
			errs[idx] = svc.GetWeatherFlow(t.Context(), "London", "", "", func(event, data string) {
				evs = append(evs, recordedEvent{event: event, data: data})
			})
			results[idx] = evs
		}(i)
	}

	close(startGate)
	wg.Wait()

	if got := genai.imageCalls.Load(); got != 1 {
		t.Errorf("GenerateImage calls = %d, want 1", got)
	}
	if got := genai.videoCalls.Load(); got != 1 {
		t.Errorf("GenerateVideo calls = %d, want 1", got)
	}
	if got := storage.uploadCalls.Load(); got != 1 {
		t.Errorf("UploadImage calls = %d, want 1", got)
	}
	if got := db.upsertCalls.Load(); got != 2 {
		t.Errorf("UpsertLocation calls = %d, want 2", got)
	}

	wantVideo := "https://storage.googleapis.com/bucket/london_video.mp4"
	var sharedResult string
	for i := range callers {
		if errs[i] != nil {
			t.Errorf("caller %d returned error: %v", i, errs[i])
		}
		resData, ok := findEventData(results[i], "result")
		if !ok {
			t.Fatalf("caller %d missing result event; got %v", i, results[i])
		}
		var resp WeatherResponse
		if err := json.Unmarshal([]byte(resData), &resp); err != nil {
			t.Fatalf("caller %d invalid result JSON: %v", i, err)
		}
		if resp.City != "London, UK" || resp.ImageBase64 != "shared-base64-image" {
			t.Errorf("caller %d unexpected result payload: %+v", i, resp)
		}
		if i == 0 {
			sharedResult = resData
		} else if resData != sharedResult {
			t.Errorf("caller %d result payload differs from caller 0", i)
		}

		videoData, ok := findEventData(results[i], "video")
		if !ok {
			t.Fatalf("caller %d missing video event; got %v", i, results[i])
		}
		if videoData != wantVideo {
			t.Errorf("caller %d video = %q, want %q", i, videoData, wantVideo)
		}
	}

	svc.mu.Lock()
	remaining := len(svc.flights)
	svc.mu.Unlock()
	if remaining != 0 {
		t.Errorf("remaining active flights = %d, want 0", remaining)
	}
}

func TestGetWeatherFlow_FirstCallerCancelDoesNotInterruptFollower(t *testing.T) {
	imageStarted := make(chan struct{})
	imageGate := make(chan struct{})
	var startOnce sync.Once

	maps := &MockMapService{ResolvedCity: "San Francisco, CA, USA"}
	genai := &concurrentGenAI{
		imageBase64: "sf-image",
		videoURI:    "gs://bucket/sf_video.mp4",
		onImageStart: func() {
			startOnce.Do(func() { close(imageStarted) })
		},
		imageGate: imageGate,
	}
	storage := &concurrentStorage{
		gsURI:     "gs://bucket/sf_image.png",
		publicURL: "https://storage.googleapis.com/bucket/sf_image.png",
	}
	db := &concurrentDB{persistWrite: true}
	svc := NewService(maps, genai, storage, db)

	ctx1, cancel1 := context.WithCancel(t.Context())
	defer cancel1()

	errCh1 := make(chan error, 1)
	go func() {
		errCh1 <- svc.GetWeatherFlow(ctx1, "", "", "", func(event, data string) {})
	}()

	// Wait until leader has started the shared flight.
	<-imageStarted

	// Follower joins the active flight.
	followerDone := make(chan error, 1)
	var followerEvents []recordedEvent
	var followerMu sync.Mutex
	followerSubscribed := make(chan struct{})
	var subOnce sync.Once

	go func() {
		err := svc.GetWeatherFlow(t.Context(), "", "", "", func(event, data string) {
			followerMu.Lock()
			followerEvents = append(followerEvents, recordedEvent{event: event, data: data})
			followerMu.Unlock()
			if event == "status" && data == "Getting a banana image of the weather for San Francisco, CA, USA..." {
				subOnce.Do(func() { close(followerSubscribed) })
			}
		})
		followerDone <- err
	}()

	// Wait until follower has subscribed and received the replayed status event.
	<-followerSubscribed

	// Cancel the first caller mid-generation.
	cancel1()
	if err := <-errCh1; !errors.Is(err, context.Canceled) {
		t.Fatalf("first caller error = %v, want context.Canceled", err)
	}

	// Unblock generation and verify follower and Firestore persistence succeed.
	close(imageGate)
	if err := <-followerDone; err != nil {
		t.Fatalf("second caller error = %v, want nil", err)
	}

	followerMu.Lock()
	evs := append([]recordedEvent(nil), followerEvents...)
	followerMu.Unlock()

	if _, ok := findEventData(evs, "result"); !ok {
		t.Errorf("second caller missing result event; got %v", evs)
	}
	if videoURL, ok := findEventData(evs, "video"); !ok || videoURL != "https://storage.googleapis.com/bucket/sf_video.mp4" {
		t.Errorf("second caller video = (%q, %v), want https://storage.googleapis.com/bucket/sf_video.mp4", videoURL, ok)
	}

	if got := genai.imageCalls.Load(); got != 1 {
		t.Errorf("GenerateImage calls = %d, want 1", got)
	}
	if got := genai.videoCalls.Load(); got != 1 {
		t.Errorf("GenerateVideo calls = %d, want 1", got)
	}
	if got := db.upsertCalls.Load(); got != 2 {
		t.Errorf("UpsertLocation calls = %d, want 2", got)
	}
	db.mu.Lock()
	persisted := db.lastUpsert
	db.mu.Unlock()
	if persisted.ImageURL != "https://storage.googleapis.com/bucket/sf_image.png" ||
		persisted.VideoURL != "https://storage.googleapis.com/bucket/sf_video.mp4" {
		t.Errorf("final persisted location = %+v, want both ImageURL and VideoURL", persisted)
	}
}

func TestGetWeatherFlow_LateFollowerReplaysResultAndReceivesVideo(t *testing.T) {
	videoStarted := make(chan struct{})
	videoGate := make(chan struct{})
	var videoStartOnce sync.Once

	maps := &MockMapService{ResolvedCity: "Tokyo, Japan"}
	genai := &concurrentGenAI{
		imageBase64: "tokyo-image",
		videoURI:    "gs://bucket/tokyo_video.mp4",
		onVideoStart: func() {
			videoStartOnce.Do(func() { close(videoStarted) })
		},
		videoGate: videoGate,
	}
	storage := &concurrentStorage{
		gsURI:     "gs://bucket/tokyo_image.png",
		publicURL: "https://storage.googleapis.com/bucket/tokyo_image.png",
	}
	// Persist partial write in DB so we verify the late follower still joins the
	// active flight instead of short-circuiting on a partial cache hit without video.
	db := &concurrentDB{persistWrite: true}
	svc := NewService(maps, genai, storage, db)

	leaderDone := make(chan error, 1)
	go func() {
		leaderDone <- svc.GetWeatherFlow(t.Context(), "Tokyo", "", "", func(event, data string) {})
	}()

	// Wait until Gemini + upload + partial upsert finished and Veo is running.
	<-videoStarted

	lateResultSeen := make(chan struct{})
	var lateResultOnce sync.Once
	var lateEvents []recordedEvent
	var lateMu sync.Mutex
	lateDone := make(chan error, 1)

	go func() {
		lateDone <- svc.GetWeatherFlow(t.Context(), "Tokyo", "", "", func(event, data string) {
			lateMu.Lock()
			lateEvents = append(lateEvents, recordedEvent{event: event, data: data})
			lateMu.Unlock()
			if event == "result" {
				lateResultOnce.Do(func() { close(lateResultSeen) })
			}
		})
	}()

	// Late follower should immediately receive replayed result while Veo is still blocked.
	select {
	case <-lateResultSeen:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for late follower to receive replayed result event")
	}

	// Now allow Veo to complete.
	close(videoGate)

	if err := <-leaderDone; err != nil {
		t.Fatalf("leader error = %v, want nil", err)
	}
	if err := <-lateDone; err != nil {
		t.Fatalf("late follower error = %v, want nil", err)
	}

	lateMu.Lock()
	evs := append([]recordedEvent(nil), lateEvents...)
	lateMu.Unlock()

	if videoURL, ok := findEventData(evs, "video"); !ok || videoURL != "https://storage.googleapis.com/bucket/tokyo_video.mp4" {
		t.Errorf("late follower video = (%q, %v), want https://storage.googleapis.com/bucket/tokyo_video.mp4", videoURL, ok)
	}
	if got := genai.imageCalls.Load(); got != 1 {
		t.Errorf("GenerateImage calls = %d, want 1", got)
	}
	if got := genai.videoCalls.Load(); got != 1 {
		t.Errorf("GenerateVideo calls = %d, want 1", got)
	}
}

func TestGetWeatherFlow_FailedGenerateImageBroadcastsErrorAndClearsFlight(t *testing.T) {
	const callers = 3
	imgErr := errors.New("vertex quota exceeded")

	maps := &MockMapService{ResolvedCity: "Berlin, Germany"}
	genai := &concurrentGenAI{
		imageErr:   imgErr,
		imageDelay: 60 * time.Millisecond,
	}
	storage := &concurrentStorage{
		gsURI:     "gs://bucket/berlin_image.png",
		publicURL: "https://storage.googleapis.com/bucket/berlin_image.png",
	}
	db := &concurrentDB{}
	svc := NewService(maps, genai, storage, db)

	results := make([][]recordedEvent, callers)
	errs := make([]error, callers)

	startGate := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(callers)
	for i := range callers {
		go func(idx int) {
			defer wg.Done()
			<-startGate
			var evs []recordedEvent
			errs[idx] = svc.GetWeatherFlow(t.Context(), "Berlin", "", "", func(event, data string) {
				evs = append(evs, recordedEvent{event: event, data: data})
			})
			results[idx] = evs
		}(i)
	}

	close(startGate)
	wg.Wait()

	if got := genai.imageCalls.Load(); got != 1 {
		t.Errorf("initial failed GenerateImage calls = %d, want 1", got)
	}
	for i := range callers {
		if !errors.Is(errs[i], imgErr) {
			t.Errorf("caller %d error = %v, want %v", i, errs[i], imgErr)
		}
		errMsg, ok := findEventData(results[i], "error")
		if !ok || errMsg != "Failed to generate image for location." {
			t.Errorf("caller %d error event = (%q, %v), want %q", i, errMsg, ok, "Failed to generate image for location.")
		}
	}

	// Verify flight entry was cleared and a subsequent retry starts a fresh flight and succeeds.
	svc.mu.Lock()
	remaining := len(svc.flights)
	svc.mu.Unlock()
	if remaining != 0 {
		t.Fatalf("remaining active flights after error = %d, want 0", remaining)
	}

	genai.mu.Lock()
	genai.imageErr = nil
	genai.imageBase64 = "berlin-retry-image"
	genai.videoURI = "gs://bucket/berlin_video.mp4"
	genai.imageDelay = 0
	genai.mu.Unlock()

	var retryEvents []recordedEvent
	if err := svc.GetWeatherFlow(t.Context(), "Berlin", "", "", func(event, data string) {
		retryEvents = append(retryEvents, recordedEvent{event: event, data: data})
	}); err != nil {
		t.Fatalf("retry GetWeatherFlow error = %v, want nil", err)
	}
	if got := genai.imageCalls.Load(); got != 2 {
		t.Errorf("total GenerateImage calls after retry = %d, want 2", got)
	}
	if _, ok := findEventData(retryEvents, "result"); !ok {
		t.Errorf("retry missing result event; got %v", retryEvents)
	}
	if _, ok := findEventData(retryEvents, "video"); !ok {
		t.Errorf("retry missing video event; got %v", retryEvents)
	}
}

func TestGetWeatherFlow_SlowSubscriberDoesNotStallOthers(t *testing.T) {
	imageStarted := make(chan struct{})
	imageGate := make(chan struct{})
	var startOnce sync.Once

	maps := &MockMapService{ResolvedCity: "Madrid, Spain"}
	genai := &concurrentGenAI{
		imageBase64: "madrid-image",
		videoURI:    "gs://bucket/madrid_video.mp4",
		onImageStart: func() {
			startOnce.Do(func() { close(imageStarted) })
		},
		imageGate: imageGate,
	}
	storage := &concurrentStorage{
		gsURI:     "gs://bucket/madrid_image.png",
		publicURL: "https://storage.googleapis.com/bucket/madrid_image.png",
	}
	db := &concurrentDB{}
	svc := NewService(maps, genai, storage, db)

	slowBlock := make(chan struct{})
	slowDone := make(chan error, 1)
	go func() {
		slowDone <- svc.GetWeatherFlow(t.Context(), "Madrid", "", "", func(event, data string) {
			if event == "result" {
				<-slowBlock
			}
		})
	}()

	<-imageStarted

	fastDone := make(chan error, 1)
	var fastEvents []recordedEvent
	var fastMu sync.Mutex
	go func() {
		fastDone <- svc.GetWeatherFlow(t.Context(), "Madrid", "", "", func(event, data string) {
			fastMu.Lock()
			fastEvents = append(fastEvents, recordedEvent{event: event, data: data})
			fastMu.Unlock()
		})
	}()

	// Give fast follower a moment to subscribe, then unblock generation.
	time.Sleep(20 * time.Millisecond)
	close(imageGate)

	select {
	case err := <-fastDone:
		if err != nil {
			t.Fatalf("fast follower error = %v, want nil", err)
		}
	case <-time.After(2 * time.Second):
		close(slowBlock)
		t.Fatal("fast follower stalled behind slow subscriber")
	}

	close(slowBlock)
	if err := <-slowDone; err != nil {
		t.Fatalf("slow subscriber error = %v, want nil", err)
	}

	fastMu.Lock()
	evs := append([]recordedEvent(nil), fastEvents...)
	fastMu.Unlock()
	if _, ok := findEventData(evs, "video"); !ok {
		t.Errorf("fast follower missing video event; got %v", evs)
	}
}

type inMemoryLocationRepo struct {
	mu          sync.Mutex
	locs        map[string]database.Location
	getErr      error
	upsertCalls int
}

func (r *inMemoryLocationRepo) GetLocation(ctx context.Context, id string) (*database.Location, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.getErr != nil {
		return nil, r.getErr
	}
	loc, ok := r.locs[id]
	if !ok {
		return nil, database.ErrNotFound
	}
	copied := loc
	return &copied, nil
}

func (r *inMemoryLocationRepo) UpsertLocation(ctx context.Context, loc database.Location) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.upsertCalls++
	if r.locs == nil {
		r.locs = make(map[string]database.Location)
	}
	r.locs[loc.ID] = loc
	return nil
}

type countingGenAI struct {
	ImageBase64 string
	VideoURI    string
	ImageCalls  int
	VideoCalls  int
}

func (g *countingGenAI) GenerateImage(ctx context.Context, city, extra string, mode int) (string, error) {
	g.ImageCalls++
	return g.ImageBase64, nil
}

func (g *countingGenAI) GenerateVideo(ctx context.Context, inputURI, prompt string) (string, error) {
	g.VideoCalls++
	return g.VideoURI, nil
}

func TestGetWeatherFlow_StaleCuratedPresetPreserved(t *testing.T) {
	tests := []struct {
		name     string
		videoURL string
	}{
		{name: "without video", videoURL: ""},
		{name: "with video", videoURL: "https://storage.googleapis.com/curated/singapore.mp4"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			origPreset := database.Location{
				ID:          "singapore",
				Name:        "Singapore (Curated)",
				Category:    "Cities",
				ImageURL:    "https://storage.googleapis.com/curated/singapore.png",
				VideoURL:    tc.videoURL,
				IsPreset:    true,
				LastUpdated: time.Now().Add(-4 * time.Hour),
			}
			repo := &inMemoryLocationRepo{
				locs: map[string]database.Location{origPreset.ID: origPreset},
			}
			genai := &countingGenAI{ImageBase64: "generated", VideoURI: "gs://bucket/video.mp4"}
			storage := &MockStorage{PublicURL: "https://storage.googleapis.com/bucket/img.png", GsURI: "gs://bucket/img.png"}
			svc := NewService(&MockMapService{ResolvedCity: "Singapore"}, genai, storage, repo)

			var gotResult WeatherResponse
			var gotVideo string
			callback := func(event, data string) {
				switch event {
				case "result":
					_ = json.Unmarshal([]byte(data), &gotResult)
				case "video":
					gotVideo = data
				}
			}

			if err := svc.GetWeatherFlow(t.Context(), "Singapore", "", "", callback); err != nil {
				t.Fatalf("GetWeatherFlow(Singapore) = %v, want nil", err)
			}
			if gotResult.ImageURL != origPreset.ImageURL {
				t.Errorf("result ImageURL = %q, want %q", gotResult.ImageURL, origPreset.ImageURL)
			}
			if gotVideo != origPreset.VideoURL {
				t.Errorf("video event = %q, want %q", gotVideo, origPreset.VideoURL)
			}
			if genai.ImageCalls != 0 || genai.VideoCalls != 0 {
				t.Errorf("GenAI called (image=%d, video=%d), want (0, 0)", genai.ImageCalls, genai.VideoCalls)
			}
			if repo.upsertCalls != 0 {
				t.Errorf("UpsertLocation called %d times, want 0", repo.upsertCalls)
			}
			stored := repo.locs[origPreset.ID]
			if !stored.IsPreset || stored.Category != origPreset.Category {
				t.Errorf("curated preset mutated: %+v", stored)
			}
		})
	}
}

func TestGetWeatherFlow_PresetWithoutImageDoesNotOverwrite(t *testing.T) {
	origPreset := database.Location{
		ID:          "singapore",
		Name:        "Singapore (Curated)",
		Category:    "Cities",
		IsPreset:    true,
		LastUpdated: time.Now().Add(-4 * time.Hour),
	}
	repo := &inMemoryLocationRepo{
		locs: map[string]database.Location{origPreset.ID: origPreset},
	}
	genai := &countingGenAI{ImageBase64: "generated", VideoURI: "gs://bucket/video.mp4"}
	storage := &MockStorage{PublicURL: "https://storage.googleapis.com/bucket/img.png", GsURI: "gs://bucket/img.png"}
	svc := NewService(&MockMapService{ResolvedCity: "Singapore"}, genai, storage, repo)

	if err := svc.GetWeatherFlow(t.Context(), "Singapore", "", "", func(event, data string) {}); err != nil {
		t.Fatalf("GetWeatherFlow(Singapore) = %v, want nil", err)
	}
	if repo.upsertCalls != 0 {
		t.Errorf("UpsertLocation called %d times for preset without image, want 0", repo.upsertCalls)
	}
	stored := repo.locs[origPreset.ID]
	if !stored.IsPreset || stored.Category != "Cities" {
		t.Errorf("preset metadata mutated: %+v", stored)
	}
}

func TestGetWeatherFlow_TransientLookupErrorSkipsCacheWrite(t *testing.T) {
	origPreset := database.Location{
		ID:          "singapore",
		Name:        "Singapore (Curated)",
		Category:    "Cities",
		ImageURL:    "https://storage.googleapis.com/curated/singapore.png",
		IsPreset:    true,
		LastUpdated: time.Now().Add(-4 * time.Hour),
	}
	repo := &inMemoryLocationRepo{
		locs:   map[string]database.Location{origPreset.ID: origPreset},
		getErr: errors.New("firestore temporarily unavailable"),
	}
	genai := &countingGenAI{ImageBase64: "generated", VideoURI: "gs://bucket/video.mp4"}
	storage := &MockStorage{PublicURL: "https://storage.googleapis.com/bucket/img.png", GsURI: "gs://bucket/img.png"}
	svc := NewService(&MockMapService{ResolvedCity: "Singapore"}, genai, storage, repo)

	if err := svc.GetWeatherFlow(t.Context(), "Singapore", "", "", func(event, data string) {}); err != nil {
		t.Fatalf("GetWeatherFlow(Singapore) = %v, want nil", err)
	}
	if repo.upsertCalls != 0 {
		t.Errorf("UpsertLocation called %d times after transient lookup error, want 0", repo.upsertCalls)
	}
	stored := repo.locs[origPreset.ID]
	if !stored.IsPreset || stored.ImageURL != origPreset.ImageURL {
		t.Errorf("preset overwritten after transient lookup error: %+v", stored)
	}
}

func TestGetWeatherFlow_StaleNonPresetRefreshesCache(t *testing.T) {
	staleLoc := database.Location{
		ID:          sanitizeID("London, UK"),
		Name:        "London, UK",
		ImageURL:    "https://storage.googleapis.com/bucket/old.png",
		VideoURL:    "https://storage.googleapis.com/bucket/old.mp4",
		IsPreset:    false,
		LastUpdated: time.Now().Add(-4 * time.Hour),
	}
	repo := &inMemoryLocationRepo{
		locs: map[string]database.Location{staleLoc.ID: staleLoc},
	}
	genai := &countingGenAI{ImageBase64: "freshimg", VideoURI: "gs://bucket/fresh.mp4"}
	storage := &MockStorage{PublicURL: "https://storage.googleapis.com/bucket/fresh.png", GsURI: "gs://bucket/fresh.png"}
	svc := NewService(&MockMapService{ResolvedCity: "London, UK"}, genai, storage, repo)

	if err := svc.GetWeatherFlow(t.Context(), "London", "", "", func(event, data string) {}); err != nil {
		t.Fatalf("GetWeatherFlow(London) = %v, want nil", err)
	}
	if genai.ImageCalls != 1 || genai.VideoCalls != 1 {
		t.Errorf("GenAI called (image=%d, video=%d), want (1, 1)", genai.ImageCalls, genai.VideoCalls)
	}
	if repo.upsertCalls != 2 {
		t.Errorf("UpsertLocation called %d times, want 2 (image + video)", repo.upsertCalls)
	}
	stored := repo.locs[staleLoc.ID]
	if stored.IsPreset {
		t.Errorf("stored IsPreset = true, want false")
	}
	if stored.ImageURL != "https://storage.googleapis.com/bucket/fresh.png" {
		t.Errorf("stored ImageURL = %q, want fresh image URL", stored.ImageURL)
	}
	if stored.VideoURL != "https://storage.googleapis.com/bucket/fresh.mp4" {
		t.Errorf("stored VideoURL = %q, want fresh video URL", stored.VideoURL)
	}
}

// -- Generation concurrency semaphore tests --

type echoMapService struct{}

func (echoMapService) GetReverseGeocoding(ctx context.Context, lat, lng float64) (string, error) {
	return fmt.Sprintf("%.2f,%.2f", lat, lng), nil
}

func (echoMapService) GetCityLocation(ctx context.Context, city string) (string, float64, float64, error) {
	return city, 0, 0, nil
}

type cityGatedGenAI struct {
	mu          sync.Mutex
	gates       map[string]chan struct{}
	started     map[string]chan struct{}
	panicCities map[string]bool
	imageCalls  atomic.Int32
	videoCalls  atomic.Int32
}

func (g *cityGatedGenAI) GenerateImage(ctx context.Context, city, extra string, mode int) (string, error) {
	g.imageCalls.Add(1)

	g.mu.Lock()
	shouldPanic := g.panicCities[city]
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
	if shouldPanic {
		panic("simulated image generation panic for " + city)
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

func (g *cityGatedGenAI) GenerateVideo(ctx context.Context, inputURI, prompt string) (string, error) {
	g.videoCalls.Add(1)
	return "gs://bucket/video.mp4", nil
}

func TestGetWeatherFlow_GenerationSemaphore_AllowsCachedAndCoalesced(t *testing.T) {
	gateA := make(chan struct{})
	gateB := make(chan struct{})
	startedA := make(chan struct{})
	startedB := make(chan struct{})

	genai := &cityGatedGenAI{
		gates:   map[string]chan struct{}{"CityA": gateA, "CityB": gateB},
		started: map[string]chan struct{}{"CityA": startedA, "CityB": startedB},
	}
	storage := &concurrentStorage{
		gsURI:     "gs://bucket/img.png",
		publicURL: "https://storage.googleapis.com/bucket/img.png",
	}
	db := &concurrentDB{
		store: map[string]database.Location{
			sanitizeID("Paris, France"): {
				ID:          sanitizeID("Paris, France"),
				Name:        "Paris, France",
				ImageURL:    "https://storage.googleapis.com/bucket/paris.png",
				VideoURL:    "https://storage.googleapis.com/bucket/paris.mp4",
				IsPreset:    true,
				LastUpdated: time.Now(),
			},
		},
	}

	svc := NewService(echoMapService{}, genai, storage, db, WithMaxConcurrentGenerations(2))

	doneA := make(chan error, 1)
	doneB := make(chan error, 1)
	go func() {
		doneA <- svc.GetWeatherFlow(t.Context(), "CityA", "", "", func(event, data string) {})
	}()
	go func() {
		doneB <- svc.GetWeatherFlow(t.Context(), "CityB", "", "", func(event, data string) {})
	}()

	// Wait until both generation slots are saturated.
	<-startedA
	<-startedB

	// 1. Cached preset city must succeed immediately even while all generation slots are full.
	var cachedEvents []recordedEvent
	if err := svc.GetWeatherFlow(t.Context(), "Paris, France", "", "", func(event, data string) {
		cachedEvents = append(cachedEvents, recordedEvent{event: event, data: data})
	}); err != nil {
		t.Fatalf("cached city GetWeatherFlow error = %v, want nil", err)
	}
	if _, ok := findEventData(cachedEvents, "result"); !ok {
		t.Errorf("cached city missing result event; got %v", cachedEvents)
	}
	if videoURL, ok := findEventData(cachedEvents, "video"); !ok || videoURL != "https://storage.googleapis.com/bucket/paris.mp4" {
		t.Errorf("cached city video = (%q, %v), want paris.mp4", videoURL, ok)
	}

	// 2. Coalesced follower for an active flight must subscribe without consuming a slot.
	followerSubscribed := make(chan struct{})
	var subOnce sync.Once
	var followerMu sync.Mutex
	var followerEvents []recordedEvent
	followerDone := make(chan error, 1)
	go func() {
		followerDone <- svc.GetWeatherFlow(t.Context(), "CityA", "", "", func(event, data string) {
			followerMu.Lock()
			followerEvents = append(followerEvents, recordedEvent{event: event, data: data})
			followerMu.Unlock()
			if event == "status" && strings.Contains(data, "Getting a banana image") {
				subOnce.Do(func() { close(followerSubscribed) })
			}
		})
	}()

	select {
	case <-followerSubscribed:
	case <-time.After(2 * time.Second):
		close(gateA)
		close(gateB)
		t.Fatal("timed out waiting for coalesced follower to subscribe to CityA")
	}

	// Release both active flights.
	close(gateA)
	close(gateB)

	if err := <-doneA; err != nil {
		t.Fatalf("CityA error = %v, want nil", err)
	}
	if err := <-doneB; err != nil {
		t.Fatalf("CityB error = %v, want nil", err)
	}
	if err := <-followerDone; err != nil {
		t.Fatalf("CityA follower error = %v, want nil", err)
	}

	followerMu.Lock()
	fEvs := append([]recordedEvent(nil), followerEvents...)
	followerMu.Unlock()
	if _, ok := findEventData(fEvs, "result"); !ok {
		t.Errorf("coalesced follower missing result event; got %v", fEvs)
	}
	if _, ok := findEventData(fEvs, "video"); !ok {
		t.Errorf("coalesced follower missing video event; got %v", fEvs)
	}
	if got := genai.imageCalls.Load(); got != 2 {
		t.Errorf("GenerateImage calls = %d, want 2", got)
	}
	if got := len(svc.genSem); got != 0 {
		t.Errorf("remaining semaphore slots held = %d, want 0", got)
	}
}

func TestGetWeatherFlow_GenerationSemaphore_RejectsExtraAndRecovers(t *testing.T) {
	gateA := make(chan struct{})
	gateB := make(chan struct{})
	startedA := make(chan struct{})
	startedB := make(chan struct{})

	genai := &cityGatedGenAI{
		gates:   map[string]chan struct{}{"CityA": gateA, "CityB": gateB},
		started: map[string]chan struct{}{"CityA": startedA, "CityB": startedB},
	}
	storage := &concurrentStorage{
		gsURI:     "gs://bucket/img.png",
		publicURL: "https://storage.googleapis.com/bucket/img.png",
	}
	svc := NewService(echoMapService{}, genai, storage, &concurrentDB{}, WithMaxConcurrentGenerations(2))

	doneA := make(chan error, 1)
	doneB := make(chan error, 1)
	go func() {
		doneA <- svc.GetWeatherFlow(t.Context(), "CityA", "", "", func(event, data string) {})
	}()
	go func() {
		doneB <- svc.GetWeatherFlow(t.Context(), "CityB", "", "", func(event, data string) {})
	}()

	<-startedA
	<-startedB

	// 3rd distinct uncached city must be rejected with SSE error and ErrGenerationCapacityFull.
	var rejectedEvents []recordedEvent
	err := svc.GetWeatherFlow(t.Context(), "CityC", "", "", func(event, data string) {
		rejectedEvents = append(rejectedEvents, recordedEvent{event: event, data: data})
	})
	if !errors.Is(err, ErrGenerationCapacityFull) {
		t.Fatalf("CityC error = %v, want ErrGenerationCapacityFull", err)
	}
	errMsg, hasErr := findEventData(rejectedEvents, "error")
	if !hasErr || errMsg == "" {
		t.Errorf("CityC missing SSE error event; got %v", rejectedEvents)
	}

	// Rejected city must not be registered in svc.flights.
	svc.mu.Lock()
	_, registered := svc.flights[sanitizeID("CityC")]
	svc.mu.Unlock()
	if registered {
		t.Errorf("rejected CityC should not be registered in svc.flights")
	}
	if got := genai.imageCalls.Load(); got != 2 {
		t.Errorf("GenerateImage calls while full = %d, want 2", got)
	}

	// Complete one active flight (CityA), then CityC should succeed.
	close(gateA)
	if err := <-doneA; err != nil {
		t.Fatalf("CityA error = %v, want nil", err)
	}

	var retryEvents []recordedEvent
	if err := svc.GetWeatherFlow(t.Context(), "CityC", "", "", func(event, data string) {
		retryEvents = append(retryEvents, recordedEvent{event: event, data: data})
	}); err != nil {
		t.Fatalf("CityC retry after slot freed error = %v, want nil", err)
	}
	if _, ok := findEventData(retryEvents, "result"); !ok {
		t.Errorf("CityC retry missing result event; got %v", retryEvents)
	}
	if _, ok := findEventData(retryEvents, "video"); !ok {
		t.Errorf("CityC retry missing video event; got %v", retryEvents)
	}

	close(gateB)
	if err := <-doneB; err != nil {
		t.Fatalf("CityB error = %v, want nil", err)
	}
	if got := len(svc.genSem); got != 0 {
		t.Errorf("remaining semaphore slots held = %d, want 0", got)
	}
	svc.mu.Lock()
	remainingFlights := len(svc.flights)
	svc.mu.Unlock()
	if remainingFlights != 0 {
		t.Errorf("remaining active flights = %d, want 0", remainingFlights)
	}
}

func TestGetWeatherFlow_GenerationSemaphore_ReleasesSlotOnPanic(t *testing.T) {
	genai := &cityGatedGenAI{
		panicCities: map[string]bool{"PanicCity": true},
	}
	storage := &concurrentStorage{
		gsURI:     "gs://bucket/img.png",
		publicURL: "https://storage.googleapis.com/bucket/img.png",
	}
	svc := NewService(echoMapService{}, genai, storage, &concurrentDB{}, WithMaxConcurrentGenerations(1))

	var panicEvents []recordedEvent
	err := svc.GetWeatherFlow(t.Context(), "PanicCity", "", "", func(event, data string) {
		panicEvents = append(panicEvents, recordedEvent{event: event, data: data})
	})
	if err == nil || !strings.Contains(err.Error(), "panic") {
		t.Fatalf("PanicCity error = %v, want panic error", err)
	}
	if _, ok := findEventData(panicEvents, "error"); !ok {
		t.Errorf("PanicCity missing SSE error event; got %v", panicEvents)
	}
	if got := len(svc.genSem); got != 0 {
		t.Fatalf("semaphore slots held after panic = %d, want 0", got)
	}

	// Next distinct uncached city must acquire the freed slot and succeed.
	var nextEvents []recordedEvent
	if err := svc.GetWeatherFlow(t.Context(), "HealthyCity", "", "", func(event, data string) {
		nextEvents = append(nextEvents, recordedEvent{event: event, data: data})
	}); err != nil {
		t.Fatalf("HealthyCity after panic error = %v, want nil", err)
	}
	if _, ok := findEventData(nextEvents, "result"); !ok {
		t.Errorf("HealthyCity missing result event; got %v", nextEvents)
	}
	if got := len(svc.genSem); got != 0 {
		t.Errorf("semaphore slots held after HealthyCity = %d, want 0", got)
	}
}

func TestGetWeatherFlow_GenerationSemaphore_ReleasesSlotOnTimeoutAndDisconnect(t *testing.T) {
	t.Run("flight timeout releases slot", func(t *testing.T) {
		gate := make(chan struct{})
		defer close(gate)
		genai := &cityGatedGenAI{
			gates: map[string]chan struct{}{"SlowCity": gate},
		}
		storage := &concurrentStorage{
			gsURI:     "gs://bucket/img.png",
			publicURL: "https://storage.googleapis.com/bucket/img.png",
		}
		svc := NewService(echoMapService{}, genai, storage, &concurrentDB{}, WithMaxConcurrentGenerations(1))
		svc.flightTimeout = 40 * time.Millisecond

		err := svc.GetWeatherFlow(t.Context(), "SlowCity", "", "", func(event, data string) {})
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("SlowCity error = %v, want context.DeadlineExceeded", err)
		}
		if got := len(svc.genSem); got != 0 {
			t.Fatalf("semaphore slots held after timeout = %d, want 0", got)
		}

		// Subsequent uncached city succeeds.
		if err := svc.GetWeatherFlow(t.Context(), "FastCity", "", "", func(event, data string) {}); err != nil {
			t.Fatalf("FastCity after timeout error = %v, want nil", err)
		}
	})

	t.Run("client disconnect does not leak slot", func(t *testing.T) {
		started := make(chan struct{})
		gate := make(chan struct{})
		genai := &cityGatedGenAI{
			started: map[string]chan struct{}{"DisconnectCity": started},
			gates:   map[string]chan struct{}{"DisconnectCity": gate},
		}
		storage := &concurrentStorage{
			gsURI:     "gs://bucket/img.png",
			publicURL: "https://storage.googleapis.com/bucket/img.png",
		}
		svc := NewService(echoMapService{}, genai, storage, &concurrentDB{}, WithMaxConcurrentGenerations(1))

		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() {
			done <- svc.GetWeatherFlow(ctx, "DisconnectCity", "", "", func(event, data string) {})
		}()

		<-started
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("DisconnectCity error = %v, want context.Canceled", err)
		}

		// Unblock the detached flight and wait until it releases the slot.
		close(gate)
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if len(svc.genSem) == 0 {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		if got := len(svc.genSem); got != 0 {
			t.Fatalf("semaphore slots held after detached flight finished = %d, want 0", got)
		}

		if err := svc.GetWeatherFlow(t.Context(), "AfterDisconnect", "", "", func(event, data string) {}); err != nil {
			t.Fatalf("AfterDisconnect error = %v, want nil", err)
		}
	})
}

func TestGetWeatherFlow_GenerationSemaphore_ZeroOrNegativeIsUnlimited(t *testing.T) {
	for _, limit := range []int{0, -1} {
		t.Run(fmt.Sprintf("limit=%d", limit), func(t *testing.T) {
			gate := make(chan struct{})
			started1 := make(chan struct{})
			started2 := make(chan struct{})
			started3 := make(chan struct{})
			genai := &cityGatedGenAI{
				gates: map[string]chan struct{}{
					"City1": gate,
					"City2": gate,
					"City3": gate,
				},
				started: map[string]chan struct{}{
					"City1": started1,
					"City2": started2,
					"City3": started3,
				},
			}
			storage := &concurrentStorage{
				gsURI:     "gs://bucket/img.png",
				publicURL: "https://storage.googleapis.com/bucket/img.png",
			}
			svc := NewService(echoMapService{}, genai, storage, &concurrentDB{}, WithMaxConcurrentGenerations(limit))

			errs := make([]error, 3)
			var wg sync.WaitGroup
			for i, city := range []string{"City1", "City2", "City3"} {
				wg.Add(1)
				go func(idx int, c string) {
					defer wg.Done()
					errs[idx] = svc.GetWeatherFlow(t.Context(), c, "", "", func(event, data string) {})
				}(i, city)
			}

			// All 3 must enter GenerateImage concurrently.
			<-started1
			<-started2
			<-started3
			close(gate)
			wg.Wait()

			for i, err := range errs {
				if err != nil {
					t.Errorf("city %d error = %v, want nil", i+1, err)
				}
			}
		})
	}
}
