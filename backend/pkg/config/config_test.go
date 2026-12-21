package config

import (
	"os"
	"strings"
	"testing"
	"time"
)

func TestLoad(t *testing.T) {
	os.Clearenv()
	t.Cleanup(os.Clearenv)

	os.Setenv("GOOGLE_CLOUD_PROJECT", "test-project")
	os.Setenv("GENMEDIA_BUCKET", "test-bucket")
	os.Setenv("GOOGLE_MAPS_API_KEY", "test-key")
	os.Setenv("PORT", "9090")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load(env=required+PORT=9090) error = %v, want nil", err)
	}

	if cfg.ProjectID != "test-project" {
		t.Errorf("Load(GOOGLE_CLOUD_PROJECT=%q).ProjectID = %q, want %q", "test-project", cfg.ProjectID, "test-project")
	}
	if cfg.BucketName != "test-bucket" {
		t.Errorf("Load(GENMEDIA_BUCKET=%q).BucketName = %q, want %q", "test-bucket", cfg.BucketName, "test-bucket")
	}
	if cfg.GoogleMapsKey != "test-key" {
		t.Errorf("Load(GOOGLE_MAPS_API_KEY=%q).GoogleMapsKey = %q, want %q", "test-key", cfg.GoogleMapsKey, "test-key")
	}
	if cfg.Port != "9090" {
		t.Errorf("Load(PORT=%q).Port = %q, want %q", "9090", cfg.Port, "9090")
	}
	if cfg.GeminiImageModel != DefaultImageModel {
		t.Errorf("Load(GEMINI_IMAGE=%q).GeminiImageModel = %q, want %q", "", cfg.GeminiImageModel, DefaultImageModel)
	}
	if cfg.VeoVideoModel != DefaultVideoModel {
		t.Errorf("Load(VEO_MODEL=%q).VeoVideoModel = %q, want %q", "", cfg.VeoVideoModel, DefaultVideoModel)
	}
	if cfg.ImageCompressionQuality != DefaultImageCompressionQuality {
		t.Errorf("Load(defaults).ImageCompressionQuality = %d, want %d", cfg.ImageCompressionQuality, DefaultImageCompressionQuality)
	}
	if cfg.WeatherRatePerMin != DefaultWeatherRatePerMin {
		t.Errorf("Load(defaults).WeatherRatePerMin = %v, want %v", cfg.WeatherRatePerMin, DefaultWeatherRatePerMin)
	}
	if cfg.WeatherRateBurst != DefaultWeatherRateBurst {
		t.Errorf("Load(defaults).WeatherRateBurst = %d, want %d", cfg.WeatherRateBurst, DefaultWeatherRateBurst)
	}
	if cfg.PresetsRatePerMin != DefaultPresetsRatePerMin {
		t.Errorf("Load(defaults).PresetsRatePerMin = %v, want %v", cfg.PresetsRatePerMin, DefaultPresetsRatePerMin)
	}
	if cfg.PresetsRateBurst != DefaultPresetsRateBurst {
		t.Errorf("Load(defaults).PresetsRateBurst = %d, want %d", cfg.PresetsRateBurst, DefaultPresetsRateBurst)
	}
	if cfg.MaxConcurrentWeather != DefaultMaxConcurrentWeather {
		t.Errorf("Load(defaults).MaxConcurrentWeather = %d, want %d", cfg.MaxConcurrentWeather, DefaultMaxConcurrentWeather)
	}
	if cfg.WeatherHandlerTimeout != DefaultWeatherHandlerTimeout {
		t.Errorf("Load(defaults).WeatherHandlerTimeout = %v, want %v", cfg.WeatherHandlerTimeout, DefaultWeatherHandlerTimeout)
	}
	if len(cfg.TrustedProxyCIDRs) != 0 {
		t.Errorf("Load(defaults).TrustedProxyCIDRs = %v, want empty", cfg.TrustedProxyCIDRs)
	}
	if cfg.TrustedProxyHops != 0 {
		t.Errorf("Load(defaults).TrustedProxyHops = %d, want 0", cfg.TrustedProxyHops)
	}
}

