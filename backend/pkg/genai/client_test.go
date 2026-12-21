package genai

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"google.golang.org/genai"
)

func TestExtractFinalImageBytes_SkipsThoughtImage(t *testing.T) {
	thoughtDraft := []byte("thought-draft-1k")
	finalRender := []byte("final-render-2k")

	parts := []*genai.Part{
		{
			Thought: true,
			Text:    "Thinking about composition...",
		},
		{
			Thought: true,
			InlineData: &genai.Blob{
				MIMEType: "image/png",
				Data:     thoughtDraft,
			},
		},
		{
			Thought: false,
			InlineData: &genai.Blob{
				MIMEType: "image/jpeg",
				Data:     finalRender,
			},
		},
	}

	got, mimeType := extractFinalImageBytes(parts)
	if !bytes.Equal(got, finalRender) {
		t.Fatalf("extractFinalImageBytes(thought+final) data = %q, want %q", string(got), string(finalRender))
	}
	if mimeType != "image/jpeg" {
		t.Fatalf("extractFinalImageBytes(thought+final) mime = %q, want %q", mimeType, "image/jpeg")
	}
}

func TestExtractFinalImageBytes_FallbackWhenOnlyThoughtPresent(t *testing.T) {
	thoughtDraft := []byte("only-thought-image")
	parts := []*genai.Part{
		{
			Thought: true,
			InlineData: &genai.Blob{
				MIMEType: "image/jpeg",
				Data:     thoughtDraft,
			},
		},
	}

	got, mimeType := extractFinalImageBytes(parts)
	if !bytes.Equal(got, thoughtDraft) {
		t.Fatalf("extractFinalImageBytes(thoughtOnly) data = %q, want %q", string(got), string(thoughtDraft))
	}
	if mimeType != "image/jpeg" {
		t.Fatalf("extractFinalImageBytes(thoughtOnly) mime = %q, want %q", mimeType, "image/jpeg")
	}
}

func TestExtractFinalImageBytes_DefaultsEmptyMIMEToPNG(t *testing.T) {
	raw := []byte("raw-image-data")
	parts := []*genai.Part{
		{
			Thought: false,
			InlineData: &genai.Blob{
				MIMEType: "",
				Data:     raw,
			},
		},
	}

	got, mimeType := extractFinalImageBytes(parts)
	if !bytes.Equal(got, raw) {
		t.Fatalf("extractFinalImageBytes(emptyMime) data = %q, want %q", string(got), string(raw))
	}
	if mimeType != "image/png" {
		t.Fatalf("extractFinalImageBytes(emptyMime) mime = %q, want %q", mimeType, "image/png")
	}
}

func TestBuildImageGenerateContentConfig_SetsJPEGAndQuality(t *testing.T) {
	cfg := buildImageGenerateContentConfig("gemini-nano-banana-2.1", 85)
	if cfg.ImageConfig == nil {
		t.Fatal("ImageConfig is nil")
	}
	if cfg.ImageConfig.AspectRatio != "9:16" {
		t.Errorf("AspectRatio = %q, want 9:16", cfg.ImageConfig.AspectRatio)
	}
	if cfg.ImageConfig.OutputMIMEType != "image/jpeg" {
		t.Errorf("OutputMIMEType = %q, want image/jpeg", cfg.ImageConfig.OutputMIMEType)
	}
	if cfg.ImageConfig.OutputCompressionQuality == nil || *cfg.ImageConfig.OutputCompressionQuality != 85 {
		t.Errorf("OutputCompressionQuality = %v, want 85", cfg.ImageConfig.OutputCompressionQuality)
	}
	if len(cfg.Tools) != 1 || cfg.Tools[0].GoogleSearch == nil {
		t.Errorf("Tools = %+v, want GoogleSearch enabled for non-lite model", cfg.Tools)
	}

	liteCfg := buildImageGenerateContentConfig("gemini-3.1-flash-lite-image", 0)
	if liteCfg.ImageConfig.OutputCompressionQuality == nil || *liteCfg.ImageConfig.OutputCompressionQuality != DefaultImageCompressionQuality {
		t.Errorf("out-of-range quality = %v, want default %d", liteCfg.ImageConfig.OutputCompressionQuality, DefaultImageCompressionQuality)
	}
	if len(liteCfg.Tools) != 0 {
		t.Errorf("lite model Tools = %+v, want empty", liteCfg.Tools)
	}
}

