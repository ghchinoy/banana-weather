package api

import (
	"github.com/go-chi/chi/v5"
)

// APIRouteOptions configures rate limits and concurrency caps for /api routes.
type APIRouteOptions struct {
	WeatherRatePerMin    float64
	WeatherRateBurst     int
	PresetsRatePerMin    float64
	PresetsRateBurst     int
	MaxConcurrentWeather int
}

// MountAPIRoutes registers /api/weather and /api/presets with per-IP rate limiting
// and concurrency protection. Call the returned cleanup function on shutdown.
func MountAPIRoutes(r chi.Router, h *Handler, opts APIRouteOptions) func() {
	if h != nil && h.Weather != nil && opts.MaxConcurrentWeather > 0 && h.Weather.MaxFlights() <= 0 {
		h.Weather.SetMaxFlights(opts.MaxConcurrentWeather)
	}

	weatherLimiter := NewIPRateLimiter(RateLimitConfig{
		RequestsPerMin: opts.WeatherRatePerMin,
		Burst:          opts.WeatherRateBurst,
	})
	presetsLimiter := NewIPRateLimiter(RateLimitConfig{
		RequestsPerMin: opts.PresetsRatePerMin,
		Burst:          opts.PresetsRateBurst,
	})

	r.Route("/api", func(r chi.Router) {
		r.With(
			weatherLimiter.Middleware,
			ConcurrencyLimit(opts.MaxConcurrentWeather),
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
