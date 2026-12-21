package genai

import (
	"bytes"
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
				MIMEType: "image/png",
				Data:     finalRender,
			},
		},
	}

	got := extractFinalImageBytes(parts)
	if !bytes.Equal(got, finalRender) {
		t.Fatalf("extractFinalImageBytes(thought+final) = %q, want %q", string(got), string(finalRender))
	}
}

func TestExtractFinalImageBytes_FallbackWhenOnlyThoughtPresent(t *testing.T) {
	thoughtDraft := []byte("only-thought-image")
	parts := []*genai.Part{
		{
			Thought: true,
			InlineData: &genai.Blob{
				MIMEType: "image/png",
				Data:     thoughtDraft,
			},
		},
	}

	got := extractFinalImageBytes(parts)
	if !bytes.Equal(got, thoughtDraft) {
		t.Fatalf("extractFinalImageBytes(thoughtOnly) = %q, want %q", string(got), string(thoughtDraft))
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
