package agent

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"charm.land/catwalk/v3/pkg/catwalk"
	"charm.land/fantasy"
	"charm.land/fantasy/providers/openaicompat"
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
	small := &optCaptureModel{calls: make(chan fantasy.Call, 4)}
	sa := NewSessionAgent(SessionAgentOptions{
		Models: fixedModels(
			Model{Model: fastModel{}, CatwalkCfg: catwalk.Model{ID: "large"}},
			Model{Model: small, CatwalkCfg: catwalk.Model{ID: "qwen3-32b"}, ModelCfg: qwenTitleModelCfg},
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

// TestGenerateTitle_ForwardsProviderOptions: the title call carries the same
// provider options a normal run on the small model would send.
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
