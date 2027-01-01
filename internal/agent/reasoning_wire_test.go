package agent

import (
	"strings"
	"testing"

	"charm.land/catwalk/v3/pkg/catwalk"
	"charm.land/fantasy/v2"
	"github.com/charmbracelet/crush/internal/agent/hyper"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/stretchr/testify/require"
)

// effortModel is a catalog model offering levels, with chosen selected.
func effortModel(id string, typ catwalk.Type, chosen string, levels ...string) Model {
	model := wireModel(id, catwalk.Reasoning{
		Thinking:     catwalk.ThinkingToggleable,
		EffortLevels: catwalk.NewEffortLevels(levels...),
	})
	model.CatwalkCfg.Type = typ
	model.ModelCfg.ReasoningEffort = chosen
	model.ModelCfg.Think = true
	return model
}

// configuredWire sends the request a turn would, with the options built for
// model.
func configuredWire(t *testing.T, cfg config.ProviderConfig, model Model) wireRequest {
	t.Helper()
	return sendWire(t, cfg, model, getProviderOptions(model, cfg))
}

// Hyper gets its chat completions path once under /v1, and the level the user
// chose.
func TestHyperWire(t *testing.T) {
	t.Parallel()
	cfg := config.ProviderConfig{ID: "hyper", Type: catwalk.Type(hyper.Name), APIKey: "k"}
	levels := []string{"low", "medium", "high", "xhigh", "max"}
	for _, level := range levels {
		t.Run(level, func(t *testing.T) {
			t.Parallel()
			got := configuredWire(t, cfg, effortModel("ergo-1.0", "", level, levels...))
			require.Equal(t, "POST", got.method)
			require.Equal(t, strings.TrimSuffix(hyper.BaseURL(), "/v1")+"/v1/chat/completions", got.url)
			require.Equal(t, level, got.body["reasoning_effort"])
			require.Equal(t, true, got.body["thinking"])
		})
	}

	// A minimal level is not rewritten either.
	got := configuredWire(t, cfg, effortModel("qwen3.8-max", "", "minimal", "none", "minimal", "low"))
	require.Equal(t, "minimal", got.body["reasoning_effort"])
}

func TestHyperBaseURLHasOneVersionSegment(t *testing.T) {
	t.Parallel()
	c := &coordinator{cfg: config.NewTestStore(&config.Config{Options: &config.Options{}})}
	for _, base := range []string{
		"https://hyper.example",
		"https://hyper.example/",
		"https://hyper.example/v1",
		"https://hyper.example/v1/",
	} {
		client, err := c.buildOpenaiCompatModel(base, "k", nil, hyper.Name, false, nil, catwalk.TypeCompletions)
		require.NoError(t, err)
		got := sendRequest(t, client, &fantasy.Request{Model: "m", Messages: []fantasy.Message{fantasy.User("hi")}})
		require.Equal(t, "POST", got.method)
		require.Equal(t, "https://hyper.example/v1/chat/completions", got.url, base)
	}
}

// The max level is sent by name, distinct from xhigh.
func TestMaxEffortWire(t *testing.T) {
	t.Parallel()
	levels := []string{"high", "xhigh", "max"}
	chat := func(body map[string]any) any { return body["reasoning_effort"] }
	object := func(body map[string]any) any {
		r, _ := body["reasoning"].(map[string]any)
		return r["effort"]
	}
	for _, tt := range []struct {
		name   string
		cfg    config.ProviderConfig
		model  string
		typ    catwalk.Type
		effort func(map[string]any) any
		absent string // the other way of naming a level
	}{
		{"deepseek", config.ProviderConfig{ID: "deepseek", Type: catwalk.TypeCompletions}, "deepseek-v4-pro", "", chat, "reasoning"},
		{"zai", config.ProviderConfig{ID: "zai", Type: catwalk.TypeCompletions}, "glm-5.4", "", chat, "reasoning"},
		{"custom", config.ProviderConfig{ID: "custom", Type: catwalk.TypeCompletions}, "kimi-k3.1-pro", "", chat, "reasoning"},
		{"hyper", config.ProviderConfig{ID: "hyper", Type: catwalk.TypeCompletions}, "glm-5.4", "", chat, "reasoning"},
		{"azure completions", config.ProviderConfig{ID: "azure", Type: "azure"}, "deepseek-v4-pro", "", chat, "reasoning"},
		{"openrouter", config.ProviderConfig{ID: "openrouter", Type: catwalk.TypeCompletions}, "vendor/model", "", object, "reasoning_effort"},
		{"vercel", config.ProviderConfig{ID: "vercel", Type: catwalk.TypeCompletions}, "vendor/model", "", object, "reasoning_effort"},
		{"responses", config.ProviderConfig{ID: "openai", Type: catwalk.TypeResponses}, "gpt-5.6-sol", "", object, "reasoning_effort"},
		{"azure responses", config.ProviderConfig{ID: "azure", Type: "azure"}, "gpt-5.6-sol", "", object, "reasoning_effort"},
		{"copilot responses", config.ProviderConfig{ID: "copilot", Type: catwalk.TypeCompletions}, "gpt-5.6-sol", catwalk.TypeResponses, object, "reasoning_effort"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			tt.cfg.APIKey = "k"
			tt.cfg.BaseURL = "https://llm.example/v1"
			for _, level := range []string{"max", "xhigh", "high"} {
				got := configuredWire(t, tt.cfg, effortModel(tt.model, tt.typ, level, levels...))
				require.Equal(t, level, tt.effort(got.body))
				require.NotContains(t, got.body, tt.absent)
			}
		})
	}
}

