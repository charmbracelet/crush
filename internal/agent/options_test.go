package agent

import (
	"encoding/json/jsontext"
	"testing"

	"charm.land/catwalk/v3/pkg/catwalk"
	"charm.land/fantasy/v2"
	"charm.land/fantasy/v2/api/chatcompletions"
	"charm.land/fantasy/v2/api/messages"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/stretchr/testify/require"
)

func TestProviderOptionsApply_ExtraReachesOnlyItsAPI(t *testing.T) {
	t.Parallel()

	typed := &chatcompletions.Options{
		User:  "someone",
		Extra: map[string]jsontext.Value{"own": jsontext.Value(`1`)},
	}
	opts := ProviderOptions{
		API:     chatcompletions.API,
		Options: []fantasy.Option{typed},
		Extra:   map[string]jsontext.Value{"added": jsontext.Value(`2`)},
	}
	req := &fantasy.Request{}
	opts.apply(req)

	chat, ok := fantasy.OptionFor[*chatcompletions.Options](req)
	require.True(t, ok)
	require.Equal(t, "someone", chat.User)
	require.Contains(t, chat.Extra, "own")
	require.Contains(t, chat.Extra, "added")
	require.Len(t, req.Options, 1, "no other API is given options")

	require.NotContains(t, typed.Extra, "added", "apply must not mutate the configured options")
}

func TestProviderOptionsApply_NoBudgetWithThinkingOff(t *testing.T) {
	t.Parallel()

	opts := ProviderOptions{Reasoning: &fantasy.ReasoningConfig{Effort: fantasy.EffortNone, Budget: 2000}}
	req := &fantasy.Request{}
	opts.apply(req)

	require.NoError(t, req.Validate())
	require.Zero(t, req.Reasoning.Budget)
	require.Equal(t, 2000, opts.Reasoning.Budget, "apply must not mutate the configured reasoning")
}

func TestParseEffort(t *testing.T) {
	t.Parallel()

	for name, want := range map[string]fantasy.Effort{
		"on":     fantasy.EffortAuto,
		" High ": fantasy.EffortHigh,
		"none":   fantasy.EffortNone,
		"max":    fantasy.EffortMax,
	} {
		got, ok := parseEffort(name)
		require.True(t, ok, name)
		require.Equal(t, want, got, name)
	}
	for _, name := range []string{"", "  ", "auto", "bogus"} {
		_, ok := parseEffort(name)
		require.False(t, ok, name)
	}
}

func toggleable(levels ...string) catwalk.Reasoning {
	return catwalk.Reasoning{Thinking: catwalk.ThinkingToggleable, EffortLevels: catwalk.NewEffortLevels(levels...)}
}

func compatProvider(id catwalk.InferenceProvider) config.ProviderConfig {
	return config.ProviderConfig{ID: string(id), Type: catwalk.TypeCompletions, BaseURL: "https://llm.example/v1", APIKey: "k"}
}

func TestPenaltiesReachChatCompletions(t *testing.T) {
	t.Parallel()
	model := wireModel("m", catwalk.Reasoning{})
	cfg := compatProvider("custom")

	opts := getProviderOptions(model, cfg)
	body := sendWire(t, cfg, model, opts.withPenalties(ptr(0.5), ptr(-0.25))).body
	require.InDelta(t, 0.5, body["frequency_penalty"], 0)
	require.InDelta(t, -0.25, body["presence_penalty"], 0)
	require.NotContains(t, opts.Extra, "frequency_penalty", "the caller's options are not mutated")

	body = sendWire(t, cfg, model, opts.withPenalties(nil, nil)).body
	require.NotContains(t, body, "frequency_penalty")
	require.NotContains(t, body, "presence_penalty")

	anthropic := config.ProviderConfig{ID: "anthropic", Type: catwalk.TypeMessages, APIKey: "k"}
	body = sendWire(t, anthropic, model, getProviderOptions(model, anthropic).withPenalties(ptr(0.5), nil)).body
	require.NotContains(t, body, "frequency_penalty", "the Messages API rejects it")
}

func TestZAIStreamsToolCalls(t *testing.T) {
	t.Parallel()
	model := wireModel("glm-5", catwalk.Reasoning{})
	zai := compatProvider(catwalk.InferenceProviderZAI)
	require.Equal(t, true, sendWire(t, zai, model, getProviderOptions(model, zai)).body["tool_stream"])
	require.Nil(t, zai.ExtraBody, "the configured provider is not mutated")

	zai.ExtraBody = map[string]any{"tool_stream": false}
	require.Equal(t, false, sendWire(t, zai, model, getProviderOptions(model, zai)).body["tool_stream"])

	other := compatProvider("custom")
	require.NotContains(t, sendWire(t, other, model, getProviderOptions(model, other)).body, "tool_stream")
}

