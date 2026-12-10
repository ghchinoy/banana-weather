package api

import (
	"github.com/go-chi/chi/v5"
	"golang.org/x/time/rate"
)

// RouteOptions configures rate limiting, concurrency, and authentication middleware
// for the /api route group.
type RouteOptions struct {
	WeatherRatePerMin    float64
	WeatherRateBurst     int
	PresetsRatePerMin    float64
	PresetsRateBurst     int
	WeatherMaxConcurrent int
	APIAuthToken         string
}

// DefaultRouteOptions returns production defaults for the /api route group.
func DefaultRouteOptions() RouteOptions {
	return RouteOptions{
		WeatherRatePerMin:    6.0,
		WeatherRateBurst:     5,
		PresetsRatePerMin:    60.0,
		PresetsRateBurst:     20,
		WeatherMaxConcurrent: 20,
	}
}

// MountAPIRoutes registers /api/weather and /api/presets on r with per-IP rate limiting,
// global concurrency caps on /api/weather, and optional authentication.
// The returned cleanup function stops background rate-limiter goroutines.
func MountAPIRoutes(r chi.Router, h *Handler, opts RouteOptions) func() {
	defaults := DefaultRouteOptions()
	if opts.WeatherRatePerMin <= 0 {
		opts.WeatherRatePerMin = defaults.WeatherRatePerMin
	}
	if opts.WeatherRateBurst <= 0 {
		opts.WeatherRateBurst = defaults.WeatherRateBurst
	}
	if opts.PresetsRatePerMin <= 0 {
		opts.PresetsRatePerMin = defaults.PresetsRatePerMin
	}
	if opts.PresetsRateBurst <= 0 {
		opts.PresetsRateBurst = defaults.PresetsRateBurst
	}
	if opts.WeatherMaxConcurrent <= 0 {
		opts.WeatherMaxConcurrent = defaults.WeatherMaxConcurrent
	}

	weatherLimiter := NewIPRateLimiter(IPRateLimiterOptions{
		Rate:  rate.Limit(opts.WeatherRatePerMin / 60.0),
		Burst: opts.WeatherRateBurst,
	})
	presetsLimiter := NewIPRateLimiter(IPRateLimiterOptions{
		Rate:  rate.Limit(opts.PresetsRatePerMin / 60.0),
		Burst: opts.PresetsRateBurst,
	})

	r.Route("/api", func(r chi.Router) {
		r.Use(OptionalAuthMiddleware(opts.APIAuthToken))

		r.With(
			weatherLimiter.Middleware,
			ConcurrencyLimit(opts.WeatherMaxConcurrent),
		).Get("/weather", h.HandleGetWeather)

		r.With(
			presetsLimiter.Middleware,
		).Get("/presets", h.HandleGetPresets)
	})

	return func() {
		weatherLimiter.Close()
		presetsLimiter.Close()
	}
}