func TestLoadTrustedProxyConfig(t *testing.T) {
	os.Clearenv()
	t.Cleanup(os.Clearenv)

	os.Setenv("GOOGLE_CLOUD_PROJECT", "test-project")
	os.Setenv("GENMEDIA_BUCKET", "test-bucket")
	os.Setenv("GOOGLE_MAPS_API_KEY", "test-key")
	os.Setenv("TRUSTED_PROXY_CIDRS", " 169.254.0.0/16, 10.0.0.1 , ::1/128, ::ffff:192.0.2.0/120 ")
	os.Setenv("TRUSTED_PROXY_HOPS", "1")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load(trusted proxies) error = %v, want nil", err)
	}
	if cfg.TrustedProxyHops != 1 {
		t.Errorf("TrustedProxyHops = %d, want 1", cfg.TrustedProxyHops)
	}
	wantCIDRs := []string{"169.254.0.0/16", "10.0.0.1/32", "::1/128", "192.0.2.0/24"}
	if len(cfg.TrustedProxyCIDRs) != len(wantCIDRs) {
		t.Fatalf("len(TrustedProxyCIDRs) = %d (%v), want %d (%v)", len(cfg.TrustedProxyCIDRs), cfg.TrustedProxyCIDRs, len(wantCIDRs), wantCIDRs)
	}
	for i, want := range wantCIDRs {
		if got := cfg.TrustedProxyCIDRs[i].String(); got != want {
			t.Errorf("TrustedProxyCIDRs[%d] = %q, want %q", i, got, want)
		}
	}
}

func TestLoadTrustedProxyConfigErrors(t *testing.T) {
	cases := []struct {
		name  string
		cidrs string
		hops  string
	}{
		{name: "invalid cidr", cidrs: "10.0.0.0/8,not-a-cidr"},
		{name: "negative hops", hops: "-1"},
		{name: "non-integer hops", hops: "two"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			os.Clearenv()
			t.Cleanup(os.Clearenv)

			os.Setenv("GOOGLE_CLOUD_PROJECT", "test-project")
			os.Setenv("GENMEDIA_BUCKET", "test-bucket")
			os.Setenv("GOOGLE_MAPS_API_KEY", "test-key")
			if tc.cidrs != "" {
				os.Setenv("TRUSTED_PROXY_CIDRS", tc.cidrs)
			}
			if tc.hops != "" {
				os.Setenv("TRUSTED_PROXY_HOPS", tc.hops)
			}

			if _, err := Load(); err == nil {
				t.Errorf("Load(cidrs=%q, hops=%q) error = nil, want non-nil", tc.cidrs, tc.hops)
			}
		})
	}
}

func TestLoadProtectionOverrides(t *testing.T) {
	os.Clearenv()
	t.Cleanup(os.Clearenv)

	os.Setenv("GOOGLE_CLOUD_PROJECT", "test-project")
	os.Setenv("GENMEDIA_BUCKET", "test-bucket")
	os.Setenv("GOOGLE_MAPS_API_KEY", "test-key")
	os.Setenv("WEATHER_RATE_LIMIT_PER_MIN", "12")
	os.Setenv("WEATHER_RATE_LIMIT_BURST", "8")
	os.Setenv("PRESETS_RATE_LIMIT_PER_MIN", "120")
	os.Setenv("PRESETS_RATE_LIMIT_BURST", "30")
	os.Setenv("MAX_CONCURRENT_WEATHER", "15")
	os.Setenv("WEATHER_HANDLER_TIMEOUT", "90s")
	os.Setenv("IMAGE_COMPRESSION_QUALITY", "75")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load(overrides) error = %v, want nil", err)
	}
	if cfg.ImageCompressionQuality != 75 {
		t.Errorf("Load(IMAGE_COMPRESSION_QUALITY=75).ImageCompressionQuality = %d, want 75", cfg.ImageCompressionQuality)
	}
	if cfg.WeatherRatePerMin != 12 {
		t.Errorf("Load(WEATHER_RATE_LIMIT_PER_MIN=12).WeatherRatePerMin = %v, want 12", cfg.WeatherRatePerMin)
	}
	if cfg.WeatherRateBurst != 8 {
		t.Errorf("Load(WEATHER_RATE_LIMIT_BURST=8).WeatherRateBurst = %d, want 8", cfg.WeatherRateBurst)
	}
	if cfg.PresetsRatePerMin != 120 {
		t.Errorf("Load(PRESETS_RATE_LIMIT_PER_MIN=120).PresetsRatePerMin = %v, want 120", cfg.PresetsRatePerMin)
	}
	if cfg.PresetsRateBurst != 30 {
		t.Errorf("Load(PRESETS_RATE_LIMIT_BURST=30).PresetsRateBurst = %d, want 30", cfg.PresetsRateBurst)
	}
	if cfg.MaxConcurrentWeather != 15 {
		t.Errorf("Load(MAX_CONCURRENT_WEATHER=15).MaxConcurrentWeather = %d, want 15", cfg.MaxConcurrentWeather)
	}
	if cfg.WeatherHandlerTimeout != 90*time.Second {
		t.Errorf("Load(WEATHER_HANDLER_TIMEOUT=90s).WeatherHandlerTimeout = %v, want 90s", cfg.WeatherHandlerTimeout)
	}
}

