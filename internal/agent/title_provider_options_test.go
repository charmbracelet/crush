package agent

import (
	"encoding/json"
	"testing"
	"time"

	"charm.land/catwalk/v3/pkg/catwalk"
	"charm.land/fantasy/v2"
	"charm.land/fantasy/v2/api/chatcompletions"
	"charm.land/fantasy/v2/api/generatecontent"
	"charm.land/fantasy/v2/api/messages"
	"charm.land/fantasy/v2/api/responses"
	"charm.land/fantasy/v2/fantasytest"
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

// chatTemplateKwargs returns the chat_template_kwargs carried in the extra
// body of a request's provider options, or nil when there is none.
func chatTemplateKwargs(t *testing.T, opts ProviderOptions) map[string]any {
	t.Helper()
	raw, ok := opts.Extra["chat_template_kwargs"]
	if !ok {
		return nil
	}
	var kwargs map[string]any
	require.NoError(t, json.Unmarshal(raw, &kwargs))
	return kwargs
}

func requestAsProviderOptions(req *fantasy.Request) ProviderOptions {
	opts := ProviderOptions{Options: req.Options, Reasoning: req.Reasoning, ParallelToolCalls: req.ParallelToolCalls}
	// Only chat completions requests are read back here.
	if o, ok := fantasy.OptionFor[*chatcompletions.Options](req); ok {
		opts.Extra = o.Extra
	}
	return opts
}

// titleAgent builds an agent over env whose small (title) model records its
// calls, with the given configured providers.
func titleAgent(t *testing.T, env fakeEnv, providers *csync.Map[string, config.ProviderConfig]) (*sessionAgent, *fantasytest.Fake) {
	t.Helper()
	return titleAgentFor(t, env, providers, catwalk.Model{ID: "qwen3-32b"}, qwenTitleModelCfg)
}

// titleAgentFor is titleAgent with the small model's catwalk and selected
// model config given.
func titleAgentFor(t *testing.T, env fakeEnv, providers *csync.Map[string, config.ProviderConfig], catwalkCfg catwalk.Model, modelCfg config.SelectedModel) (*sessionAgent, *fantasytest.Fake) {
	t.Helper()
	small := textModel("title")
	sa := NewSessionAgent(SessionAgentOptions{
		MCP: mcp.NewManager(nil),
		Models: fixedModels(
			Model{Model: textModel("title"), CatwalkCfg: catwalk.Model{ID: "large"}},
			Model{Model: small, CatwalkCfg: catwalkCfg, ModelCfg: modelCfg},
		),
		Cfg:      config.NewTestStore(&config.Config{Options: &config.Options{}, Providers: providers}),
		Sessions: env.sessions,
		Messages: env.messages,
	}).(*sessionAgent)
	return sa, small
}

// generateTitle runs one title generation to completion and returns the
// request the small model served.
func generateTitle(t *testing.T, sa *sessionAgent, env fakeEnv, small *fantasytest.Fake) *fantasy.Request {
	t.Helper()
	sess, err := env.sessions.Create(t.Context(), "Untitled")
	require.NoError(t, err)
	sa.GenerateTitle(t.Context(), sess.ID, "add a login page")
	require.True(t, sa.titles.wait(5*time.Second), "the title finishes")
	reqs := small.Requests()
	require.Len(t, reqs, 1)
	return &reqs[0]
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

	req := generateTitle(t, sa, env, small)
	kwargs := chatTemplateKwargs(t, requestAsProviderOptions(req))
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
		req := generateTitle(t, sa, env, small)
		require.Empty(t, requestAsProviderOptions(req).Extra)
		require.Nil(t, req.Reasoning)
	})

	t.Run("no config store", func(t *testing.T) {
		t.Parallel()
		env := testEnv(t)
		providers := csync.NewMap[string, config.ProviderConfig]()
		providers.Set("qwen", titleTestProviderConfig(t))
		sa, small := titleAgent(t, env, providers)
		sa.cfg = nil
		req := generateTitle(t, sa, env, small)
		require.Empty(t, requestAsProviderOptions(req).Extra)
		require.Nil(t, req.Reasoning)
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
		got, ok := optionFor[*generatecontent.Options](getProviderOptions(m, cfg))
		require.True(t, ok)
		require.NotNil(t, got.ThinkingBudget)
		got, ok = optionFor[*generatecontent.Options](userProviderOptions(m, cfg))
		require.True(t, ok)
		require.Nil(t, got.ThinkingBudget)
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
		got, ok := optionFor[*generatecontent.Options](userProviderOptions(m, cfg))
		require.True(t, ok)
		require.NotNil(t, got.ThinkingBudget)
		require.Equal(t, 0, *got.ThinkingBudget)
	})

	t.Run("openai gets no reasoning_effort", func(t *testing.T) {
		t.Parallel()
		m := Model{
			CatwalkCfg: catwalk.Model{ID: "gpt-5", Reasoning: reasoning},
			ModelCfg:   config.SelectedModel{ReasoningEffort: "high"},
		}
		cfg := config.ProviderConfig{ID: "openai", Type: catwalk.TypeResponses}
		require.NotNil(t, getProviderOptions(m, cfg).Reasoning)
		got, ok := optionFor[*responses.Options](userProviderOptions(m, cfg))
		require.True(t, ok)
		require.Empty(t, got.ReasoningSummary)
		require.Nil(t, userProviderOptions(m, cfg).Reasoning)
	})

	t.Run("openai-compat keeps the user's extra_body and adds no thinking", func(t *testing.T) {
		t.Parallel()
		m := Model{CatwalkCfg: catwalk.Model{ID: "glm-4.6", Reasoning: reasoning}, ModelCfg: qwenTitleModelCfg}
		cfg := config.ProviderConfig{ID: string(catwalk.InferenceProviderZAI), Type: catwalk.TypeCompletions}
		require.Contains(t, getProviderOptions(m, cfg).Extra, "thinking")
		opts := userProviderOptions(m, cfg)
		require.NotContains(t, opts.Extra, "thinking")
		require.Equal(t, false, chatTemplateKwargs(t, opts)["enable_thinking"])
		_, ok := optionFor[*chatcompletions.Options](opts)
		require.True(t, ok)
	})

	t.Run("catwalk provider_options are skipped", func(t *testing.T) {
		t.Parallel()
		m := Model{CatwalkCfg: catwalk.Model{
			ID:      "gemini-2.0-flash",
			Options: catwalk.ModelOptions{ProviderOptions: map[string]any{"cached_content": "catwalk"}},
		}}
		cfg := config.ProviderConfig{ID: string(catwalk.InferenceProviderGemini)}
		got, ok := optionFor[*generatecontent.Options](getProviderOptions(m, cfg))
		require.True(t, ok)
		require.Equal(t, "catwalk", got.CachedContent)
		got, ok = optionFor[*generatecontent.Options](userProviderOptions(m, cfg))
		require.True(t, ok)
		require.Empty(t, got.CachedContent)
	})

	t.Run("anthropic gets no thinking budget", func(t *testing.T) {
		t.Parallel()
		m := Model{
			CatwalkCfg: catwalk.Model{ID: "claude-sonnet-4", Reasoning: catwalk.Reasoning{Thinking: catwalk.ThinkingToggleable}},
			ModelCfg:   config.SelectedModel{Think: true},
		}
		cfg := config.ProviderConfig{ID: "anthropic", Type: catwalk.TypeMessages}
		require.NotNil(t, getProviderOptions(m, cfg).Reasoning)
		require.Nil(t, userProviderOptions(m, cfg).Reasoning)
		got, ok := optionFor[*messages.Options](userProviderOptions(m, cfg))
		require.True(t, ok)
		require.False(t, got.AdaptiveThinking)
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

	req := generateTitle(t, sa, env, small)
	require.Equal(t, 40, req.MaxTokens)
	got, ok := optionFor[*generatecontent.Options](requestAsProviderOptions(req))
	require.True(t, ok, "options should carry generatecontent options")
	require.Nil(t, got.ThinkingBudget, "no thinking budget for a title call")
}

// OpenRouter's :exacto suffix is part of the model a title is asked of.
func TestGenerateTitle_KeepsRequestModelID(t *testing.T) {
	t.Parallel()
	env := testEnv(t)
	small := textModel("title")
	sa := NewSessionAgent(SessionAgentOptions{
		MCP: mcp.NewManager(nil),
		Models: fixedModels(
			Model{Model: textModel("title"), CatwalkCfg: catwalk.Model{ID: "large"}},
			Model{
				Model:          small,
				ModelCfg:       config.SelectedModel{Provider: "openrouter", Model: "openai/gpt-oss-120b"},
				RequestModelID: "openai/gpt-oss-120b:exacto",
			},
		),
		Sessions: env.sessions,
		Messages: env.messages,
	}).(*sessionAgent)

	require.Equal(t, "openai/gpt-oss-120b:exacto", generateTitle(t, sa, env, small).Model)
}

// The empty think block keeps local reasoning models from thinking about a
// title.
func TestGenerateTitle_PromptClosesThinking(t *testing.T) {
	t.Parallel()
	env := testEnv(t)
	sa, small := titleAgentFor(t, env, csync.NewMap[string, config.ProviderConfig](),
		catwalk.Model{ID: "small"}, config.SelectedModel{})

	req := generateTitle(t, sa, env, small)
	require.Equal(t, "Generate a concise title for the following content:\n\nadd a login page\n <think>\n\n</think>",
		req.Messages[0].Text())
}
