package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"banana-weather/api"
	"banana-weather/pkg/database"
	"banana-weather/pkg/weather"

	"github.com/go-chi/chi/v5"
)

func setupStaticTestDir(t *testing.T) (string, map[string][]byte) {
	t.Helper()
	dir := t.TempDir()

	// Use repetitive payloads large enough that gzip output is strictly smaller.
	files := map[string][]byte{
		"index.html": []byte("<!DOCTYPE html><html><body>" +
			strings.Repeat("<div>Banana Weather App Shell</div>", 64) +
			"</body></html>"),
		"flutter_bootstrap.js":      []byte(strings.Repeat("console.log('bootstrap');\n", 80)),
		"flutter_service_worker.js": []byte(strings.Repeat("self.addEventListener('fetch', () => {});\n", 60)),
		"manifest.json":             []byte(`{"name":"Banana Weather","description":"` + strings.Repeat("weather ", 80) + `"}`),
		"version.json":              []byte(`{"version":"1.0.0","build":"` + strings.Repeat("1234", 80) + `"}`),
		"main.dart.js":              []byte(strings.Repeat("function renderWeatherScene(){return 'sunny';}\n", 120)),
		"canvaskit/canvaskit.wasm":  bytes.Repeat([]byte{0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00, 0x01, 0x02, 0x03, 0x04}, 256),
		"assets/images/placeholder_vertical.png": append(
			[]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'},
			bytes.Repeat([]byte{0xde, 0xad, 0xbe, 0xef}, 256)...,
		),
	}

	for relPath, content := range files {
		fullPath := filepath.Join(dir, filepath.FromSlash(relPath))
		if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
			t.Fatalf("MkdirAll(%q) failed: %v", fullPath, err)
		}
		if err := os.WriteFile(fullPath, content, 0o644); err != nil {
			t.Fatalf("WriteFile(%q) failed: %v", fullPath, err)
		}
	}

	return dir, files
}

func gunzipBody(t *testing.T, compressed []byte) []byte {
	t.Helper()
	gr, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		t.Fatalf("gzip.NewReader failed: %v", err)
	}
	defer gr.Close()

	out, err := io.ReadAll(gr)
	if err != nil {
		t.Fatalf("reading gzip body failed: %v", err)
	}
	return out
}

func TestFileServer_GzipCompression(t *testing.T) {
	dir, files := setupStaticTestDir(t)

	r := chi.NewRouter()
	FileServer(r, "/", http.Dir(dir))

	compressedCases := []struct {
		name    string
		reqPath string
		fileKey string
	}{
		{name: "root html", reqPath: "/", fileKey: "index.html"},
		{name: "js bundle", reqPath: "/main.dart.js", fileKey: "main.dart.js"},
		{name: "bootstrap js", reqPath: "/flutter_bootstrap.js", fileKey: "flutter_bootstrap.js"},
		{name: "wasm bundle", reqPath: "/canvaskit/canvaskit.wasm", fileKey: "canvaskit/canvaskit.wasm"},
		{name: "manifest json", reqPath: "/manifest.json", fileKey: "manifest.json"},
	}

	for _, tc := range compressedCases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tc.reqPath, nil)
			req.Header.Set("Accept-Encoding", "gzip")
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)

			if rec.Code != http.StatusOK {
				t.Fatalf("GET %s status = %d, want 200", tc.reqPath, rec.Code)
			}
			if got := rec.Header().Get("Content-Encoding"); got != "gzip" {
				t.Fatalf("GET %s Content-Encoding = %q, want %q", tc.reqPath, got, "gzip")
			}

			orig := files[tc.fileKey]
			if rec.Body.Len() >= len(orig) {
				t.Errorf("GET %s compressed size = %d, want < uncompressed size %d", tc.reqPath, rec.Body.Len(), len(orig))
			}

			decoded := gunzipBody(t, rec.Body.Bytes())
			if !bytes.Equal(decoded, orig) {
				t.Errorf("GET %s gunzipped body does not match original content", tc.reqPath)
			}
		})
	}

	t.Run("png skips gzip compression", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/assets/images/placeholder_vertical.png", nil)
		req.Header.Set("Accept-Encoding", "gzip")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("GET png status = %d, want 200", rec.Code)
		}
		if got := rec.Header().Get("Content-Encoding"); got != "" {
			t.Errorf("GET png Content-Encoding = %q, want empty (uncompressed)", got)
		}
		if !bytes.Equal(rec.Body.Bytes(), files["assets/images/placeholder_vertical.png"]) {
			t.Errorf("GET png body does not match original content")
		}
	})
}