func TestLoadMissingRequired(t *testing.T) {
	os.Clearenv()
	t.Cleanup(os.Clearenv)

	os.Setenv("GOOGLE_CLOUD_PROJECT", "test-project")

	if _, err := Load(); err == nil {
		t.Error("Load(GOOGLE_CLOUD_PROJECT only) error = nil, want non-nil error")
	}
}

// TestLoadLocationPrecedence covers the per-service location-resolution logic that
// is the heart of the image=global / video=region fix:
//   - ImageLocation = firstNonEmpty(IMAGE_LOCATION, GOOGLE_CLOUD_LOCATION, "global")
//   - VideoLocation = getEnvOr(VEO_LOCATION, "us-central1")  (ignores GOOGLE_CLOUD_LOCATION)
//
// Each case runs with a fully isolated environment (saved/cleared/restored) so it
// neither pollutes nor is polluted by the other tests in this package.
func TestLoadLocationPrecedence(t *testing.T) {
	cases := []struct {
		name              string
		imageLocation     string // IMAGE_LOCATION
		googleCloudLoc    string // GOOGLE_CLOUD_LOCATION
		veoLocation       string // VEO_LOCATION
		wantImageLocation string
		wantVideoLocation string
	}{
		{
			name:              "IMAGE_LOCATION wins over GOOGLE_CLOUD_LOCATION",
			imageLocation:     "us",
			googleCloudLoc:    "eu",
			wantImageLocation: "us",
			wantVideoLocation: "us-central1",
		},
		{
			name:              "GOOGLE_CLOUD_LOCATION drives ImageLocation when IMAGE_LOCATION unset",
			googleCloudLoc:    "eu",
			wantImageLocation: "eu",
			wantVideoLocation: "us-central1",
		},
		{
			name:              "ImageLocation defaults to global when both unset",
			wantImageLocation: "global",
			wantVideoLocation: "us-central1",
		},
		{
			name:              "VideoLocation is unaffected by GOOGLE_CLOUD_LOCATION",
			googleCloudLoc:    "us-east4",
			wantImageLocation: "us-east4",
			wantVideoLocation: "us-central1",
		},
		{
			name:              "VEO_LOCATION overrides VideoLocation default",
			veoLocation:       "europe-west4",
			wantImageLocation: "global",
			wantVideoLocation: "europe-west4",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Isolate env: snapshot, clear, restore on exit.
			saved := os.Environ()
			os.Clearenv()
			t.Cleanup(func() {
				os.Clearenv()
				for _, kv := range saved {
					if i := strings.IndexByte(kv, '='); i >= 0 {
						os.Setenv(kv[:i], kv[i+1:])
					}
				}
			})

			// Required fields so Load() succeeds.
			os.Setenv("GOOGLE_CLOUD_PROJECT", "test-project")
			os.Setenv("GENMEDIA_BUCKET", "test-bucket")
			os.Setenv("GOOGLE_MAPS_API_KEY", "test-key")

			if tc.imageLocation != "" {
				os.Setenv("IMAGE_LOCATION", tc.imageLocation)
			}
			if tc.googleCloudLoc != "" {
				os.Setenv("GOOGLE_CLOUD_LOCATION", tc.googleCloudLoc)
			}
			if tc.veoLocation != "" {
				os.Setenv("VEO_LOCATION", tc.veoLocation)
			}

			cfg, err := Load()
			if err != nil {
				t.Fatalf("Load(image=%q, gcpLoc=%q, veo=%q) error = %v, want nil", tc.imageLocation, tc.googleCloudLoc, tc.veoLocation, err)
			}
			if cfg.ImageLocation != tc.wantImageLocation {
				t.Errorf("Load(image=%q, gcpLoc=%q).ImageLocation = %q, want %q", tc.imageLocation, tc.googleCloudLoc, cfg.ImageLocation, tc.wantImageLocation)
			}
			if cfg.VideoLocation != tc.wantVideoLocation {
				t.Errorf("Load(gcpLoc=%q, veo=%q).VideoLocation = %q, want %q", tc.googleCloudLoc, tc.veoLocation, cfg.VideoLocation, tc.wantVideoLocation)
			}
		})
	}
}
