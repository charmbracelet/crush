package agent

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"charm.land/catwalk/v3/pkg/catwalk"
	"charm.land/fantasy"
	"charm.land/fantasy/providers/anthropic"
	"charm.land/fantasy/providers/azure"
	"charm.land/fantasy/providers/google"
	"charm.land/fantasy/providers/openai"
	"charm.land/fantasy/providers/openaicompat"
	"github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/discover"
	"github.com/stretchr/testify/require"
)

// qwenTitleModelCfg selects a model whose provider_options turn thinking off,
// which only reaches the request if the title call forwards them.
var qwenTitleModelCfg = config.SelectedModel{
	Provider: "qwen",
	ProviderOptions: map[string]any{
		"extra_body": map[string]any{
			"chat_template_kwargs": map[string]any{"enable_thinking": false},
		},
	},
}

// titleTestProviderConfig is a known custom provider: openai-compat under
// the hood, on the path of getProviderOptions that keeps a user's extra_body.
func titleTestProviderConfig(t *testing.T) config.ProviderConfig {
	t.Helper()
	types := discover.RegisteredProviderTypes()
	require.NotEmpty(t, types, "expected registered custom provider types")
	return config.ProviderConfig{ID: "qwen", Type: catwalk.Type(types[0])}
}

// chatTemplateKwargs returns the chat_template_kwargs the openai-compat
// options carry in their extra body, or nil when there is none.
func chatTemplateKwargs(t *testing.T, opts fantasy.ProviderOptions) map[string]any {
	t.Helper()
	parsed, ok := opts[openaicompat.Name].(*openaicompat.ProviderOptions)
	require.True(t, ok, "options should parse as openai-compat provider options: %T", opts[openaicompat.Name])
	if parsed.ExtraBody == nil {
		return nil
	}
	body, err := json.Marshal(parsed.ExtraBody)
	require.NoError(t, err)
	var extra map[string]any
	require.NoError(t, json.Unmarshal(body, &extra))
	kwargs, _ := extra["chat_template_kwargs"].(map[string]any)
	return kwargs
}

// optCaptureModel records the provider options of each call it serves.
type optCaptureModel struct {
	fastModel
	calls chan fantasy.Call
}

func (m *optCaptureModel) Stream(ctx context.Context, call fantasy.Call) (fantasy.StreamResponse, error) {
	m.calls <- call
	return m.fastModel.Stream(ctx, call)
}

// titleAgent builds an agent over env whose small (title) model records its
// calls, with the given configured providers.
func titleAgent(t *testing.T, env fakeEnv, providers *csync.Map[string, config.ProviderConfig]) (*sessionAgent, *optCaptureModel) {
	t.Helper()
	return titleAgentFor(t, env, providers, catwalk.Model{ID: "qwen3-32b"}, qwenTitleModelCfg)
}

// titleAgentFor is titleAgent with the small model's catwalk and selected
// model config given.
func titleAgentFor(t *testing.T, env fakeEnv, providers *csync.Map[string, config.ProviderConfig], catwalkCfg catwalk.Model, modelCfg config.SelectedModel) (*sessionAgent, *optCaptureModel) {
	t.Helper()
	small := &optCaptureModel{calls: make(chan fantasy.Call, 4)}
	sa := NewSessionAgent(SessionAgentOptions{
		MCP: mcp.NewManager(nil),
		Models: fixedModels(
			Model{Model: fastModel{}, CatwalkCfg: catwalk.Model{ID: "large"}},
			Model{Model: small, CatwalkCfg: catwalkCfg, ModelCfg: modelCfg},
		),
		Cfg:      config.NewTestStore(&config.Config{Options: &config.Options{}, Providers: providers}),
		Sessions: env.sessions,
		Messages: env.messages,
	}).(*sessionAgent)
	return sa, small
}

// generateTitle runs one title generation to completion and returns the
// call the small model served.
func generateTitle(t *testing.T, sa *sessionAgent, env fakeEnv, small *optCaptureModel) fantasy.Call {
	t.Helper()
	sess, err := env.sessions.Create(t.Context(), "Untitled")
	require.NoError(t, err)
	sa.GenerateTitle(t.Context(), sess.ID, "add a login page")
	call := <-small.calls
	require.True(t, sa.titles.wait(5*time.Second), "the title finishes")
	return call
}

