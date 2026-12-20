package api

import (
	"github.com/go-chi/chi/v5"
)

// APIRouteOptions configures per-IP rate limits for /api routes.
type APIRouteOptions struct {
	WeatherRatePerMin float64
	WeatherRateBurst  int
	PresetsRatePerMin float64
	PresetsRateBurst  int
}

// MountAPIRoutes registers /api/weather and /api/presets with per-IP rate limiting.
// Call the returned cleanup function on shutdown.
func MountAPIRoutes(r chi.Router, h *Handler, opts APIRouteOptions) func() {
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