// A level configured as a body field still wins over the chosen max.
func TestExtraBodyEffortBeatsMax(t *testing.T) {
	t.Parallel()
	cfg := config.ProviderConfig{
		ID: "custom", Type: catwalk.TypeCompletions, BaseURL: "https://llm.example/v1", APIKey: "k",
		ExtraBody: map[string]any{"reasoning_effort": "low"},
	}
	got := configuredWire(t, cfg, effortModel("m", "", "max", "low", "max"))
	require.Equal(t, "low", got.body["reasoning_effort"])
}

// Gemini 3 and later get the chosen level, with thought summaries, whether or
// not fantasy knows the model's family.
func TestGeminiThinkingLevelWire(t *testing.T) {
	t.Parallel()
	cfg := config.ProviderConfig{ID: "gemini", Type: "google", APIKey: "k"}
	for _, tt := range []struct {
		model  string
		levels []string
	}{
		{"gemini-4-neon", []string{"low", "medium", "high", "xhigh"}},
		{"gemini-4-hydrogen", []string{"low", "medium", "high", "xhigh"}},
		{"gemini-4-carbon", []string{"low", "medium", "high"}},
		{"gemini-3.1-pro-preview-customtools", []string{"low", "medium", "high"}},
		{"gemini-3-flash-preview", []string{"minimal", "low", "medium", "high"}},
	} {
		for _, level := range tt.levels {
			t.Run(tt.model+" "+level, func(t *testing.T) {
				t.Parallel()
				got := configuredWire(t, cfg, effortModel(tt.model, "", level, tt.levels...))
				generation, _ := got.body["generationConfig"].(map[string]any)
				require.Equal(t,
					map[string]any{"thinkingLevel": strings.ToUpper(level), "includeThoughts": true},
					generation["thinkingConfig"])
			})
		}
	}
}

// A Responses model whose catalog entry offers no control over reasoning
// still asks for its summary and encrypted reasoning.
func TestResponsesReasoningWithoutControlsWire(t *testing.T) {
	t.Parallel()
	never := catwalk.Reasoning{Thinking: catwalk.ThinkingNever}
	copilot := config.ProviderConfig{ID: "copilot", Type: catwalk.TypeCompletions, BaseURL: "https://llm.example", APIKey: "k"}
	for _, id := range []string{"gpt-6-sol", "gpt-5.3-codex"} {
		model := wireModel(id, never)
		model.CatwalkCfg.Type = catwalk.TypeResponses
		got := configuredWire(t, copilot, model)
		require.True(t, strings.HasSuffix(got.url, "/responses"), got.url)
		require.Equal(t, map[string]any{"summary": "auto"}, got.body["reasoning"], id)
		require.Equal(t, []any{"reasoning.encrypted_content"}, got.body["include"], id)
	}

	// The API also serves models that do not reason.
	cortecs := config.ProviderConfig{ID: "cortecs", Type: catwalk.TypeResponses, BaseURL: "https://llm.example/v1", APIKey: "k"}
	for _, id := range []string{"llama-3.3-70b-instruct", "gpt-4o"} {
		got := configuredWire(t, cortecs, wireModel(id, never))
		require.NotContains(t, got.body, "reasoning", id)
		require.NotContains(t, got.body, "include", id)
	}
}