func TestTitleProviderOptions(t *testing.T) {
	t.Parallel()
	providerCfg := titleTestProviderConfig(t)

	t.Run("a model without provider_options gets no chat_template_kwargs", func(t *testing.T) {
		t.Parallel()
		m := Model{CatwalkCfg: catwalk.Model{ID: "qwen3-32b"}}
		require.Empty(t, chatTemplateKwargs(t, getProviderOptions(m, providerCfg)))
	})

	t.Run("model provider_options survive for openai-compat providers", func(t *testing.T) {
		t.Parallel()
		m := Model{CatwalkCfg: catwalk.Model{ID: "qwen3-32b"}, ModelCfg: qwenTitleModelCfg}
		kwargs := chatTemplateKwargs(t, getProviderOptions(m, providerCfg))
		require.Equal(t, false, kwargs["enable_thinking"], "chat_template_kwargs should survive")
	})
}

// TestGenerateTitle_ForwardsProviderOptions: the title call carries the
// provider_options the user set on the small model.
func TestGenerateTitle_ForwardsProviderOptions(t *testing.T) {
	t.Parallel()
	env := testEnv(t)
	providers := csync.NewMap[string, config.ProviderConfig]()
	providers.Set("qwen", titleTestProviderConfig(t))
	sa, small := titleAgent(t, env, providers)

	call := generateTitle(t, sa, env, small)
	kwargs := chatTemplateKwargs(t, call.ProviderOptions)
	require.Equal(t, false, kwargs["enable_thinking"], "the title call must carry the model's provider options")
}

// TestGenerateTitle_NoProviderOptions: none are sent when the model's
// provider has no config entry, or when the agent has no config store.
func TestGenerateTitle_NoProviderOptions(t *testing.T) {
	t.Parallel()

	t.Run("provider not configured", func(t *testing.T) {
		t.Parallel()
		env := testEnv(t)
		sa, small := titleAgent(t, env, csync.NewMap[string, config.ProviderConfig]())
		require.Empty(t, generateTitle(t, sa, env, small).ProviderOptions)
	})

	t.Run("no config store", func(t *testing.T) {
		t.Parallel()
		env := testEnv(t)
		providers := csync.NewMap[string, config.ProviderConfig]()
		providers.Set("qwen", titleTestProviderConfig(t))
		sa, small := titleAgent(t, env, providers)
		sa.cfg = nil
		require.Empty(t, generateTitle(t, sa, env, small).ProviderOptions)
	})
}

