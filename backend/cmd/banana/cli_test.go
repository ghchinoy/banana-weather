package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"banana-weather/pkg/database"
)

func setTestEnv(t *testing.T) {
	t.Helper()
	t.Setenv("GOOGLE_CLOUD_PROJECT", "test-project")
	t.Setenv("GENMEDIA_BUCKET", "test-bucket")
	t.Setenv("GOOGLE_MAPS_API_KEY", "test-key")
}

func writeTestCSV(t testing.TB, content string) string {
	t.Helper()
	tmpCSV := filepath.Join(t.TempDir(), "presets.csv")
	if err := os.WriteFile(tmpCSV, []byte(content), 0o600); err != nil {
		t.Fatalf("os.WriteFile(%q) = %v", tmpCSV, err)
	}
	return tmpCSV
}

type fakePresetStore struct {
	mu             sync.Mutex
	presets        []database.Location
	locations      map[string]database.Location
	upserted       map[string]database.Location
	upsertCounts   map[string]int
	getPresetsCnt  atomic.Int32
	getLocationCnt atomic.Int32
	getPresetsErr  error
}

func newFakePresetStore(presets []database.Location, nonPresets ...database.Location) *fakePresetStore {
	locs := make(map[string]database.Location, len(presets)+len(nonPresets))
	for _, p := range presets {
		locs[p.ID] = p
	}
	for _, np := range nonPresets {
		locs[np.ID] = np
	}
	return &fakePresetStore{
		presets:      presets,
		locations:    locs,
		upserted:     make(map[string]database.Location),
		upsertCounts: make(map[string]int),
	}
}

func (f *fakePresetStore) GetPresets(ctx context.Context) ([]database.Location, error) {
	f.getPresetsCnt.Add(1)
	if f.getPresetsErr != nil {
		return nil, f.getPresetsErr
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]database.Location, len(f.presets))
	copy(out, f.presets)
	return out, nil
}

func (f *fakePresetStore) GetLocation(ctx context.Context, id string) (*database.Location, error) {
	f.getLocationCnt.Add(1)
	f.mu.Lock()
	defer f.mu.Unlock()
	loc, ok := f.locations[id]
	if !ok {
		return nil, database.ErrNotFound
	}
	copyLoc := loc
	return &copyLoc, nil
}

func (f *fakePresetStore) UpsertLocation(ctx context.Context, loc database.Location) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.upserted[loc.ID] = loc
	f.upsertCounts[loc.ID]++
	return nil
}

type fakeMediaGenerator struct {
	delay     time.Duration
	failCity  string
	onStart   func(city string)
	active    atomic.Int32
	maxActive atomic.Int32
	calls     atomic.Int32
}

func (f *fakeMediaGenerator) GenerateImage(ctx context.Context, city string, extraContext string, promptMode int) ([]byte, string, string, error) {
	f.calls.Add(1)
	cur := f.active.Add(1)
	for {
		prev := f.maxActive.Load()
		if cur <= prev || f.maxActive.CompareAndSwap(prev, cur) {
			break
		}
	}
	defer f.active.Add(-1)

	if f.onStart != nil {
		f.onStart(city)
	}

	if f.delay > 0 {
		select {
		case <-ctx.Done():
			return nil, "", "", ctx.Err()
		case <-time.After(f.delay):
		}
	}

	if f.failCity != "" && city == f.failCity {
		return nil, "", "", errors.New("simulated image generation failure")
	}
	return []byte("fake-image"), "image/jpeg", "fake alt text for " + city, nil
}

func (f *fakeMediaGenerator) GenerateVideo(ctx context.Context, inputImageURI string, inputImageMIMEType string, prompt string) (string, error) {
	return "gs://test-bucket/videos/" + filepath.Base(inputImageURI) + ".mp4", nil
}

type fakeImageUploader struct {
	calls atomic.Int32
}

func (f *fakeImageUploader) UploadImage(ctx context.Context, data []byte, fileName string, mimeType string) (string, string, error) {
	f.calls.Add(1)
	return "gs://test-bucket/" + fileName, "https://storage.googleapis.com/test-bucket/" + fileName, nil
}

func TestGenerate_ConflictingFlags(t *testing.T) {
	setTestEnv(t)

	rootCmd.SetArgs([]string{"generate", "--csv", "presets.csv", "--id", "london"})
	err := rootCmd.Execute()
	if err == nil {
		t.Fatal("rootCmd.Execute(generate --csv --id) = nil, want conflicting-flags error")
	}
	if !strings.Contains(err.Error(), "cannot specify both --csv and single-location flags") {
		t.Errorf("rootCmd.Execute(generate --csv --id) error = %q, want message containing 'cannot specify both --csv and single-location flags'", err.Error())
	}
}

