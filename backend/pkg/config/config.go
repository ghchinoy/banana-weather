// Package config loads and validates runtime configuration from environment variables.
package config

import (
	"fmt"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/joho/godotenv"
)

// Config holds the application configuration resolved from environment variables.
type Config struct {
	ProjectID string
	// ImageLocation is the Vertex AI location used for Gemini 3 image models.
	// These models are served at "global" (also "us"/"eu"), NOT at a regular region.
	ImageLocation string
	// VideoLocation is the Vertex AI region used for Veo video generation
	// (e.g. "us-central1"). Veo requires a regional endpoint, not "global".
	VideoLocation         string
	BucketName            string
	DatabaseID            string
	GoogleMapsKey         string
	Port                  string
	GeminiImageModel        string
	VeoVideoModel           string
	ImageCompressionQuality int
	WeatherRatePerMin       float64
	WeatherRateBurst      int
	PresetsRatePerMin     float64
	PresetsRateBurst      int
	MaxConcurrentWeather  int
	WeatherHandlerTimeout time.Duration
	TrustedProxyCIDRs     []netip.Prefix
	TrustedProxyHops      int
}

// DefaultModelIDs defines the default Vertex AI model identifiers and API limits.
const (
	DefaultImageModel              = "gemini-nano-banana-2.1"
	DefaultVideoModel              = "veo-3.1-lite-generate-001"
	DefaultImageCompressionQuality = 85
	DefaultWeatherRatePerMin       = 6.0
	DefaultWeatherRateBurst      = 5
	DefaultPresetsRatePerMin     = 60.0
	DefaultPresetsRateBurst      = 20
	DefaultMaxConcurrentWeather  = 20
	DefaultWeatherHandlerTimeout = 3 * time.Minute
)

// Load reads .env files and environment variables, validating required fields.
func Load() (*Config, error) {
	// Try loading .env files from various locations (root, parent, etc)
	_ = godotenv.Load(".env")
	_ = godotenv.Load("../.env")
	_ = godotenv.Load("../../.env")

	trustedProxyCIDRs, err := parseTrustedProxyCIDRs(os.Getenv("TRUSTED_PROXY_CIDRS"))
	if err != nil {
		return nil, err
	}
	trustedProxyHops, err := parseTrustedProxyHops(os.Getenv("TRUSTED_PROXY_HOPS"))
	if err != nil {
		return nil, err
	}

	cfg := &Config{
		ProjectID: getEnvOr("GOOGLE_CLOUD_PROJECT", os.Getenv("PROJECT_ID")),
		// Image (Gemini 3) models are served at "global"; allowed values: global/us/eu.
		// GOOGLE_CLOUD_LOCATION is honored for backward compat (docs previously told
		// users to set it to "global" for the image models), but IMAGE_LOCATION wins.
		ImageLocation: firstNonEmpty(os.Getenv("IMAGE_LOCATION"), os.Getenv("GOOGLE_CLOUD_LOCATION"), "global"),
		// Veo requires a regional endpoint; it never runs at "global".
		VideoLocation:         getEnvOr("VEO_LOCATION", "us-central1"),
		BucketName:            os.Getenv("GENMEDIA_BUCKET"),
		DatabaseID:            getEnvOr("FIRESTORE_DATABASE", "(default)"),
		GoogleMapsKey:         os.Getenv("GOOGLE_MAPS_API_KEY"),
		Port:                  getEnvOr("PORT", "8080"),
		GeminiImageModel:        getEnvOr("GEMINI_IMAGE", DefaultImageModel),
		VeoVideoModel:           getEnvOr("VEO_MODEL", DefaultVideoModel),
		ImageCompressionQuality: getEnvIntInRangeOr("IMAGE_COMPRESSION_QUALITY", DefaultImageCompressionQuality, 1, 100),
		WeatherRatePerMin:       getEnvFloatOr("WEATHER_RATE_LIMIT_PER_MIN", DefaultWeatherRatePerMin),
		WeatherRateBurst:      getEnvIntOr("WEATHER_RATE_LIMIT_BURST", DefaultWeatherRateBurst),
		PresetsRatePerMin:     getEnvFloatOr("PRESETS_RATE_LIMIT_PER_MIN", DefaultPresetsRatePerMin),
		PresetsRateBurst:      getEnvIntOr("PRESETS_RATE_LIMIT_BURST", DefaultPresetsRateBurst),
		MaxConcurrentWeather:  getEnvIntOr("MAX_CONCURRENT_WEATHER", DefaultMaxConcurrentWeather),
		WeatherHandlerTimeout: getEnvDurationOr("WEATHER_HANDLER_TIMEOUT", DefaultWeatherHandlerTimeout),
		TrustedProxyCIDRs:     trustedProxyCIDRs,
		TrustedProxyHops:      trustedProxyHops,
	}

	if cfg.ProjectID == "" {
		return nil, fmt.Errorf("GOOGLE_CLOUD_PROJECT or PROJECT_ID is required")
	}
	if cfg.BucketName == "" {
		return nil, fmt.Errorf("GENMEDIA_BUCKET is required")
	}
	if cfg.GoogleMapsKey == "" {
		return nil, fmt.Errorf("GOOGLE_MAPS_API_KEY is required")
	}

	return cfg, nil
}

func parseTrustedProxyCIDRs(raw string) ([]netip.Prefix, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	parts := strings.Split(raw, ",")
	prefixes := make([]netip.Prefix, 0, len(parts))
	for _, part := range parts {
		entry := strings.TrimSpace(part)
		if entry == "" {
			continue
		}
		prefix, err := netip.ParsePrefix(entry)
		if err != nil {
			addr, addrErr := netip.ParseAddr(entry)
			if addrErr != nil {
				return nil, fmt.Errorf("invalid TRUSTED_PROXY_CIDRS entry %q: %w", entry, err)
			}
			unmapped := addr.Unmap()
			prefix = netip.PrefixFrom(unmapped, unmapped.BitLen())
		} else if addr := prefix.Addr(); addr.Is4In6() && prefix.Bits() >= 96 {
			prefix = netip.PrefixFrom(addr.Unmap(), prefix.Bits()-96)
		}
		prefixes = append(prefixes, prefix.Masked())
	}
	return prefixes, nil
}

func parseTrustedProxyHops(raw string) (int, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("invalid TRUSTED_PROXY_HOPS %q: must be a non-negative integer", raw)
	}
	return n, nil
}

func getEnvOr(key, defaultVal string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return defaultVal
}

// firstNonEmpty returns the first non-empty string from vals, or "" if all empty.
func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func getEnvIntOr(key string, defaultVal int) int {
	v := os.Getenv(key)
	if v == "" {
		return defaultVal
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		return defaultVal
	}
	return n
}

func getEnvIntInRangeOr(key string, defaultVal, minVal, maxVal int) int {
	v := os.Getenv(key)
	if v == "" {
		return defaultVal
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < minVal || n > maxVal {
		return defaultVal
	}
	return n
}

func getEnvFloatOr(key string, defaultVal float64) float64 {
	v := os.Getenv(key)
	if v == "" {
		return defaultVal
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil || f <= 0 {
		return defaultVal
	}
	return f
}

func getEnvDurationOr(key string, defaultVal time.Duration) time.Duration {
	v := os.Getenv(key)
	if v == "" {
		return defaultVal
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		return defaultVal
	}
	return d
}