// TestUserProviderOptions_NoReasoningDefaults: title calls get none of the
// reasoning settings a normal run derives from the model, but keep the
// user's own.
func TestUserProviderOptions_NoReasoningDefaults(t *testing.T) {
	t.Parallel()
	reasoning := catwalk.Reasoning{
		Thinking:     catwalk.ThinkingToggleable,
		EffortLevels: catwalk.NewEffortLevels("low", "high"),
	}

	t.Run("gemini 2 gets no thinking budget", func(t *testing.T) {
		t.Parallel()
		m := Model{CatwalkCfg: catwalk.Model{ID: "gemini-2.0-flash"}}
		cfg := config.ProviderConfig{ID: string(catwalk.InferenceProviderGemini)}
		require.NotNil(t, getProviderOptions(m, cfg)[google.Name].(*google.ProviderOptions).ThinkingConfig)
		require.Nil(t, userProviderOptions(m, cfg)[google.Name].(*google.ProviderOptions).ThinkingConfig)
	})

	t.Run("gemini keeps the user's thinking_config", func(t *testing.T) {
		t.Parallel()
		m := Model{
			CatwalkCfg: catwalk.Model{ID: "gemini-2.5-flash", Reasoning: reasoning},
			ModelCfg: config.SelectedModel{ProviderOptions: map[string]any{
				"thinking_config": map[string]any{"thinking_budget": 0},
			}},
		}
		cfg := config.ProviderConfig{ID: string(catwalk.InferenceProviderGemini)}
		tc := userProviderOptions(m, cfg)[google.Name].(*google.ProviderOptions).ThinkingConfig
		require.NotNil(t, tc)
		require.NotNil(t, tc.ThinkingBudget)
		require.Equal(t, int64(0), *tc.ThinkingBudget)
	})

	t.Run("openai gets no reasoning_effort", func(t *testing.T) {
		t.Parallel()
		m := Model{
			CatwalkCfg: catwalk.Model{ID: "gpt-5", Reasoning: reasoning},
			ModelCfg:   config.SelectedModel{ReasoningEffort: "high"},
		}
		cfg := config.ProviderConfig{ID: "openai", Type: catwalk.TypeResponses}
		require.NotNil(t, getProviderOptions(m, cfg)[openai.Name].(*openai.ResponsesProviderOptions).ReasoningEffort)
		got := userProviderOptions(m, cfg)[openai.Name].(*openai.ResponsesProviderOptions)
		require.Nil(t, got.ReasoningEffort)
		require.Nil(t, got.ReasoningSummary)
	})

	t.Run("azure gets no reasoning summary", func(t *testing.T) {
		t.Parallel()
		m := Model{CatwalkCfg: catwalk.Model{ID: "gpt-5", Reasoning: reasoning}}
		cfg := config.ProviderConfig{ID: string(catwalk.InferenceProviderAzure)}
		require.NotNil(t, getProviderOptions(m, cfg)[azure.Name].(*openai.ResponsesProviderOptions).ReasoningSummary)
		require.Nil(t, userProviderOptions(m, cfg)[azure.Name].(*openai.ResponsesProviderOptions).ReasoningSummary)
	})

	t.Run("openai-compat keeps the user's extra_body and adds no thinking", func(t *testing.T) {
		t.Parallel()
		m := Model{CatwalkCfg: catwalk.Model{ID: "glm-4.6", Reasoning: reasoning}, ModelCfg: qwenTitleModelCfg}
		cfg := config.ProviderConfig{ID: string(catwalk.InferenceProviderZAI), Type: catwalk.TypeCompletions}
		require.Contains(t, getProviderOptions(m, cfg)[openaicompat.Name].(*openaicompat.ProviderOptions).ExtraBody, "thinking")
		opts := userProviderOptions(m, cfg)
		require.NotContains(t, opts[openaicompat.Name].(*openaicompat.ProviderOptions).ExtraBody, "thinking")
		require.Equal(t, false, chatTemplateKwargs(t, opts)["enable_thinking"])
	})

	t.Run("catwalk provider_options are skipped", func(t *testing.T) {
		t.Parallel()
		m := Model{CatwalkCfg: catwalk.Model{
			ID:      "gemini-2.0-flash",
			Options: catwalk.ModelOptions{ProviderOptions: map[string]any{"cached_content": "catwalk"}},
		}}
		cfg := config.ProviderConfig{ID: string(catwalk.InferenceProviderGemini)}
		require.Equal(t, "catwalk", getProviderOptions(m, cfg)[google.Name].(*google.ProviderOptions).CachedContent)
		require.Empty(t, userProviderOptions(m, cfg)[google.Name].(*google.ProviderOptions).CachedContent)
	})

	t.Run("anthropic gets no thinking budget", func(t *testing.T) {
		t.Parallel()
		m := Model{
			CatwalkCfg: catwalk.Model{ID: "claude-sonnet-4", Reasoning: catwalk.Reasoning{Thinking: catwalk.ThinkingToggleable}},
			ModelCfg:   config.SelectedModel{Think: true},
		}
		cfg := config.ProviderConfig{ID: "anthropic", Type: catwalk.TypeMessages}
		require.NotNil(t, getProviderOptions(m, cfg)[anthropic.Name].(*anthropic.ProviderOptions).Thinking)
		got := userProviderOptions(m, cfg)[anthropic.Name].(*anthropic.ProviderOptions)
		require.Nil(t, got.Thinking)
		require.Nil(t, got.Effort)
	})
}

// TestGenerateTitle_NonReasoningGemini: a Gemini 2 model catwalk says cannot
// reason keeps its 40-token title budget, so it must not be sent a thinking
// budget that would use it up and leave the session untitled.
func TestGenerateTitle_NonReasoningGemini(t *testing.T) {
	t.Parallel()
	env := testEnv(t)
	providers := csync.NewMap[string, config.ProviderConfig]()
	gemini := string(catwalk.InferenceProviderGemini)
	providers.Set(gemini, config.ProviderConfig{ID: gemini})
	sa, small := titleAgentFor(t, env, providers,
		catwalk.Model{ID: "gemini-2.0-flash"},
		config.SelectedModel{Provider: gemini},
	)

	call := generateTitle(t, sa, env, small)
	require.NotNil(t, call.MaxOutputTokens)
	require.Equal(t, int64(40), *call.MaxOutputTokens)
	opts, ok := call.ProviderOptions[google.Name].(*google.ProviderOptions)
	require.True(t, ok, "options should parse as google provider options")
	require.Nil(t, opts.ThinkingConfig, "no thinking_config for a title call")
}
