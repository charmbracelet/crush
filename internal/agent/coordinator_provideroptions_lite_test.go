//go:build liteprovider

package agent

import (
	"testing"

	"charm.land/catwalk/v3/pkg/catwalk"
	"github.com/charmbracelet/crush/internal/agent/liteprovider/anthropic"
	"github.com/charmbracelet/crush/internal/agent/liteprovider/openaicompat"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/discover"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGetProviderOptionsReasoningEffort(t *testing.T) {
	// Bedrock is Fantasy's Anthropic under a different provider name; options
	// must land under anthropic.Name so the Anthropic language model picks them up.
	tests := []struct {
		name         string
		providerType catwalk.Type
	}{
		{"anthropic honors reasoning_effort", catwalk.Type(anthropic.Name)},
		{"bedrock honors reasoning_effort", catwalk.Type(bedrockProviderName)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			model := Model{
				CatwalkCfg: catwalk.Model{
					ID: "claude-opus-4-7",
					Reasoning: catwalk.Reasoning{
						Thinking:     catwalk.ThinkingToggleable,
						EffortLevels: catwalk.NewEffortLevels("max"),
					},
				},
				ModelCfg: config.SelectedModel{
					Provider:        "test",
					ReasoningEffort: "max",
				},
			}
			providerCfg := config.ProviderConfig{ID: "test", Type: tc.providerType}

			opts := getProviderOptions(model, providerCfg)

			raw, ok := opts[anthropic.Name]
			require.True(t, ok, "options should be keyed under anthropic.Name for type %q", tc.providerType)
			parsed, ok := raw.(*anthropic.ProviderOptions)
			require.True(t, ok)
			require.NotNil(t, parsed.Effort)
			assert.Equal(t, anthropic.Effort("max"), *parsed.Effort)
		})
	}
}

func TestGetProviderOptionsReasoningEffortCustomProvider(t *testing.T) {
	// Custom local providers (lmstudio, ollama, omlx, litellm, llamacpp)
	// go through the OpenAI-compat client and must receive the selected
	// reasoning effort like any other OpenAI-compatible provider.
	for _, providerType := range discover.RegisteredProviderTypes() {
		t.Run(providerType, func(t *testing.T) {
			model := Model{
				CatwalkCfg: catwalk.Model{
					ID: "qwen/qwen3-8b",
					Reasoning: catwalk.Reasoning{
						Thinking:     catwalk.ThinkingToggleable,
						EffortLevels: catwalk.NewEffortLevels("low", "medium", "high"),
					},
				},
				ModelCfg: config.SelectedModel{
					Provider:        "local",
					Model:           "qwen/qwen3-8b",
					ReasoningEffort: "high",
				},
			}
			providerCfg := config.ProviderConfig{ID: "local", Type: catwalk.Type(providerType)}

			opts := getProviderOptions(model, providerCfg)

			raw, ok := opts[openaicompat.Name]
			require.True(t, ok, "options should be keyed under openaicompat.Name for type %q", providerType)
			parsed, ok := raw.(*openaicompat.ProviderOptions)
			require.True(t, ok)
			require.NotNil(t, parsed.ReasoningEffort)
			assert.Equal(t, "high", string(*parsed.ReasoningEffort))
		})
	}
}

func TestGetProviderOptionsReasoningEffortFallback(t *testing.T) {
	model := Model{
		CatwalkCfg: catwalk.Model{
			ID: "glm-5.2",
			Reasoning: catwalk.Reasoning{
				Thinking:     catwalk.ThinkingToggleable,
				EffortLevels: catwalk.NewEffortLevels("high", "max"),
			},
		},
		ModelCfg: config.SelectedModel{
			Provider: "zai",
		},
	}
	providerCfg := config.ProviderConfig{
		ID:   string(catwalk.InferenceProviderZAI),
		Type: openaicompat.Name,
	}

	opts := getProviderOptions(model, providerCfg)

	raw, ok := opts[openaicompat.Name]
	require.True(t, ok)
	parsed, ok := raw.(*openaicompat.ProviderOptions)
	require.True(t, ok)
	require.NotNil(t, parsed.ReasoningEffort)
	assert.Equal(t, "high", string(*parsed.ReasoningEffort))

	thinking, ok := parsed.ExtraBody["thinking"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "enabled", thinking["type"])
}

