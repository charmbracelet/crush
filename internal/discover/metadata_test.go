package discover

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"charm.land/catwalk/v3/pkg/catwalk"
)

func TestApplyDiscoveredMetadata(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		payload string
		// what the model already carries before enrichment.
		seed catwalk.Model
		want catwalk.Model
	}{{
		name: "top-level modalities and context window",
		payload: `{
			"id": "deepseek-v4.1-flash-free",
			"context_window": 200000,
			"input_modalities": ["text", "image"]
		}`,
		seed: catwalk.Model{ID: "deepseek-v4.1-flash-free", Name: "deepseek-v4.1-flash-free"},
		want: catwalk.Model{
			ID:            "deepseek-v4.1-flash-free",
			Name:          "deepseek-v4.1-flash-free",
			ContextWindow: 200000,
			Capabilities:  catwalk.Capabilities{Vision: true},
		},
	}, {
		name: "modalities nested under metadata",
		payload: `{
			"id": "gpt-5.4-mini",
			"metadata": {
				"context_window": 400000,
				"input_modalities": ["text", "image", "pdf"]
			}
		}`,
		seed: catwalk.Model{ID: "gpt-5.4-mini", Name: "gpt-5.4-mini"},
		want: catwalk.Model{
			ID:            "gpt-5.4-mini",
			Name:          "gpt-5.4-mini",
			ContextWindow: 400000,
			Capabilities:  catwalk.Capabilities{Vision: true},
		},
	}, {
		name: "text-only model keeps vision off",
		payload: `{
			"id": "big-pickle",
			"context_window": 200000,
			"input_modalities": ["text"]
		}`,
		seed: catwalk.Model{ID: "big-pickle", Name: "big-pickle"},
		want: catwalk.Model{
			ID:            "big-pickle",
			Name:          "big-pickle",
			ContextWindow: 200000,
			Capabilities:  catwalk.Capabilities{Vision: false},
		},
	}, {
		name: "audio and image both inferred",
		payload: `{
			"id": "mimo-v2.6-flash-free",
			"input_modalities": ["text", "image", "audio", "video"]
		}`,
		seed: catwalk.Model{ID: "mimo-v2.6-flash-free", Name: "mimo-v2.6-flash-free"},
		want: catwalk.Model{
			ID:           "mimo-v2.6-flash-free",
			Name:         "mimo-v2.6-flash-free",
			Capabilities: catwalk.Capabilities{Vision: true, Audio: true},
		},
	}, {
		name: "bare openai payload populates nothing",
		payload: `{
			"id": "gpt-4o",
			"object": "model",
			"created": 1234,
			"owned_by": "system"
		}`,
		seed: catwalk.Model{ID: "gpt-4o", Name: "gpt-4o"},
		want: catwalk.Model{ID: "gpt-4o", Name: "gpt-4o"},
	}, {
		name: "max_context_length spelling",
		payload: `{
			"id": "llama3",
			"max_context_length": 8192,
			"capabilities": {"vision": true}
		}`,
		seed: catwalk.Model{ID: "llama3", Name: "llama3"},
		want: catwalk.Model{
			ID:            "llama3",
			Name:          "llama3",
			ContextWindow: 8192,
			Capabilities:  catwalk.Capabilities{Vision: false},
		},
	}, {
		name: "display name replaces the ID",
		payload: `{
			"id": "kimi-k3",
			"display_name": "Kimi K3"
		}`,
		seed: catwalk.Model{ID: "kimi-k3", Name: "kimi-k3"},
		want: catwalk.Model{ID: "kimi-k3", Name: "Kimi K3"},
	}, {
		// Note: a model the user listed by ID never reaches this function
		// (DiscoverModels skips ExistingModels), so this documents only the
		// fields enrichment refuses to overwrite. A fresh discovered model
		// has Vision false as its zero value, which is indistinguishable
		// from "not configured", so inference flips it to true here.
		name: "configured context window and name are preserved",
		payload: `{
			"id": "kimi-k3",
			"display_name": "Kimi K3",
			"context_window": 1000000,
			"input_modalities": ["text", "image"]
		}`,
		seed: catwalk.Model{
			ID:            "kimi-k3",
			Name:          "Kimi K3 (my config)",
			ContextWindow: 262144,
			Capabilities:  catwalk.Capabilities{Vision: true},
			// Pricing and DefaultMaxTokens are deliberately excluded from
			// discovery, so a configured value simply survives.
			DefaultMaxTokens: 4096,
		},
		want: catwalk.Model{
			ID:               "kimi-k3",
			Name:             "Kimi K3 (my config)",
			ContextWindow:    262144,
			Capabilities:     catwalk.Capabilities{Vision: true},
			DefaultMaxTokens: 4096,
		},
	}, {
		name: "explicit vision flag wins over modality list",
		payload: `{
			"id": "some-vl",
			"input_modalities": ["text"],
			"vision": true
		}`,
		seed: catwalk.Model{ID: "some-vl", Name: "some-vl"},
		want: catwalk.Model{
			ID:           "some-vl",
			Name:         "some-vl",
			Capabilities: catwalk.Capabilities{Vision: true},
		},
	}, {
		name: "explicit vision false wins over modality list",
		payload: `{
			"id": "text-only",
			"input_modalities": ["text", "image"],
			"vision": false
		}`,
		seed: catwalk.Model{ID: "text-only", Name: "text-only"},
		want: catwalk.Model{
			ID:           "text-only",
			Name:         "text-only",
			Capabilities: catwalk.Capabilities{Vision: false},
		},
	}, {
		name: "audio modality implies audio capability",
		payload: `{
			"id": "omni",
			"input_modalities": ["text", "audio"]
		}`,
		seed: catwalk.Model{ID: "omni", Name: "omni"},
		want: catwalk.Model{
			ID:           "omni",
			Name:         "omni",
			Capabilities: catwalk.Capabilities{Audio: true},
		},
	}}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var entry discoveredModel
			require.NoError(t, json.Unmarshal([]byte(tt.payload), &entry))

			model := tt.seed
			applyDiscoveredMetadata(&model, entry)
			require.Equal(t, tt.want, model)
		})
	}
}

func TestApplyDefaultCapabilities(t *testing.T) {
	t.Parallel()

	yes, no := true, false

	tests := []struct {
		name   string
		vision *bool
		audio  *bool
		seed   catwalk.Capabilities
		want   catwalk.Capabilities
	}{{
		name: "no defaults leaves discovery alone",
		seed: catwalk.Capabilities{Vision: true},
		want: catwalk.Capabilities{Vision: true},
	}, {
		name:   "default vision forces false over inferred true",
		vision: &no,
		seed:   catwalk.Capabilities{Vision: true},
		want:   catwalk.Capabilities{Vision: false},
	}, {
		name:   "default vision forces true over inferred false",
		vision: &yes,
		seed:   catwalk.Capabilities{Vision: false},
		want:   catwalk.Capabilities{Vision: true},
	}, {
		name:  "default audio leaves vision untouched",
		audio: &yes,
		seed:  catwalk.Capabilities{Vision: true},
		want:  catwalk.Capabilities{Vision: true, Audio: true},
	}, {
		name:   "both defaults set",
		vision: &yes,
		audio:  &no,
		seed:   catwalk.Capabilities{},
		want:   catwalk.Capabilities{Vision: true, Audio: false},
	}}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			model := catwalk.Model{Capabilities: tt.seed}
			applyDefaultCapabilities(&model, tt.vision, tt.audio)
			require.Equal(t, tt.want, model.Capabilities)
		})
	}
}