func TestGenerate_InvalidConcurrency(t *testing.T) {
	setTestEnv(t)
	t.Cleanup(func() {
		_ = generateCmd.Flags().Set("concurrency", fmt.Sprintf("%d", defaultBatchConcurrency))
	})

	for _, badVal := range []string{"0", "-2"} {
		rootCmd.SetArgs([]string{"generate", "--csv", "presets.csv", "--id", "", "--name", "", "--city", "", "--concurrency", badVal, "--dry-run"})
		err := rootCmd.Execute()
		if err == nil {
			t.Fatalf("rootCmd.Execute(generate --concurrency %s) = nil, want validation error", badVal)
		}
		if !strings.Contains(err.Error(), "--concurrency must be at least 1") {
			t.Errorf("rootCmd.Execute(generate --concurrency %s) error = %q, want '--concurrency must be at least 1'", badVal, err.Error())
		}
	}
}

func TestGenerate_SingleDryRun(t *testing.T) {
	setTestEnv(t)

	rootCmd.SetArgs([]string{"generate", "--csv", "", "--id", "tokyo", "--name", "Tokyo, Japan", "--city", "Tokyo", "--dry-run"})
	if err := rootCmd.Execute(); err != nil {
		t.Fatalf("rootCmd.Execute(generate single --dry-run) = %v, want nil", err)
	}
}

func TestGenerate_BatchDryRun(t *testing.T) {
	setTestEnv(t)

	tmpCSV := writeTestCSV(t, "id,name,city,category,context\ntokyo,Tokyo,Tokyo,Cities,\narrakis,Arrakis,Arrakeen,Sci-Fi,Desert planet\n")

	rootCmd.SetArgs([]string{"generate", "--csv", tmpCSV, "--id", "", "--name", "", "--city", "", "--dry-run"})
	if err := rootCmd.Execute(); err != nil {
		t.Fatalf("rootCmd.Execute(generate batch --dry-run) = %v, want nil", err)
	}
}

func TestRunBatchMode_PrefetchesPresetsOnceMetadataOnly(t *testing.T) {
	csvPath := writeTestCSV(t, strings.Join([]string{
		"id,name,city,category,context",
		"tokyo,Tokyo Updated,Tokyo,Cities,",
		"paris,Paris Updated,Paris,Cities,",
		"london,London Updated,London,Cities,",
		"cairo,Cairo Updated,Cairo,Cities,",
		"arrakis,Arrakis Updated,Arrakeen,Sci-Fi,Dunes",
	}, "\n")+"\n")

	existing := []database.Location{
		{ID: "tokyo", Name: "Tokyo", Category: "Old", ImageURL: "https://img/tokyo.png", VideoURL: "https://vid/tokyo.mp4", IsPreset: true},
		{ID: "paris", Name: "Paris", Category: "Old", ImageURL: "https://img/paris.png", VideoURL: "https://vid/paris.mp4", IsPreset: true},
		{ID: "london", Name: "London", Category: "Old", ImageURL: "https://img/london.png", VideoURL: "https://vid/london.mp4", IsPreset: true},
		{ID: "cairo", Name: "Cairo", Category: "Old", ImageURL: "https://img/cairo.png", VideoURL: "https://vid/cairo.mp4", IsPreset: true},
		{ID: "arrakis", Name: "Arrakis", Category: "Old", ImageURL: "https://img/arrakis.png", VideoURL: "https://vid/arrakis.mp4", IsPreset: true},
	}

	store := newFakePresetStore(existing)
	gen := &fakeMediaGenerator{}
	uploader := &fakeImageUploader{}

	if err := runBatchMode(context.Background(), csvPath, false, 3, gen, uploader, store); err != nil {
		t.Fatalf("runBatchMode() = %v, want nil", err)
	}

	if got := store.getPresetsCnt.Load(); got != 1 {
		t.Errorf("GetPresets call count = %d, want 1", got)
	}
	if got := store.getLocationCnt.Load(); got != 0 {
		t.Errorf("GetLocation call count = %d, want 0 for prefetched presets", got)
	}
	if got := gen.calls.Load(); got != 0 {
		t.Errorf("GenerateImage call count = %d, want 0 on metadata-only run", got)
	}
	if got := uploader.calls.Load(); got != 0 {
		t.Errorf("UploadImage call count = %d, want 0 on metadata-only run", got)
	}

	if len(store.upserted) != 5 {
		t.Fatalf("upserted count = %d, want 5", len(store.upserted))
	}
	gotTokyo := store.upserted["tokyo"]
	if gotTokyo.Name != "Tokyo Updated" || gotTokyo.Category != "Cities" || !gotTokyo.IsPreset || gotTokyo.ImageURL != "https://img/tokyo.png" {
		t.Errorf("upserted tokyo = %+v, want updated metadata with preserved ImageURL", gotTokyo)
	}
}

