package api

import (
	"net/netip"

	"github.com/go-chi/chi/v5"
)

// APIRouteOptions configures rate limits, concurrency caps, and trusted proxies for /api routes.
type APIRouteOptions struct {
	WeatherRatePerMin    float64
	WeatherRateBurst     int
	PresetsRatePerMin    float64
	PresetsRateBurst     int
	MaxConcurrentWeather int
	TrustedProxyCIDRs    []netip.Prefix
	TrustedProxyHops     int
}

// MountAPIRoutes registers /api/weather and /api/presets with per-IP rate limiting
// and scopes MaxConcurrentWeather to active uncached generation flights in
// weather.Service so cached hits and coalesced followers are never blocked.
// Call the returned cleanup function on shutdown.
func MountAPIRoutes(r chi.Router, h *Handler, opts APIRouteOptions) func() {
	if h != nil && h.Weather != nil && opts.MaxConcurrentWeather > 0 && h.Weather.MaxFlights() <= 0 {
		h.Weather.SetMaxFlights(opts.MaxConcurrentWeather)
	}

	weatherLimiter := NewIPRateLimiter(RateLimitConfig{
		RequestsPerMin:    opts.WeatherRatePerMin,
		Burst:             opts.WeatherRateBurst,
		TrustedProxyCIDRs: opts.TrustedProxyCIDRs,
		TrustedProxyHops:  opts.TrustedProxyHops,
	})
	presetsLimiter := NewIPRateLimiter(RateLimitConfig{
		RequestsPerMin:    opts.PresetsRatePerMin,
		Burst:             opts.PresetsRateBurst,
		TrustedProxyCIDRs: opts.TrustedProxyCIDRs,
		TrustedProxyHops:  opts.TrustedProxyHops,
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