func TestGetProviderOptionsTopKExtraBody(t *testing.T) {
	// "ollama" has a registered discover.Enricher, so it is treated as a
	// known custom provider speaking openai-compat.
	knownCustomProviderCfg := config.ProviderConfig{ID: "ollama", Type: "ollama"}

	t.Run("model top_k is injected into extra_body for known custom providers", func(t *testing.T) {
		model := Model{
			CatwalkCfg: catwalk.Model{ID: "llama3"},
			ModelCfg:   config.SelectedModel{Provider: "ollama", TopK: ptr(int64(40))},
		}

		opts := getProviderOptions(model, knownCustomProviderCfg)

		raw, ok := opts[openaicompat.Name]
		require.True(t, ok)
		parsed, ok := raw.(*openaicompat.ProviderOptions)
		require.True(t, ok)
		topK, ok := parsed.ExtraBody["top_k"].(int64)
		require.True(t, ok)
		assert.Equal(t, int64(40), topK)
	})

	t.Run("falls back to catwalk top_k when the model config has none", func(t *testing.T) {
		model := Model{
			CatwalkCfg: catwalk.Model{
				ID:      "llama3",
				Options: catwalk.ModelOptions{TopK: ptr(int64(64))},
			},
			ModelCfg: config.SelectedModel{Provider: "ollama"},
		}

		opts := getProviderOptions(model, knownCustomProviderCfg)

		raw, ok := opts[openaicompat.Name]
		require.True(t, ok)
		parsed, ok := raw.(*openaicompat.ProviderOptions)
		require.True(t, ok)
		topK, ok := parsed.ExtraBody["top_k"].(int64)
		require.True(t, ok)
		assert.Equal(t, int64(64), topK)
	})

	t.Run("does not set extra_body when no top_k is configured anywhere", func(t *testing.T) {
		model := Model{
			CatwalkCfg: catwalk.Model{ID: "llama3"},
			ModelCfg:   config.SelectedModel{Provider: "ollama"},
		}

		opts := getProviderOptions(model, knownCustomProviderCfg)

		raw, ok := opts[openaicompat.Name]
		require.True(t, ok)
		parsed, ok := raw.(*openaicompat.ProviderOptions)
		require.True(t, ok)
		_, hasTopK := parsed.ExtraBody["top_k"]
		assert.False(t, hasTopK)
	})

	t.Run("does not overwrite an explicitly configured extra_body.top_k", func(t *testing.T) {
		model := Model{
			CatwalkCfg: catwalk.Model{ID: "llama3"},
			ModelCfg: config.SelectedModel{
				Provider: "ollama",
				TopK:     ptr(int64(40)),
				ProviderOptions: map[string]any{
					"extra_body": map[string]any{"top_k": 7},
				},
			},
		}

		opts := getProviderOptions(model, knownCustomProviderCfg)

		raw, ok := opts[openaicompat.Name]
		require.True(t, ok)
		parsed, ok := raw.(*openaicompat.ProviderOptions)
		require.True(t, ok)
		assert.EqualValues(t, 7, parsed.ExtraBody["top_k"])
	})

	t.Run("is not injected for providers outside the known-custom-provider default branch", func(t *testing.T) {
		model := Model{
			CatwalkCfg: catwalk.Model{ID: "glm-5.2"},
			ModelCfg:   config.SelectedModel{Provider: "zai", TopK: ptr(int64(40))},
		}
		providerCfg := config.ProviderConfig{ID: string(catwalk.InferenceProviderZAI), Type: openaicompat.Name}

		opts := getProviderOptions(model, providerCfg)

		raw, ok := opts[openaicompat.Name]
		require.True(t, ok)
		parsed, ok := raw.(*openaicompat.ProviderOptions)
		require.True(t, ok)
		_, hasTopK := parsed.ExtraBody["top_k"]
		assert.False(t, hasTopK)
	})
}

func TestGetProviderOptionsMalformedFallback(t *testing.T) {
	model := Model{
		CatwalkCfg: catwalk.Model{ID: "llama3"},
		ModelCfg: config.SelectedModel{
			Provider:        "ollama",
			TopK:            ptr(int64(40)),
			ProviderOptions: map[string]any{"user": 5.0},
		},
	}
	providerCfg := config.ProviderConfig{ID: "test", Type: "ollama"}

	opts := getProviderOptions(model, providerCfg)

	raw, ok := opts[openaicompat.Name]
	require.True(t, ok, "malformed provider_options should still fall back to top_k")
	parsed, ok := raw.(*openaicompat.ProviderOptions)
	require.True(t, ok)

	// The malformed fields are dropped; only the injected top_k survives.
	assert.Nil(t, parsed.User)
	assert.Nil(t, parsed.ReasoningEffort)
	require.Len(t, parsed.ExtraBody, 1)
	topK, ok := parsed.ExtraBody["top_k"].(int64)
	require.True(t, ok)
	assert.Equal(t, int64(40), topK)
}

func TestCallTopK(t *testing.T) {
	knownCustomProviderCfg := config.ProviderConfig{ID: "ollama", Type: "ollama"}

	tests := []struct {
		name        string
		providerCfg config.ProviderConfig
		want        *int64
	}{
		{
			name:        "suppressed for known custom providers",
			providerCfg: knownCustomProviderCfg,
			want:        nil,
		},
		{
			name:        "passed through for openai-compat hosted providers",
			providerCfg: config.ProviderConfig{ID: "zai", Type: openaicompat.Name},
			want:        ptr(int64(40)),
		},
		{
			name:        "passed through for anthropic",
			providerCfg: config.ProviderConfig{ID: "anthropic", Type: catwalk.Type(anthropic.Name)},
			want:        ptr(int64(40)),
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := callTopK(tc.providerCfg, ptr(int64(40)))
			if tc.want == nil {
				assert.Nil(t, got)
				return
			}
			require.NotNil(t, got)
			assert.Equal(t, *tc.want, *got)
		})
	}

	t.Run("nil input stays nil regardless of provider", func(t *testing.T) {
		assert.Nil(t, callTopK(knownCustomProviderCfg, nil))
		assert.Nil(t, callTopK(config.ProviderConfig{Type: openaicompat.Name}, nil))
	})
}
