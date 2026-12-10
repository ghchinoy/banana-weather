package config

import (
	"os"
	"strings"
	"testing"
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

func TestLoadRateLimitAndAuthConfig(t *testing.T) {
	os.Clearenv()
	t.Cleanup(os.Clearenv)

	os.Setenv("GOOGLE_CLOUD_PROJECT", "test-project")
	os.Setenv("GENMEDIA_BUCKET", "test-bucket")
	os.Setenv("GOOGLE_MAPS_API_KEY", "test-key")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() defaults error = %v", err)
	}
	if cfg.WeatherRatePerMin != DefaultWeatherRatePerMin {
		t.Errorf("WeatherRatePerMin = %v, want %v", cfg.WeatherRatePerMin, DefaultWeatherRatePerMin)
	}
	if cfg.WeatherRateBurst != DefaultWeatherRateBurst {
		t.Errorf("WeatherRateBurst = %d, want %d", cfg.WeatherRateBurst, DefaultWeatherRateBurst)
	}
	if cfg.PresetsRatePerMin != DefaultPresetsRatePerMin {
		t.Errorf("PresetsRatePerMin = %v, want %v", cfg.PresetsRatePerMin, DefaultPresetsRatePerMin)
	}
	if cfg.PresetsRateBurst != DefaultPresetsRateBurst {
		t.Errorf("PresetsRateBurst = %d, want %d", cfg.PresetsRateBurst, DefaultPresetsRateBurst)
	}
	if cfg.WeatherMaxConcurrent != DefaultWeatherMaxConcurrent {
		t.Errorf("WeatherMaxConcurrent = %d, want %d", cfg.WeatherMaxConcurrent, DefaultWeatherMaxConcurrent)
	}
	if cfg.WeatherTimeout != DefaultWeatherTimeout {
		t.Errorf("WeatherTimeout = %v, want %v", cfg.WeatherTimeout, DefaultWeatherTimeout)
	}
	if cfg.APIAuthToken != "" {
		t.Errorf("APIAuthToken = %q, want empty", cfg.APIAuthToken)
	}

	os.Setenv("WEATHER_RATE_LIMIT_PER_MIN", "12")
	os.Setenv("WEATHER_RATE_BURST", "3")
	os.Setenv("PRESETS_RATE_LIMIT_PER_MIN", "120")
	os.Setenv("PRESETS_RATE_BURST", "30")
	os.Setenv("WEATHER_MAX_CONCURRENT", "8")
	os.Setenv("WEATHER_TIMEOUT_SECONDS", "90")
	os.Setenv("API_AUTH_TOKEN", "secret-token")

	cfg, err = Load()
	if err != nil {
		t.Fatalf("Load() overrides error = %v", err)
	}
	if cfg.WeatherRatePerMin != 12 {
		t.Errorf("WeatherRatePerMin = %v, want 12", cfg.WeatherRatePerMin)
	}
	if cfg.WeatherRateBurst != 3 {
		t.Errorf("WeatherRateBurst = %d, want 3", cfg.WeatherRateBurst)
	}
	if cfg.PresetsRatePerMin != 120 {
		t.Errorf("PresetsRatePerMin = %v, want 120", cfg.PresetsRatePerMin)
	}
	if cfg.PresetsRateBurst != 30 {
		t.Errorf("PresetsRateBurst = %d, want 30", cfg.PresetsRateBurst)
	}
	if cfg.WeatherMaxConcurrent != 8 {
		t.Errorf("WeatherMaxConcurrent = %d, want 8", cfg.WeatherMaxConcurrent)
	}
	if cfg.WeatherTimeout.Seconds() != 90 {
		t.Errorf("WeatherTimeout = %v, want 90s", cfg.WeatherTimeout)
	}
	if cfg.APIAuthToken != "secret-token" {
		t.Errorf("APIAuthToken = %q, want %q", cfg.APIAuthToken, "secret-token")
	}
}