func TestIoNetReasoning(t *testing.T) {
	t.Parallel()
	cfg := compatProvider(catwalk.InferenceProviderIoNet)
	reasoning := func(model Model) any {
		body := sendWire(t, cfg, model, getProviderOptions(model, cfg)).body
		require.NotContains(t, body, "reasoning_effort")
		return body["reasoning"]
	}

	model := wireModel("m", toggleable("low", "high"))
	model.ModelCfg.ReasoningEffort = "high"
	require.Equal(t, map[string]any{"effort": "high"}, reasoning(model))

	model = wireModel("m", toggleable())
	require.Equal(t, map[string]any{"effort": "none"}, reasoning(model))
	model.ModelCfg.Think = true
	require.Equal(t, map[string]any{"effort": "medium"}, reasoning(model))
}

func TestOpenCodeMiniMaxReasoning(t *testing.T) {
	t.Parallel()
	for _, id := range []catwalk.InferenceProvider{catwalk.InferenceProviderOpenCodeGo, catwalk.InferenceProviderOpenCodeZen} {
		cfg := compatProvider(id)

		model := wireModel("minimax-m3", toggleable("low", "high"))
		model.ModelCfg.ReasoningEffort = "high"
		body := sendWire(t, cfg, model, getProviderOptions(model, cfg)).body
		require.NotContains(t, body, "reasoning_effort")
		require.Equal(t, map[string]any{"type": "adaptive"}, body["thinking"])

		model.CatwalkCfg.ID = "glm-5"
		body = sendWire(t, cfg, model, getProviderOptions(model, cfg)).body
		require.Equal(t, "high", body["reasoning_effort"], "other models take the standard field")
	}
}

// A resumed session's selection holds only a provider and a model, so the
// default level has to come from the catalog on every API.
func TestResumedSessionKeepsDefaultReasoning(t *testing.T) {
	t.Parallel()
	reasoning := toggleable("low", "high")
	reasoning.DefaultEffortLevel = "high"
	for _, cfg := range []config.ProviderConfig{
		{ID: "anthropic", Type: catwalk.TypeMessages},
		{ID: "openai", Type: catwalk.TypeResponses},
		{ID: "gemini", Type: catwalk.TypeCompletions},
		{ID: "openrouter", Type: catwalk.TypeCompletions},
		{ID: "custom", Type: catwalk.TypeCompletions},
	} {
		opts := getProviderOptions(wireModel("m", reasoning), cfg)
		require.NotNil(t, opts.Reasoning, cfg.ID)
		require.Equal(t, fantasy.EffortHigh, opts.Reasoning.Effort, cfg.ID)
	}
}

// Think is the switch of a model that lists no levels.
func TestThinkSwitchWithoutLevels(t *testing.T) {
	t.Parallel()
	cfg := config.ProviderConfig{ID: "anthropic", Type: catwalk.TypeMessages}
	model := wireModel("claude-sonnet-4", toggleable())
	require.Nil(t, getProviderOptions(model, cfg).Reasoning)

	model.ModelCfg.Think = true
	require.Equal(t, &fantasy.ReasoningConfig{Budget: 2000}, getProviderOptions(model, cfg).Reasoning)
}

func TestClaudeOnVertexTakesMessagesOptions(t *testing.T) {
	t.Parallel()
	cfg := config.ProviderConfig{ID: string(catwalk.InferenceProviderVertexAI), Type: catwalk.TypeCompletions}
	opts := getProviderOptions(wireModel("claude-opus-4-7", toggleable("high")), cfg)
	got, ok := optionFor[*messages.Options](opts)
	require.True(t, ok)
	require.True(t, got.AdaptiveThinking)
}

// Messages stored before producers were recorded name none, and Kimi rejects
// a tool-call turn sent back without its reasoning.
func TestChatCompletionsReplaysOldReasoning(t *testing.T) {
	t.Parallel()
	stored := message.Message{Role: message.Assistant, Model: "kimi-k2", Parts: []message.ContentPart{
		message.ReasoningContent{Thinking: "I should look"},
		message.ToolCall{ID: "c1", Name: "view", Input: "{}", Finished: true},
	}}
	cfg := compatProvider(catwalk.InferenceProviderMoonshot)
	model := wireModel("kimi-k2", catwalk.Reasoning{})
	body := sendWire(t, cfg, model, getProviderOptions(model, cfg), stored.ToAIMessage()...).body

	sent := body["messages"].([]any)
	last := sent[len(sent)-1].(map[string]any)
	require.Equal(t, "I should look", last["reasoning_content"])
}
