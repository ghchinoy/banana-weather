package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"banana-weather/api"
	"banana-weather/pkg/config"
	"banana-weather/pkg/database"
	"banana-weather/pkg/genai"
	"banana-weather/pkg/maps"
	"banana-weather/pkg/storage"
	"banana-weather/pkg/weather"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
)

func main() {
	// Load Configuration
	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("FATAL: Failed to load configuration: %v", err)
	}

	// Initialize Services
	mapsService, err := maps.NewService(cfg.GoogleMapsKey)
	if err != nil {
		log.Fatalf("FATAL: Maps service failed to initialize. Error: %v", err)
	}

	// GenAI Service
	genaiService, err := genai.NewService(context.Background(), cfg.ProjectID, cfg.ImageLocation, cfg.VideoLocation, cfg.BucketName, cfg.GeminiImageModel, cfg.VeoVideoModel)
	if err != nil {
		log.Fatalf("FATAL: GenAI service failed to initialize. Error: %v", err)
	}
	genaiService.SetImageCompressionQuality(int32(cfg.ImageCompressionQuality))

	// Storage Service
	storageService, err := storage.NewService(context.Background(), cfg.BucketName)
	if err != nil {
		log.Printf("Warning: Storage service failed to initialize: %v", err)
	}

	// Database Service
	dbService, err := database.NewClient(context.Background(), cfg.ProjectID, cfg.DatabaseID)
	if err != nil {
		log.Fatalf("FATAL: Database service failed to initialize. Error: %v", err)
	}
	defer dbService.Close()

	// Weather Orchestrator
	weatherService := weather.NewService(mapsService, genaiService, storageService, dbService)
	weatherService.SetMaxFlights(cfg.MaxConcurrentWeather)

	handler := &api.Handler{
		DB:             dbService,
		Weather:        weatherService,
		WeatherTimeout: cfg.WeatherHandlerTimeout,
	}

	// Static Files (Frontend)
	workDir, _ := os.Getwd()
	filesDir := filepath.Join(workDir, "../frontend/build/web")

	// Check if local path exists, otherwise assume Docker structure
	if _, err := os.Stat(filesDir); os.IsNotExist(err) {
		// In Docker, we are in /app. Frontend is copied to /app/frontend/build/web
		// So relative path is just "frontend/build/web"
		filesDir = filepath.Join(workDir, "frontend/build/web")
	}

	log.Printf("Serving static files from: %s", filesDir)
	r, cleanupAPI := newRouter(handler, api.APIRouteOptions{
		WeatherRatePerMin:    cfg.WeatherRatePerMin,
		WeatherRateBurst:     cfg.WeatherRateBurst,
		PresetsRatePerMin:    cfg.PresetsRatePerMin,
		PresetsRateBurst:     cfg.PresetsRateBurst,
		MaxConcurrentWeather: cfg.MaxConcurrentWeather,
		TrustedProxyCIDRs:    cfg.TrustedProxyCIDRs,
		TrustedProxyHops:     cfg.TrustedProxyHops,
	}, http.Dir(filesDir))
	defer cleanupAPI()

	srv := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           r,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		// WriteTimeout is intentionally 0 because /api/weather streams SSE over
		// Veo video generation (~1-2 minutes).
		IdleTimeout: 120 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go func() {
		log.Printf("Server starting on port %s", cfg.Port)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("Server failed: %v", err)
		}
	}()

	<-ctx.Done()
	log.Printf("Shutting down server...")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Printf("Graceful shutdown error: %v", err)
	}
}

var staticCompressibleContentTypes = []string{
	"text/html",
	"text/css",
	"text/plain",
	"text/javascript",
	"application/javascript",
	"application/x-javascript",
	"application/json",
	"image/svg+xml",
	"application/wasm",
}

const (
	staticNoCacheControl = "no-cache"
	staticAssetCache     = "public, max-age=86400"
)

var noCacheStaticPaths = map[string]struct{}{
	"/":                          {},
	"/index.html":                {},
	"/flutter_bootstrap.js":      {},
	"/flutter_service_worker.js": {},
	"/manifest.json":             {},
	"/version.json":              {},
}

func newRouter(handler *api.Handler, apiOpts api.APIRouteOptions, staticRoot http.FileSystem) (chi.Router, func()) {
	r := chi.NewRouter()
	r.Use(middleware.Logger)
	r.Use(middleware.Recoverer)

	// API Routes stay outside compression middleware so /api/weather SSE streams flush immediately.
	cleanupAPI := api.MountAPIRoutes(r, handler, apiOpts)

	FileServer(r, "/", staticRoot)
	return r, cleanupAPI
}

func staticCacheControl(reqPath string) (string, bool) {
	cleaned := path.Clean("/" + reqPath)
	if _, ok := noCacheStaticPaths[cleaned]; ok {
		return staticNoCacheControl, true
	}
	return staticAssetCache, false
}

type cacheControlResponseWriter struct {
	http.ResponseWriter
	cacheControl string
	isNoCache    bool
	wroteHeader  bool
}

func (w *cacheControlResponseWriter) WriteHeader(statusCode int) {
	if !w.wroteHeader {
		w.wroteHeader = true
		if (statusCode >= http.StatusOK && statusCode < http.StatusMultipleChoices) ||
			statusCode == http.StatusNotModified ||
			(w.isNoCache && statusCode >= http.StatusMultipleChoices && statusCode < http.StatusBadRequest) {
			w.Header().Set("Cache-Control", w.cacheControl)
		}
	}
	w.ResponseWriter.WriteHeader(statusCode)
}

func (w *cacheControlResponseWriter) Write(b []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(b)
}

func (w *cacheControlResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

// FileServer conveniently sets up a http.FileServer handler to serve
// static files from a http.FileSystem with gzip compression and path-aware
// Cache-Control headers.
func FileServer(r chi.Router, routePath string, root http.FileSystem) {
	if strings.ContainsAny(routePath, "{}*") {
		panic("FileServer does not permit any URL parameters.")
	}

	if routePath != "/" && routePath[len(routePath)-1] != '/' {
		r.Get(routePath, http.RedirectHandler(routePath+"/", 301).ServeHTTP)
		routePath += "/"
	}
	routePath += "*"

	fileServer := http.FileServer(root)

	r.With(middleware.Compress(5, staticCompressibleContentTypes...)).Get(routePath, func(w http.ResponseWriter, r *http.Request) {
		rctx := chi.RouteContext(r.Context())
		pathPrefix := strings.TrimSuffix(rctx.RoutePattern(), "/*")
		relPath := strings.TrimPrefix(r.URL.Path, pathPrefix)
		cacheControl, isNoCache := staticCacheControl(relPath)

		ccw := &cacheControlResponseWriter{
			ResponseWriter: w,
			cacheControl:   cacheControl,
			isNoCache:      isNoCache,
		}
		fs := http.StripPrefix(pathPrefix, fileServer)
		fs.ServeHTTP(ccw, r)
	})
}