func TestRunBatchMode_FallbackGetLocationOnMapMiss(t *testing.T) {
	csvPath := writeTestCSV(t, strings.Join([]string{
		"id,name,city,category,context",
		"usercity,User City Promoted,UserCity,Cities,",
		"newcity,New City,NewCity,Cities,",
	}, "\n")+"\n")

	userDoc := database.Location{
		ID:       "usercity",
		Name:     "User City",
		Category: "User",
		ImageURL: "https://img/usercity.png",
		VideoURL: "https://vid/usercity.mp4",
		IsPreset: false,
	}

	store := newFakePresetStore(nil, userDoc)
	gen := &fakeMediaGenerator{}
	uploader := &fakeImageUploader{}

	if err := runBatchMode(context.Background(), csvPath, false, 2, gen, uploader, store); err != nil {
		t.Fatalf("runBatchMode() = %v, want nil", err)
	}

	if got := store.getPresetsCnt.Load(); got != 1 {
		t.Errorf("GetPresets call count = %d, want 1", got)
	}
	if got := store.getLocationCnt.Load(); got != 2 {
		t.Errorf("GetLocation call count = %d, want 2 (map misses only)", got)
	}
	if got := gen.calls.Load(); got != 1 {
		t.Errorf("GenerateImage call count = %d, want 1 (only for newcity)", got)
	}

	promoted := store.upserted["usercity"]
	if promoted.Name != "User City Promoted" || !promoted.IsPreset || promoted.ImageURL != "https://img/usercity.png" {
		t.Errorf("upserted usercity = %+v, want promoted metadata-only update", promoted)
	}
	created := store.upserted["newcity"]
	if created.Name != "New City" || !created.IsPreset || created.ImageURL == "" || created.VideoURL == "" || created.AltText != "fake alt text for NewCity" {
		t.Errorf("upserted newcity = %+v, want newly generated media and alt text", created)
	}
}

func TestRunBatchMode_BoundedConcurrency(t *testing.T) {
	var sb strings.Builder
	sb.WriteString("id,name,city,category,context\n")
	const totalRows = 12
	for i := range totalRows {
		fmt.Fprintf(&sb, "city%d,City %d,City%d,Cities,\n", i, i, i)
	}
	csvPath := writeTestCSV(t, sb.String())

	store := newFakePresetStore(nil)
	gen := &fakeMediaGenerator{delay: 20 * time.Millisecond}
	uploader := &fakeImageUploader{}

	const maxConcurrency = 3
	if err := runBatchMode(context.Background(), csvPath, true, maxConcurrency, gen, uploader, store); err != nil {
		t.Fatalf("runBatchMode() = %v, want nil", err)
	}

	maxActive := gen.maxActive.Load()
	if maxActive > maxConcurrency {
		t.Errorf("max concurrent workers = %d, exceeded concurrency bound %d", maxActive, maxConcurrency)
	}
	if maxActive < 2 {
		t.Errorf("max concurrent workers = %d, expected parallel execution (>= 2)", maxActive)
	}
	if len(store.upserted) != totalRows {
		t.Errorf("upserted count = %d, want %d", len(store.upserted), totalRows)
	}
}

func TestRunBatchMode_ErrorIsolation(t *testing.T) {
	csvPath := writeTestCSV(t, strings.Join([]string{
		"id,name,city,category,context",
		"city1,City 1,City1,Cities,",
		"failcity,Fail City,FailCity,Cities,",
		"city2,City 2,City2,Cities,",
		"city3,City 3,City3,Cities,",
		"city4,City 4,City4,Cities,",
	}, "\n")+"\n")

	store := newFakePresetStore(nil)
	gen := &fakeMediaGenerator{
		delay:    10 * time.Millisecond,
		failCity: "FailCity",
	}
	uploader := &fakeImageUploader{}

	if err := runBatchMode(context.Background(), csvPath, true, 3, gen, uploader, store); err != nil {
		t.Fatalf("runBatchMode() = %v, want nil (per-row errors should be isolated)", err)
	}

	if _, ok := store.upserted["failcity"]; ok {
		t.Errorf("failcity should not be upserted on generation failure")
	}
	for _, id := range []string{"city1", "city2", "city3", "city4"} {
		if _, ok := store.upserted[id]; !ok {
			t.Errorf("expected sibling row %q to succeed and be upserted", id)
		}
	}
}