func TestImageExtensionForMIME(t *testing.T) {
	tests := []struct {
		mime string
		want string
	}{
		{"image/jpeg", ".jpg"},
		{"image/jpg", ".jpg"},
		{"image/jpeg; charset=binary", ".jpg"},
		{"image/png", ".png"},
		{"image/webp", ".webp"},
		{"", ".png"},
		{"application/octet-stream", ".png"},
	}
	for _, tc := range tests {
		if got := ImageExtensionForMIME(tc.mime); got != tc.want {
			t.Errorf("ImageExtensionForMIME(%q) = %q, want %q", tc.mime, got, tc.want)
		}
	}
}

func TestGenerateImage_RequestsJPEGAndReturnsRawBytesWithMIME(t *testing.T) {
	rawJPEG := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F'}
	var capturedBody []byte

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var err error
		capturedBody, err = io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read request body: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		resp := map[string]any{
			"candidates": []map[string]any{
				{
					"content": map[string]any{
						"role": "model",
						"parts": []map[string]any{
							{
								"inlineData": map[string]any{
									"mimeType": "image/jpeg",
									"data":     base64.StdEncoding.EncodeToString(rawJPEG),
								},
							},
						},
					},
				},
			},
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	client, err := genai.NewClient(t.Context(), &genai.ClientConfig{
		Backend:    genai.BackendVertexAI,
		Project:    "test-project",
		Location:   "global",
		APIKey:     "test-key",
		HTTPClient: srv.Client(),
		HTTPOptions: genai.HTTPOptions{
			BaseURL: srv.URL,
		},
	})
	if err != nil {
		t.Fatalf("genai.NewClient: %v", err)
	}

	svc := &Service{
		imageClient:             client,
		imageModel:              "gemini-nano-banana-2.1",
		imageCompressionQuality: 85,
	}

	gotBytes, gotMIME, _, err := svc.GenerateImage(t.Context(), "Tokyo", "", 1)
	if err != nil {
		t.Fatalf("GenerateImage: %v", err)
	}
	if !bytes.Equal(gotBytes, rawJPEG) {
		t.Fatalf("GenerateImage bytes = %x, want raw JPEG %x (must not be base64-encoded)", gotBytes, rawJPEG)
	}
	if gotMIME != "image/jpeg" {
		t.Fatalf("GenerateImage mimeType = %q, want image/jpeg", gotMIME)
	}

	// Verify wire payload sent OutputMIMEType and OutputCompressionQuality (mapped by Vertex SDK to imageOutputOptions).
	var reqJSON map[string]any
	if err := json.Unmarshal(capturedBody, &reqJSON); err != nil {
		t.Fatalf("unmarshal captured request: %v", err)
	}
	genCfg, ok := reqJSON["generationConfig"].(map[string]any)
	if !ok {
		t.Fatalf("missing generationConfig in request: %s", string(capturedBody))
	}
	imgCfg, ok := genCfg["imageConfig"].(map[string]any)
	if !ok {
		t.Fatalf("missing imageConfig in generationConfig: %s", string(capturedBody))
	}
	imgOutOpts, ok := imgCfg["imageOutputOptions"].(map[string]any)
	if !ok {
		t.Fatalf("missing imageOutputOptions in imageConfig: %s", string(capturedBody))
	}
	if imgOutOpts["mimeType"] != "image/jpeg" {
		t.Errorf("wire imageOutputOptions.mimeType = %v, want image/jpeg", imgOutOpts["mimeType"])
	}
	if imgOutOpts["compressionQuality"] != float64(85) {
		t.Errorf("wire imageOutputOptions.compressionQuality = %v, want 85", imgOutOpts["compressionQuality"])
	}
}

func TestExtractGeneratedVideoURI(t *testing.T) {
	v := &genai.GeneratedVideo{
		Video: &genai.Video{
			URI: "gs://my-bucket/videos/out.mp4",
		},
	}
	if got := extractGeneratedVideoURI(v); got != "gs://my-bucket/videos/out.mp4" {
		t.Fatalf("extractGeneratedVideoURI(v) = %q, want %q", got, "gs://my-bucket/videos/out.mp4")
	}
}

func TestBuildImageGenerateConfig_ModalitiesAndTools(t *testing.T) {
	t.Run("standard model requests TEXT and IMAGE with GoogleSearch tool", func(t *testing.T) {
		cfg := buildImageGenerateConfig("gemini-nano-banana-2.1")
		if len(cfg.ResponseModalities) != 2 || cfg.ResponseModalities[0] != "TEXT" || cfg.ResponseModalities[1] != "IMAGE" {
			t.Fatalf("ResponseModalities = %v, want [TEXT IMAGE]", cfg.ResponseModalities)
		}
		if cfg.ImageConfig == nil || cfg.ImageConfig.AspectRatio != "9:16" {
			t.Fatalf("ImageConfig = %+v, want AspectRatio 9:16", cfg.ImageConfig)
		}
		if len(cfg.Tools) != 1 || cfg.Tools[0].GoogleSearch == nil {
			t.Fatalf("Tools = %+v, want GoogleSearch enabled", cfg.Tools)
		}
	})

	t.Run("lite model requests TEXT and IMAGE without tools", func(t *testing.T) {
		cfg := buildImageGenerateConfig("gemini-3.1-flash-lite-image")
		if len(cfg.ResponseModalities) != 2 || cfg.ResponseModalities[0] != "TEXT" || cfg.ResponseModalities[1] != "IMAGE" {
			t.Fatalf("ResponseModalities = %v, want [TEXT IMAGE]", cfg.ResponseModalities)
		}
		if len(cfg.Tools) != 0 {
			t.Fatalf("Tools = %+v, want empty for lite model", cfg.Tools)
		}
	})
}

func TestExtractAltText(t *testing.T) {
	t.Run("extracts non-thought text and ignores thought parts", func(t *testing.T) {
		parts := []*genai.Part{
			{
				Thought: true,
				Text:    "Thinking about lighting and camera angle...",
			},
			{
				Thought: false,
				InlineData: &genai.Blob{
					MIMEType: "image/png",
					Data:     []byte("png-bytes"),
				},
			},
			{
				Thought: false,
				Text:    "Sunny 72°F in San Francisco with a miniature Golden Gate Bridge rising through soft coastal mist.",
			},
		}

		got := extractAltText(parts)
		want := "Sunny 72°F in San Francisco with a miniature Golden Gate Bridge rising through soft coastal mist."
		if got != want {
			t.Fatalf("extractAltText() = %q, want %q", got, want)
		}
	})

	t.Run("returns empty string when text part is absent or only thought text exists", func(t *testing.T) {
		parts := []*genai.Part{
			{
				Thought: true,
				Text:    "Internal reasoning only.",
			},
			{
				Thought: false,
				InlineData: &genai.Blob{
					MIMEType: "image/png",
					Data:     []byte("png-bytes"),
				},
			},
		}

		if got := extractAltText(parts); got != "" {
			t.Fatalf("extractAltText(no non-thought text) = %q, want empty string", got)
		}
	})

	t.Run("sanitizes markdown, newlines, and extra whitespace", func(t *testing.T) {
		parts := []*genai.Part{
			{
				Text: "## **Tokyo**, 18°C\n- Light rain over miniature Shibuya Crossing.\n`Soft pastel sky.`",
			},
		}

		got := extractAltText(parts)
		want := "Tokyo, 18°C Light rain over miniature Shibuya Crossing. Soft pastel sky."
		if got != want {
			t.Fatalf("extractAltText(markdown) = %q, want %q", got, want)
		}
	})
}
