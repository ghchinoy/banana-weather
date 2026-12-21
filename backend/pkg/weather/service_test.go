package weather

import (
	"bytes"
	"context"
	"encoding/base64"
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
	ImageBytes    []byte
	ImageMIME     string
	AltText       string
	VideoURI      string
	Err           error
	LastVideoURI  string
	LastVideoMIME string
}

func (m *MockGenAI) GenerateImage(ctx context.Context, city string, extra string, mode int) ([]byte, string, string, error) {
	mime := m.ImageMIME
	if mime == "" {
		mime = "image/jpeg"
	}
	return m.ImageBytes, mime, m.AltText, m.Err
}
func (m *MockGenAI) GenerateVideo(ctx context.Context, inputURI, mimeType, prompt string) (string, error) {
	m.LastVideoURI = inputURI
	m.LastVideoMIME = mimeType
	return m.VideoURI, m.Err
}

type MockStorage struct {
	PublicURL    string
	GsURI        string
	Err          error
	LastData     []byte
	LastFileName string
	LastMIMEType string
	OnUpload     func()
}

func (m *MockStorage) UploadImage(ctx context.Context, data []byte, name string, mimeType string) (string, string, error) {
	m.LastData = append([]byte(nil), data...)
	m.LastFileName = name
	m.LastMIMEType = mimeType
	if m.OnUpload != nil {
		m.OnUpload()
	}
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
	genai := &MockGenAI{ImageBytes: []byte("raw-jpeg-bytes"), ImageMIME: "image/jpeg", VideoURI: "gs://bucket/video.mp4"}
	storage := &MockStorage{PublicURL: "https://storage.googleapis.com/bucket/image.jpg", GsURI: "gs://bucket/image.jpg"}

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
	mu         sync.Mutex
	imageBytes []byte
	imageMIME  string
	videoURI   string
	imageErr   error
	videoErr   error

	imageDelay time.Duration
	videoDelay time.Duration

	onImageStart func()
	imageGate    chan struct{}
	onVideoStart func()
	videoGate    chan struct{}

	imageCalls atomic.Int32
	videoCalls atomic.Int32
}