func TestRunBatchMode_DeduplicatesDuplicateIDs(t *testing.T) {
	csvPath := writeTestCSV(t, strings.Join([]string{
		"id,name,city,category,context",
		"tokyo,Tokyo First,Tokyo,Cities,",
		"paris,Paris,Paris,Cities,",
		"tokyo,Tokyo Duplicate,Tokyo,Cities,",
	}, "\n")+"\n")

	store := newFakePresetStore(nil)
	gen := &fakeMediaGenerator{delay: 5 * time.Millisecond}
	uploader := &fakeImageUploader{}

	if err := runBatchMode(context.Background(), csvPath, true, 3, gen, uploader, store); err != nil {
		t.Fatalf("runBatchMode() = %v, want nil", err)
	}

	if got := store.upsertCounts["tokyo"]; got != 1 {
		t.Errorf("tokyo upsert count = %d, want 1 (duplicate ID should be deduplicated)", got)
	}
	if store.upserted["tokyo"].Name != "Tokyo First" {
		t.Errorf("tokyo name = %q, want 'Tokyo First'", store.upserted["tokyo"].Name)
	}
	if len(store.upserted) != 2 {
		t.Errorf("total upserted = %d, want 2", len(store.upserted))
	}
}

func TestRunBatchMode_StopsDispatchOnContextCancel(t *testing.T) {
	var sb strings.Builder
	sb.WriteString("id,name,city,category,context\n")
	for i := range 10 {
		fmt.Fprintf(&sb, "city%d,City %d,City%d,Cities,\n", i, i, i)
	}
	csvPath := writeTestCSV(t, sb.String())

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var started atomic.Int32
	store := newFakePresetStore(nil)
	gen := &fakeMediaGenerator{
		delay: 30 * time.Millisecond,
		onStart: func(city string) {
			if started.Add(1) >= 2 {
				cancel()
			}
		},
	}
	uploader := &fakeImageUploader{}

	err := runBatchMode(ctx, csvPath, true, 2, gen, uploader, store)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("runBatchMode() error = %v, want context.Canceled", err)
	}
	if got := gen.calls.Load(); got >= 10 {
		t.Errorf("GenerateImage called %d times, expected dispatch to stop before all 10 rows", got)
	}
}

func TestRunBatchMode_ParallelFasterThanSerial(t *testing.T) {
	var sb strings.Builder
	sb.WriteString("id,name,city,category,context\n")
	for i := range 8 {
		fmt.Fprintf(&sb, "city%d,City %d,City%d,Cities,\n", i, i, i)
	}
	csvPath := writeTestCSV(t, sb.String())

	const stubLatency = 25 * time.Millisecond

	serialStart := time.Now()
	if err := runBatchMode(context.Background(), csvPath, true, 1, &fakeMediaGenerator{delay: stubLatency}, &fakeImageUploader{}, newFakePresetStore(nil)); err != nil {
		t.Fatalf("serial runBatchMode() = %v", err)
	}
	serialDur := time.Since(serialStart)

	parallelStart := time.Now()
	if err := runBatchMode(context.Background(), csvPath, true, 4, &fakeMediaGenerator{delay: stubLatency}, &fakeImageUploader{}, newFakePresetStore(nil)); err != nil {
		t.Fatalf("parallel runBatchMode() = %v", err)
	}
	parallelDur := time.Since(parallelStart)

	t.Logf("batch timing (8 rows, %v stub latency): serial=%v, parallel(concurrency=4)=%v", stubLatency, serialDur, parallelDur)
	if parallelDur >= serialDur {
		t.Errorf("expected parallel duration (%v) < serial duration (%v)", parallelDur, serialDur)
	}
}

func BenchmarkRunBatchMode(b *testing.B) {
	var sb strings.Builder
	sb.WriteString("id,name,city,category,context\n")
	for i := range 8 {
		fmt.Fprintf(&sb, "city%d,City %d,City%d,Cities,\n", i, i, i)
	}
	csvPath := writeTestCSV(b, sb.String())

	for _, concurrency := range []int{1, 4} {
		b.Run(fmt.Sprintf("concurrency=%d", concurrency), func(b *testing.B) {
			for b.Loop() {
				err := runBatchMode(
					context.Background(),
					csvPath,
					true,
					concurrency,
					&fakeMediaGenerator{delay: 10 * time.Millisecond},
					&fakeImageUploader{},
					newFakePresetStore(nil),
				)
				if err != nil {
					b.Fatalf("runBatchMode() = %v", err)
				}
			}
		})
	}
}

func TestAdminList_InvalidType(t *testing.T) {
	setTestEnv(t)

	rootCmd.SetArgs([]string{"admin", "list", "--type", "invalid"})
	err := rootCmd.Execute()
	if err == nil {
		t.Fatal("rootCmd.Execute(admin list --type invalid) = nil, want validation error")
	}
	if !strings.Contains(err.Error(), "invalid --type") {
		t.Errorf("rootCmd.Execute(admin list --type invalid) error = %q, want 'invalid --type'", err.Error())
	}
}