func TestFileServer_CacheControlHeaders(t *testing.T) {
	dir, _ := setupStaticTestDir(t)

	r := chi.NewRouter()
	FileServer(r, "/", http.Dir(dir))

	tests := []struct {
		name             string
		reqPath          string
		wantStatus       int
		wantCacheControl string
	}{
		{
			name:             "root entry point",
			reqPath:          "/",
			wantStatus:       http.StatusOK,
			wantCacheControl: "no-cache",
		},
		{
			name:             "index.html redirect",
			reqPath:          "/index.html",
			wantStatus:       http.StatusMovedPermanently,
			wantCacheControl: "no-cache",
		},
		{
			name:             "flutter_bootstrap.js",
			reqPath:          "/flutter_bootstrap.js",
			wantStatus:       http.StatusOK,
			wantCacheControl: "no-cache",
		},
		{
			name:             "flutter_service_worker.js",
			reqPath:          "/flutter_service_worker.js",
			wantStatus:       http.StatusOK,
			wantCacheControl: "no-cache",
		},
		{
			name:             "manifest.json",
			reqPath:          "/manifest.json",
			wantStatus:       http.StatusOK,
			wantCacheControl: "no-cache",
		},
		{
			name:             "version.json",
			reqPath:          "/version.json",
			wantStatus:       http.StatusOK,
			wantCacheControl: "no-cache",
		},
		{
			name:             "compiled js bundle",
			reqPath:          "/main.dart.js",
			wantStatus:       http.StatusOK,
			wantCacheControl: "public, max-age=86400",
		},
		{
			name:             "canvaskit wasm",
			reqPath:          "/canvaskit/canvaskit.wasm",
			wantStatus:       http.StatusOK,
			wantCacheControl: "public, max-age=86400",
		},
		{
			name:             "static png image",
			reqPath:          "/assets/images/placeholder_vertical.png",
			wantStatus:       http.StatusOK,
			wantCacheControl: "public, max-age=86400",
		},
		{
			name:             "missing file returns 404 without cache header",
			reqPath:          "/does-not-exist.js",
			wantStatus:       http.StatusNotFound,
			wantCacheControl: "",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tc.reqPath, nil)
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)

			if rec.Code != tc.wantStatus {
				t.Fatalf("GET %s status = %d, want %d", tc.reqPath, rec.Code, tc.wantStatus)
			}
			if got := rec.Header().Get("Cache-Control"); got != tc.wantCacheControl {
				t.Errorf("GET %s Cache-Control = %q, want %q", tc.reqPath, got, tc.wantCacheControl)
			}
		})
	}
}

type stubMaps struct {
	city string
}

func (s *stubMaps) GetReverseGeocoding(ctx context.Context, lat, lng float64) (string, error) {
	return s.city, nil
}

func (s *stubMaps) GetCityLocation(ctx context.Context, city string) (string, float64, float64, error) {
	return s.city, 0, 0, nil
}

type stubGenAI struct{}

func (s *stubGenAI) GenerateImage(ctx context.Context, city, extra string, mode int) ([]byte, string, string, error) {
	return nil, "", "", nil
}

func (s *stubGenAI) GenerateVideo(ctx context.Context, inputURI, mimeType, prompt string) (string, error) {
	return "", nil
}

type stubStorage struct{}

func (s *stubStorage) UploadImage(ctx context.Context, data []byte, name, mimeType string) (string, string, error) {
	return "", "", nil
}

type stubDB struct {
	loc *database.Location
}

func (s *stubDB) GetLocation(ctx context.Context, id string) (*database.Location, error) {
	return s.loc, nil
}

func (s *stubDB) UpsertLocation(ctx context.Context, loc database.Location) error {
	return nil
}

func TestRouter_WeatherSSENotCompressed(t *testing.T) {
	dir, _ := setupStaticTestDir(t)

	svc := weather.NewService(
		&stubMaps{city: "Tokyo, Japan"},
		&stubGenAI{},
		&stubStorage{},
		&stubDB{loc: &database.Location{
			ID:          "tokyo_japan",
			Name:        "Tokyo, Japan",
			ImageURL:    "https://storage.googleapis.com/bucket/tokyo.png",
			VideoURL:    "https://storage.googleapis.com/bucket/tokyo.mp4",
			LastUpdated: time.Now(),
		}},
	)
	h := &api.Handler{Weather: svc}

	r, cleanup := newRouter(h, api.APIRouteOptions{
		WeatherRatePerMin:    60,
		WeatherRateBurst:     10,
		PresetsRatePerMin:    60,
		PresetsRateBurst:     10,
		MaxConcurrentWeather: 10,
	}, http.Dir(dir))
	defer cleanup()

	req := httptest.NewRequest(http.MethodGet, "/api/weather?city=Tokyo", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/weather status = %d, want 200", rec.Code)
	}
	if got := rec.Header().Get("Content-Type"); got != "text/event-stream" {
		t.Fatalf("GET /api/weather Content-Type = %q, want text/event-stream", got)
	}
	if got := rec.Header().Get("Content-Encoding"); got != "" {
		t.Fatalf("GET /api/weather Content-Encoding = %q, want empty (no gzip buffering on SSE)", got)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-cache" {
		t.Errorf("GET /api/weather Cache-Control = %q, want no-cache", got)
	}
	if !rec.Flushed {
		t.Errorf("GET /api/weather expected ResponseRecorder to be flushed during SSE streaming")
	}
	if !strings.Contains(rec.Body.String(), "event: result\n") {
		t.Errorf("GET /api/weather body = %q, want plain uncompressed SSE frames", rec.Body.String())
	}
}