func (g *concurrentGenAI) GenerateImage(ctx context.Context, city, extra string, mode int) ([]byte, string, string, error) {
	g.imageCalls.Add(1)
	if g.onImageStart != nil {
		g.onImageStart()
	}
	if g.imageGate != nil {
		select {
		case <-g.imageGate:
		case <-ctx.Done():
			return nil, "", "", ctx.Err()
		}
	}
	if g.imageDelay > 0 {
		select {
		case <-time.After(g.imageDelay):
		case <-ctx.Done():
			return nil, "", "", ctx.Err()
		}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	mime := g.imageMIME
	if mime == "" {
		mime = "image/jpeg"
	}
	return g.imageBytes, mime, "", g.imageErr
}

func (g *concurrentGenAI) GenerateVideo(ctx context.Context, inputURI, mimeType, prompt string) (string, error) {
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

func (s *concurrentStorage) UploadImage(ctx context.Context, data []byte, name string, mimeType string) (string, string, error) {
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
		imageBytes: []byte("shared-jpeg-image"),
		imageMIME:  "image/jpeg",
		videoURI:   "gs://bucket/london_video.mp4",
		imageDelay: 80 * time.Millisecond,
	}
	storage := &concurrentStorage{
		gsURI:     "gs://bucket/london_image.jpg",
		publicURL: "https://storage.googleapis.com/bucket/london_image.jpg",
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
		if resp.City != "London, UK" || resp.ImageURL != "https://storage.googleapis.com/bucket/london_image.jpg" || resp.ImageBase64 != "" {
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
		imageBytes: []byte("sf-image"),
		imageMIME:  "image/jpeg",
		videoURI:   "gs://bucket/sf_video.mp4",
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
		imageBytes: []byte("tokyo-image"),
		imageMIME:  "image/jpeg",
		videoURI:   "gs://bucket/tokyo_video.mp4",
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
	genai.imageBytes = []byte("berlin-retry-image")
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
		imageBytes: []byte("madrid-image"),
		imageMIME:  "image/jpeg",
		videoURI:   "gs://bucket/madrid_video.mp4",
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
	ImageBytes []byte
	ImageMIME  string
	AltText    string
	VideoURI   string
	ImageCalls int
	VideoCalls int
}

func (g *countingGenAI) GenerateImage(ctx context.Context, city, extra string, mode int) ([]byte, string, string, error) {
	g.ImageCalls++
	mime := g.ImageMIME
	if mime == "" {
		mime = "image/jpeg"
	}
	return g.ImageBytes, mime, g.AltText, nil
}

func (g *countingGenAI) GenerateVideo(ctx context.Context, inputURI, mimeType, prompt string) (string, error) {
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
			genai := &countingGenAI{ImageBytes: []byte("generated"), VideoURI: "gs://bucket/video.mp4"}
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
	genai := &countingGenAI{ImageBytes: []byte("generated"), VideoURI: "gs://bucket/video.mp4"}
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
	genai := &countingGenAI{ImageBytes: []byte("generated"), VideoURI: "gs://bucket/video.mp4"}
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
	genai := &countingGenAI{ImageBytes: []byte("freshimg"), VideoURI: "gs://bucket/fresh.mp4"}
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

func TestExecuteGenerationPipeline_GCSFirstOrderAndCompactFlightPayload(t *testing.T) {
	rawJPEG := bytes.Repeat([]byte{0xFF, 0xD8, 0xFF, 0xE0}, 1024) // 4KB raw image
	var stepOrder []string
	videoStarted := make(chan struct{})
	videoGate := make(chan struct{})

	maps := &MockMapService{ResolvedCity: "Kyoto, Japan"}
	var gotVideoMIME string
	var gotVideoURI string
	genaiMock := &recordingGenAI{
		imageBytes: rawJPEG,
		imageMIME:  "image/jpeg",
		videoURI:   "gs://bucket/kyoto.mp4",
		onVideo: func(uri, mime string) {
			gotVideoURI = uri
			gotVideoMIME = mime
			close(videoStarted)
			<-videoGate
		},
	}
	storageMock := &MockStorage{
		GsURI:     "gs://bucket/kyoto.jpg",
		PublicURL: "https://storage.googleapis.com/bucket/kyoto.jpg",
		OnUpload: func() {
			stepOrder = append(stepOrder, "upload")
		},
	}
	db := &MockDB{Err: database.ErrNotFound}
	svc := NewService(maps, genaiMock, storageMock, db)

	var resultJSON string
	done := make(chan error, 1)
	go func() {
		done <- svc.GetWeatherFlow(t.Context(), "Kyoto", "", "", func(event, data string) {
			if event == "result" {
				stepOrder = append(stepOrder, "result")
				resultJSON = data
			}
		})
	}()

	<-videoStarted

	// Inspect active weatherFlight.resultPayload while Veo is in-flight.
	svc.mu.Lock()
	flight := svc.flights[sanitizeID("Kyoto, Japan")]
	svc.mu.Unlock()
	if flight == nil {
		t.Fatal("expected active weatherFlight during Veo generation")
	}
	flight.mu.Lock()
	storedPayload := flight.resultPayload
	flight.mu.Unlock()

	if len(storedPayload) == 0 || len(storedPayload) >= 512 {
		t.Errorf("weatherFlight.resultPayload len = %d, want 1..511 bytes (payload=%q)", len(storedPayload), storedPayload)
	}

	close(videoGate)
	if err := <-done; err != nil {
		t.Fatalf("GetWeatherFlow(Kyoto) = %v, want nil", err)
	}

	if len(stepOrder) != 2 || stepOrder[0] != "upload" || stepOrder[1] != "result" {
		t.Errorf("step order = %v, want [upload result]", stepOrder)
	}
	if !bytes.Equal(storageMock.LastData, rawJPEG) {
		t.Errorf("UploadImage received %d bytes, want exact raw JPEG bytes (%d)", len(storageMock.LastData), len(rawJPEG))
	}
	if storageMock.LastMIMEType != "image/jpeg" {
		t.Errorf("UploadImage mimeType = %q, want image/jpeg", storageMock.LastMIMEType)
	}
	if !strings.HasSuffix(storageMock.LastFileName, ".jpg") {
		t.Errorf("UploadImage fileName = %q, want .jpg suffix", storageMock.LastFileName)
	}
	if gotVideoURI != "gs://bucket/kyoto.jpg" || gotVideoMIME != "image/jpeg" {
		t.Errorf("GenerateVideo called with (%q, %q), want (%q, %q)", gotVideoURI, gotVideoMIME, "gs://bucket/kyoto.jpg", "image/jpeg")
	}

	var resp WeatherResponse
	if err := json.Unmarshal([]byte(resultJSON), &resp); err != nil {
		t.Fatalf("unmarshal result JSON: %v", err)
	}
	if resp.ImageURL != "https://storage.googleapis.com/bucket/kyoto.jpg" {
		t.Errorf("result ImageURL = %q, want https://storage.googleapis.com/bucket/kyoto.jpg", resp.ImageURL)
	}
	if resp.ImageBase64 != "" {
		t.Errorf("result ImageBase64 = %q, want empty", resp.ImageBase64)
	}
}

type recordingGenAI struct {
	imageBytes []byte
	imageMIME  string
	altText    string
	videoURI   string
	onVideo    func(uri, mime string)
}

func (r *recordingGenAI) GenerateImage(ctx context.Context, city, extra string, mode int) ([]byte, string, string, error) {
	return r.imageBytes, r.imageMIME, r.altText, nil
}

func (r *recordingGenAI) GenerateVideo(ctx context.Context, inputURI, mimeType, prompt string) (string, error) {
	if r.onVideo != nil {
		r.onVideo(inputURI, mimeType)
	}
	return r.videoURI, nil
}

func TestExecuteGenerationPipeline_FallbackToBase64WhenStorageNil(t *testing.T) {
	rawImg := []byte("fallback-raw-image-bytes")
	maps := &MockMapService{ResolvedCity: "Oslo, Norway"}
	genaiMock := &MockGenAI{ImageBytes: rawImg, ImageMIME: "image/jpeg", VideoURI: "gs://bucket/oslo.mp4"}
	db := &MockDB{Err: database.ErrNotFound}

	svc := NewService(maps, genaiMock, nil, db)

	var resultJSON string
	var gotVideo bool
	err := svc.GetWeatherFlow(t.Context(), "Oslo", "", "", func(event, data string) {
		switch event {
		case "result":
			resultJSON = data
		case "video":
			gotVideo = true
		}
	})
	if err != nil {
		t.Fatalf("GetWeatherFlow(Oslo) = %v, want nil", err)
	}
	if gotVideo {
		t.Errorf("unexpected video event when storage is nil")
	}
	var resp WeatherResponse
	if err := json.Unmarshal([]byte(resultJSON), &resp); err != nil {
		t.Fatalf("unmarshal result JSON: %v", err)
	}
	if resp.ImageURL != "" {
		t.Errorf("result ImageURL = %q, want empty when storage is nil", resp.ImageURL)
	}
	wantB64 := base64.StdEncoding.EncodeToString(rawImg)
	if resp.ImageBase64 != wantB64 {
		t.Errorf("result ImageBase64 = %q, want %q", resp.ImageBase64, wantB64)
	}
}

func TestExecuteGenerationPipeline_FallbackToBase64WhenUploadFails(t *testing.T) {
	rawImg := []byte("upload-failed-raw-image")
	maps := &MockMapService{ResolvedCity: "Zurich, Switzerland"}
	genaiMock := &MockGenAI{ImageBytes: rawImg, ImageMIME: "image/png", VideoURI: "gs://bucket/zurich.mp4"}
	storageMock := &MockStorage{Err: errors.New("gcs unavailable")}
	db := &MockDB{Err: database.ErrNotFound}

	svc := NewService(maps, genaiMock, storageMock, db)

	var resultJSON string
	var gotVideo bool
	err := svc.GetWeatherFlow(t.Context(), "Zurich", "", "", func(event, data string) {
		switch event {
		case "result":
			resultJSON = data
		case "video":
			gotVideo = true
		}
	})
	if err != nil {
		t.Fatalf("GetWeatherFlow(Zurich) = %v, want nil", err)
	}
	if gotVideo {
		t.Errorf("unexpected video event when upload fails")
	}
	if !strings.HasSuffix(storageMock.LastFileName, ".png") {
		t.Errorf("UploadImage fileName = %q, want .png suffix for image/png", storageMock.LastFileName)
	}
	var resp WeatherResponse
	if err := json.Unmarshal([]byte(resultJSON), &resp); err != nil {
		t.Fatalf("unmarshal result JSON: %v", err)
	}
	if resp.ImageURL != "" {
		t.Errorf("result ImageURL = %q, want empty when upload fails", resp.ImageURL)
	}
	wantB64 := base64.StdEncoding.EncodeToString(rawImg)
	if resp.ImageBase64 != wantB64 {
		t.Errorf("result ImageBase64 = %q, want %q", resp.ImageBase64, wantB64)
	}
}

func TestGetWeatherFlow_AltTextCacheHitAndGeneration(t *testing.T) {
	t.Run("cache hit propagates cached alt_text", func(t *testing.T) {
		wantAlt := "Clear 75°F skies over a miniature Lisbon tramway."
		locID := sanitizeID("Lisbon, Portugal")
		repo := &inMemoryLocationRepo{
			locs: map[string]database.Location{
				locID: {
					ID:          locID,
					Name:        "Lisbon, Portugal",
					ImageURL:    "https://storage.googleapis.com/bucket/lisbon.png",
					AltText:     wantAlt,
					LastUpdated: time.Now(),
				},
			},
		}
		svc := NewService(
			&MockMapService{ResolvedCity: "Lisbon, Portugal"},
			&MockGenAI{},
			&MockStorage{},
			repo,
		)

		var gotResp WeatherResponse
		err := svc.GetWeatherFlow(t.Context(), "Lisbon", "", "", func(event, data string) {
			if event == "result" {
				_ = json.Unmarshal([]byte(data), &gotResp)
			}
		})
		if err != nil {
			t.Fatalf("GetWeatherFlow(cache hit) = %v, want nil", err)
		}
		if gotResp.AltText != wantAlt {
			t.Errorf("cache hit AltText = %q, want %q", gotResp.AltText, wantAlt)
		}
	})

	t.Run("new generation emits and persists alt_text", func(t *testing.T) {
		wantAlt := "Light snow and 28°F in Reykjavik with miniature colorful rooftops."
		repo := &inMemoryLocationRepo{locs: map[string]database.Location{}}
		genai := &countingGenAI{
			ImageBytes: []byte("img-bytes"),
			AltText:    wantAlt,
			VideoURI:   "gs://bucket/reykjavik.mp4",
		}
		storage := &MockStorage{
			PublicURL: "https://storage.googleapis.com/bucket/reykjavik.jpg",
			GsURI:     "gs://bucket/reykjavik.jpg",
		}
		svc := NewService(&MockMapService{ResolvedCity: "Reykjavik, Iceland"}, genai, storage, repo)

		var gotResp WeatherResponse
		err := svc.GetWeatherFlow(t.Context(), "Reykjavik", "", "", func(event, data string) {
			if event == "result" {
				_ = json.Unmarshal([]byte(data), &gotResp)
			}
		})
		if err != nil {
			t.Fatalf("GetWeatherFlow(new gen) = %v, want nil", err)
		}
		if gotResp.AltText != wantAlt {
			t.Errorf("SSE result AltText = %q, want %q", gotResp.AltText, wantAlt)
		}
		stored := repo.locs[sanitizeID("Reykjavik, Iceland")]
		if stored.AltText != wantAlt {
			t.Errorf("persisted Location.AltText = %q, want %q", stored.AltText, wantAlt)
		}
	})

	t.Run("absent alt_text omits json key and still delivers image", func(t *testing.T) {
		repo := &inMemoryLocationRepo{locs: map[string]database.Location{}}
		genai := &countingGenAI{
			ImageBytes: []byte("img-bytes"),
			AltText:    "",
			VideoURI:   "gs://bucket/oslo.mp4",
		}
		storage := &MockStorage{
			PublicURL: "https://storage.googleapis.com/bucket/oslo.jpg",
			GsURI:     "gs://bucket/oslo.jpg",
		}
		svc := NewService(&MockMapService{ResolvedCity: "Oslo, Norway"}, genai, storage, repo)

		var rawResult string
		err := svc.GetWeatherFlow(t.Context(), "Oslo", "", "", func(event, data string) {
			if event == "result" {
				rawResult = data
			}
		})
		if err != nil {
			t.Fatalf("GetWeatherFlow(empty alt_text) = %v, want nil", err)
		}
		if strings.Contains(rawResult, "alt_text") {
			t.Errorf("result JSON unexpectedly contains alt_text when empty: %s", rawResult)
		}
	})
}

type echoMapService struct{}

func (e *echoMapService) GetReverseGeocoding(ctx context.Context, lat, lng float64) (string, error) {
	return fmt.Sprintf("%.2f,%.2f", lat, lng), nil
}

func (e *echoMapService) GetCityLocation(ctx context.Context, city string) (string, float64, float64, error) {
	return city, 0, 0, nil
}

func TestGetWeatherFlow_EnforcesMaxFlightsAndAllowsCoalescing(t *testing.T) {
	imageStarted := make(chan string, 10)
	imageGate := make(chan struct{})

	genai := &concurrentGenAI{
		imageBytes: []byte("bounded-image"),
		imageMIME:  "image/jpeg",
		videoURI:   "gs://bucket/bounded_video.mp4",
		onImageStart: func() {
			imageStarted <- "started"
		},
		imageGate: imageGate,
	}
	storage := &concurrentStorage{
		gsURI:     "gs://bucket/bounded_image.jpg",
		publicURL: "https://storage.googleapis.com/bucket/bounded_image.jpg",
	}
	db := &concurrentDB{}
	svc := NewService(&echoMapService{}, genai, storage, db)
	svc.SetMaxFlights(2)

	errCh1 := make(chan error, 1)
	errCh2 := make(chan error, 1)
	go func() {
		errCh1 <- svc.GetWeatherFlow(t.Context(), "City1", "", "", func(event, data string) {})
	}()
	go func() {
		errCh2 <- svc.GetWeatherFlow(t.Context(), "City2", "", "", func(event, data string) {})
	}()

	// Wait until both flights have started GenerateImage.
	for range 2 {
		select {
		case <-imageStarted:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for initial 2 flights to start")
		}
	}

	// A 3rd distinct city must be rejected with ErrTooManyFlights and an SSE error event.
	var thirdEvents []recordedEvent
	err3 := svc.GetWeatherFlow(t.Context(), "City3", "", "", func(event, data string) {
		thirdEvents = append(thirdEvents, recordedEvent{event: event, data: data})
	})
	if !errors.Is(err3, ErrTooManyFlights) {
		t.Fatalf("3rd distinct city error = %v, want ErrTooManyFlights", err3)
	}
	if errMsg, ok := findEventData(thirdEvents, "error"); !ok || errMsg != "Server busy. Please try again shortly." {
		t.Errorf("3rd distinct city error event = (%q, %v), want %q", errMsg, ok, "Server busy. Please try again shortly.")
	}
	if got := genai.imageCalls.Load(); got != 2 {
		t.Errorf("GenerateImage calls while at cap = %d, want 2", got)
	}

	// A follower joining an already-active flight (City1) must still coalesce even at cap.
	followerSubscribed := make(chan struct{})
	var subOnce sync.Once
	var followerEvents []recordedEvent
	var followerMu sync.Mutex
	followerDone := make(chan error, 1)
	go func() {
		followerDone <- svc.GetWeatherFlow(t.Context(), "City1", "", "", func(event, data string) {
			followerMu.Lock()
			followerEvents = append(followerEvents, recordedEvent{event: event, data: data})
			followerMu.Unlock()
			if event == "status" && strings.Contains(data, "City1") {
				subOnce.Do(func() { close(followerSubscribed) })
			}
		})
	}()

	select {
	case <-followerSubscribed:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for City1 follower to coalesce at capacity")
	}

	// Unblock generation and verify all 3 active callers succeed with only 2 GenerateImage calls.
	close(imageGate)

	for name, ch := range map[string]chan error{"City1": errCh1, "City2": errCh2, "City1 follower": followerDone} {
		if err := <-ch; err != nil {
			t.Fatalf("%s returned error = %v, want nil", name, err)
		}
	}
	if got := genai.imageCalls.Load(); got != 2 {
		t.Errorf("GenerateImage calls after coalesced completion = %d, want 2", got)
	}

	followerMu.Lock()
	fEvs := append([]recordedEvent(nil), followerEvents...)
	followerMu.Unlock()
	if _, ok := findEventData(fEvs, "result"); !ok {
		t.Errorf("City1 follower missing result event; got %v", fEvs)
	}

	// Once active flights finish, City3 should succeed.
	if err := svc.GetWeatherFlow(t.Context(), "City3", "", "", func(event, data string) {}); err != nil {
		t.Fatalf("City3 after capacity freed error = %v, want nil", err)
	}
	if got := genai.imageCalls.Load(); got != 3 {
		t.Errorf("GenerateImage calls after City3 retry = %d, want 3", got)
	}
}

func TestGetWeatherFlow_CancelsOrphanedFlightWhenLastSubscriberDisconnects(t *testing.T) {
	imageStarted := make(chan struct{})
	imageCanceled := make(chan struct{})
	var startOnce, cancelOnce sync.Once

	genai := &orphanTrackingGenAI{
		imageBytes: []byte("oslo-image"),
		imageMIME:  "image/jpeg",
		videoURI:   "gs://bucket/oslo_video.mp4",
		onStart: func() {
			startOnce.Do(func() { close(imageStarted) })
		},
		onCancel: func() {
			cancelOnce.Do(func() { close(imageCanceled) })
		},
	}
	storage := &concurrentStorage{
		gsURI:     "gs://bucket/oslo_image.jpg",
		publicURL: "https://storage.googleapis.com/bucket/oslo_image.jpg",
	}
	db := &concurrentDB{}
	svc := NewService(&echoMapService{}, genai, storage, db)
	svc.SetMaxFlights(1)

	ctx, cancel := context.WithCancel(t.Context())
	errCh := make(chan error, 1)
	go func() {
		errCh <- svc.GetWeatherFlow(ctx, "Oslo", "", "", func(event, data string) {})
	}()

	select {
	case <-imageStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for Oslo flight to start")
	}

	// Disconnect the sole subscriber.
	cancel()
	if err := <-errCh; !errors.Is(err, context.Canceled) {
		t.Fatalf("caller error = %v, want context.Canceled", err)
	}

	// Verify the orphaned flight's context is canceled promptly.
	select {
	case <-imageCanceled:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for orphaned GenerateImage to observe context cancellation")
	}

	// Wait briefly for finishFlight to clear activeFlights.
	deadline := time.Now().Add(2 * time.Second)
	for {
		svc.mu.Lock()
		active := svc.activeFlights
		flightsLen := len(svc.flights)
		svc.mu.Unlock()
		if active == 0 && flightsLen == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("flight state not cleaned up after cancel: activeFlights=%d len(flights)=%d", active, flightsLen)
		}
		time.Sleep(10 * time.Millisecond)
	}

	if got := genai.videoCalls.Load(); got != 0 {
		t.Errorf("GenerateVideo calls after orphaned cancel = %d, want 0", got)
	}

	// A subsequent request for Oslo must start a fresh flight and succeed.
	genai.blockImage.Store(false)
	var retryEvents []recordedEvent
	if err := svc.GetWeatherFlow(t.Context(), "Oslo", "", "", func(event, data string) {
		retryEvents = append(retryEvents, recordedEvent{event: event, data: data})
	}); err != nil {
		t.Fatalf("retry Oslo error = %v, want nil", err)
	}
	if _, ok := findEventData(retryEvents, "result"); !ok {
		t.Errorf("retry Oslo missing result event; got %v", retryEvents)
	}
}

type orphanTrackingGenAI struct {
	imageBytes []byte
	imageMIME  string
	videoURI   string
	blockImage atomic.Bool
	onStart    func()
	onCancel   func()
	imageCalls atomic.Int32
	videoCalls atomic.Int32
}

func (g *orphanTrackingGenAI) GenerateImage(ctx context.Context, city, extra string, mode int) ([]byte, string, string, error) {
	call := g.imageCalls.Add(1)
	if call == 1 {
		g.blockImage.Store(true)
	}
	if g.onStart != nil {
		g.onStart()
	}
	if g.blockImage.Load() {
		<-ctx.Done()
		if g.onCancel != nil {
			g.onCancel()
		}
		return nil, "", "", ctx.Err()
	}
	mime := g.imageMIME
	if mime == "" {
		mime = "image/jpeg"
	}
	return g.imageBytes, mime, "", nil
}

func (g *orphanTrackingGenAI) GenerateVideo(ctx context.Context, inputURI, mimeType, prompt string) (string, error) {
	g.videoCalls.Add(1)
	return g.videoURI, nil
}
