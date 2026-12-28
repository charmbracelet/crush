package agent

import (
	"cmp"
	"encoding/json/jsontext"
	"testing"

	"charm.land/catwalk/v3/pkg/catwalk"
	"charm.land/fantasy/v2"
	"charm.land/fantasy/v2/adapters/openrouter"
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

func claudeThinking(t *testing.T, model Model) map[string]any {
	t.Helper()
	cfg := config.ProviderConfig{ID: "anthropic", Type: catwalk.TypeMessages, APIKey: "k"}
	body := sendWire(t, cfg, model, getProviderOptions(model, cfg)).body
	thinking, _ := body["thinking"].(map[string]any)
	return thinking
}

// These models return empty thinking text unless a display is asked for.
func TestClaudeThinkingDisplayDefaultsToSummarized(t *testing.T) {
	t.Parallel()
	summarized := map[string]any{"type": "adaptive", "display": "summarized"}
	for _, id := range []string{
		"claude-opus-4-7",
		"claude-opus-5-5",
		"claude-sonnet-5",
		"claude-fable-5-1",
		"claude-mythos-5",
		"claude-mythos-preview",
	} {
		model := wireModel(id, toggleable("low", "high"))
		model.ModelCfg.ReasoningEffort = "high"
		require.Equal(t, summarized, claudeThinking(t, model), id)
	}

	model := wireModel("claude-opus-5-5", toggleable("high"))
	model.ModelCfg.ReasoningEffort = "high"
	model.ModelCfg.ProviderOptions = map[string]any{"thinking_display": "omitted"}
	require.Equal(t, "omitted", claudeThinking(t, model)["display"], "a configured display wins")

	model = wireModel("claude-sonnet-4-6", toggleable("high"))
	model.ModelCfg.ReasoningEffort = "high"
	require.Equal(t, map[string]any{"type": "adaptive"}, claudeThinking(t, model))
}

// A configured budget must not turn adaptive thinking into the manual kind
// on a model that rejects it.
func TestClaudeBudgetKeepsAdaptiveThinking(t *testing.T) {
	t.Parallel()
	budget := map[string]any{"thinking": map[string]any{"budget_tokens": 4000}}
	for _, id := range []string{"claude-opus-4-8", "claude-mythos-5", "anthropic.claude-opus-4-8-v1:0"} {
		model := wireModel(id, toggleable("high"))
		model.ModelCfg.ProviderOptions = budget
		require.Equal(t, map[string]any{"type": "adaptive", "display": "summarized"}, claudeThinking(t, model), id)
	}
	for _, id := range []string{"claude-sonnet-4-5", "claude-opus-4-6", "claude-opus-4-20250514"} {
		model := wireModel(id, toggleable())
		model.ModelCfg.ProviderOptions = budget
		require.Equal(t, map[string]any{"type": "enabled", "budget_tokens": float64(4000)}, claudeThinking(t, model), id)
	}
}

// sampledRequest sends a request carrying every sampling setting a model
// config can hold, as a turn does, and returns its body.
func sampledRequest(t *testing.T, cfg config.ProviderConfig, model Model) map[string]any {
	t.Helper()
	c := &coordinator{cfg: config.NewTestStore(&config.Config{Options: &config.Options{}})}
	client, err := c.buildProvider(t.Context(), cfg, model.ModelCfg, false, model.CatwalkCfg.EffectiveType(cfg.Type))
	require.NoError(t, err)
	req := &fantasy.Request{
		Model:       model.ModelCfg.Model,
		MaxTokens:   8000,
		Messages:    []fantasy.Message{fantasy.User("hi")},
		Temperature: ptr(0.5),
		TopP:        ptr(0.9),
		TopK:        ptr(40),
	}
	getProviderOptions(model, cfg).withPenalties(ptr(0.1), ptr(0.2)).apply(req)
	return sendRequest(t, client, req).body
}

func TestResponsesDropsTopK(t *testing.T) {
	t.Parallel()
	cfg := config.ProviderConfig{ID: "openai", Type: catwalk.TypeResponses, APIKey: "k"}
	for _, id := range []string{"gpt-5.5", "gpt-4.1"} {
		model := wireModel(id, catwalk.Reasoning{})
		model.ModelCfg.TopK = ptr(int64(40))
		require.NotContains(t, sampledRequest(t, cfg, model), "top_k", id)
	}
}

func TestOpenAIReasoningModelParameters(t *testing.T) {
	t.Parallel()
	sampling := []string{"temperature", "top_p", "top_k", "frequency_penalty", "presence_penalty"}

	responsesCfg := config.ProviderConfig{ID: "openai", Type: catwalk.TypeResponses, APIKey: "k"}
	body := sampledRequest(t, responsesCfg, wireModel("gpt-5.5", catwalk.Reasoning{}))
	for _, key := range sampling {
		require.NotContains(t, body, key)
	}
	require.InDelta(t, 8000, body["max_output_tokens"], 0)
	body = sampledRequest(t, responsesCfg, wireModel("gpt-4.1", catwalk.Reasoning{}))
	require.Contains(t, body, "temperature")

	for name, cfg := range map[string]config.ProviderConfig{
		"openai":            {ID: "openai", Type: catwalk.TypeCompletions, APIKey: "k"},
		"openai-compatible": compatProvider("custom"),
		"openrouter":        {ID: "openrouter", Type: catwalk.TypeCompletions, APIKey: "k"},
	} {
		for _, id := range []string{"gpt-5.5", "o3-mini"} {
			body := sampledRequest(t, cfg, wireModel(id, catwalk.Reasoning{}))
			for _, key := range sampling {
				require.NotContains(t, body, key, name+" "+id)
			}
			require.NotContains(t, body, "max_tokens", name+" "+id)
			require.InDelta(t, 8000, body["max_completion_tokens"], 0, name+" "+id)
		}

		body := sampledRequest(t, cfg, wireModel("gpt-4o", catwalk.Reasoning{}))
		require.Contains(t, body, "temperature", name)
		require.Contains(t, body, "top_p", name)
		require.InDelta(t, 8000, body["max_tokens"], 0, name)
	}

	model := wireModel("gpt-5.5", catwalk.Reasoning{})
	model.ModelCfg.ProviderOptions = map[string]any{"max_completion_tokens": false}
	body = sampledRequest(t, compatProvider("custom"), model)
	require.InDelta(t, 8000, body["max_tokens"], 0, "a configured choice wins")
	require.NotContains(t, body, "max_completion_tokens")
}

func TestGeminiBudgetKeepsThoughtSummaries(t *testing.T) {
	t.Parallel()
	cfg := config.ProviderConfig{ID: "gemini", Type: catwalk.TypeCompletions, APIKey: "k"}
	thinkingConfig := func(options map[string]any) any {
		model := wireModel("gemini-2.5-flash", catwalk.Reasoning{})
		model.ModelCfg.ProviderOptions = options
		body := sendWire(t, cfg, model, getProviderOptions(model, cfg)).body
		return body["generationConfig"].(map[string]any)["thinkingConfig"]
	}
	summaries := func(budget float64) map[string]any {
		return map[string]any{"thinkingBudget": budget, "includeThoughts": true}
	}

	require.Equal(t, summaries(2000), thinkingConfig(nil))
	require.Equal(t, summaries(-1), thinkingConfig(map[string]any{
		"thinking_config": map[string]any{"thinking_budget": -1},
	}))
	require.Equal(t, summaries(512), thinkingConfig(map[string]any{
		"thinking_config": map[string]any{"thinking_budget": 512},
	}))
	require.Equal(t, map[string]any{"thinkingBudget": float64(512)}, thinkingConfig(map[string]any{
		"thinking_config": map[string]any{"thinking_budget": 512, "include_thoughts": false},
	}))
}

// The id of a reasoning block pairs it with a tool call, so it has to come
// back from the database.
func TestOpenRouterReasoningIDSurvivesReload(t *testing.T) {
	t.Parallel()
	const id = "google/gemini-3-pro-preview"
	env := testEnv(t)
	sess, err := env.sessions.Create(t.Context(), "s")
	require.NoError(t, err)
	producer := openrouter.Producer(openrouter.FormatGemini, id)

	streamed := &message.Message{Role: message.Assistant}
	streamed.AppendReasoningContent("I should look")
	for _, reasoning := range []fantasy.Reasoning{
		{Text: "I should look", Producer: producer},
		{Encrypted: []byte("one"), ID: "call_1", Producer: producer},
		{Encrypted: []byte("two"), ID: "call_2", Producer: producer},
	} {
		storeReasoningMetadata(streamed, reasoning)
	}
	streamed.SetReasoningProducer(producer)

	created, err := env.messages.Create(t.Context(), sess.ID, message.CreateMessageParams{
		Role:  message.Assistant,
		Model: id,
		Parts: append(
			streamed.Parts,
			message.ToolCall{ID: "call_1", Name: "view", Input: "{}", Finished: true},
			message.ToolCall{ID: "call_2", Name: "view", Input: "{}", Finished: true},
		),
	})
	require.NoError(t, err)
	stored, err := env.messages.Get(t.Context(), created.ID)
	require.NoError(t, err)

	cfg := config.ProviderConfig{ID: "openrouter", Type: catwalk.TypeCompletions, APIKey: "k"}
	model := wireModel(id, catwalk.Reasoning{})
	body := sendWire(t, cfg, model, getProviderOptions(model, cfg), stored.ToAIMessage()...).body
	sent := body["messages"].([]any)
	details := sent[len(sent)-1].(map[string]any)["reasoning_details"].([]any)
	ids := map[any]any{}
	for _, d := range details {
		detail := d.(map[string]any)
		if detail["type"] == "reasoning.encrypted" {
			ids[detail["data"]] = detail["id"]
		}
	}
	require.Equal(t, map[any]any{"one": "call_1", "two": "call_2"}, ids)
}

// Rows from before the migration name no producer, so OpenRouter can only
// take their reasoning back as text.
func TestOpenRouterReplaysOldReasoning(t *testing.T) {
	t.Parallel()
	cfg := config.ProviderConfig{ID: "openrouter", Type: catwalk.TypeCompletions, APIKey: "k"}
	for id, reasoning := range map[string]message.ReasoningContent{
		"moonshotai/kimi-k2":          {Thinking: "I should look"},
		"anthropic/claude-sonnet-4.5": {Thinking: "I should look", Signature: "sig"},
	} {
		stored := message.Message{Role: message.Assistant, Model: id, Parts: []message.ContentPart{
			reasoning,
			message.ToolCall{ID: "c1", Name: "view", Input: "{}", Finished: true},
		}}
		model := wireModel(id, catwalk.Reasoning{})
		body := sendWire(t, cfg, model, getProviderOptions(model, cfg), stored.ToAIMessage()...).body
		sent := body["messages"].([]any)
		require.Equal(t, "I should look", sent[len(sent)-1].(map[string]any)["reasoning_content"], id)
	}
}

// A model with effort levels stays on adaptive thinking at its chosen or
// default level, whatever budget is configured.
func TestClaudeEffortWinsOverBudget(t *testing.T) {
	t.Parallel()
	cfg := config.ProviderConfig{ID: "anthropic", Type: catwalk.TypeMessages, APIKey: "k"}
	for _, id := range []string{"claude-opus-5-5", "claude-sonnet-4-6", "claude-opus-4-8"} {
		for _, selected := range []string{"", "high"} {
			model := wireModel(id, toggleable("low", "high"))
			model.ModelCfg.ReasoningEffort = selected
			model.ModelCfg.ProviderOptions = map[string]any{"thinking": map[string]any{"budget_tokens": 4000}}
			body := sendWire(t, cfg, model, getProviderOptions(model, cfg)).body

			thinking := body["thinking"].(map[string]any)
			require.Equal(t, "adaptive", thinking["type"], id)
			require.NotContains(t, thinking, "budget_tokens", id)
			require.Equal(t, map[string]any{"effort": cmp.Or(selected, "low")}, body["output_config"], id)
		}
	}
}

// Some models only need a display asked for and still take a manual budget.
func TestClaudeManualBudgetKeepsDisplay(t *testing.T) {
	t.Parallel()
	for _, id := range []string{"claude-opus-5-5", "claude-sonnet-5", "claude-fable-5-1"} {
		model := wireModel(id, toggleable())
		model.ModelCfg.ProviderOptions = map[string]any{"thinking": map[string]any{"budget_tokens": 4000}}
		require.Equal(t, map[string]any{
			"type": "enabled", "budget_tokens": float64(4000), "display": "summarized",
		}, claudeThinking(t, model), id)

		model = wireModel(id, toggleable())
		model.ModelCfg.ProviderOptions = map[string]any{"thinking": map[string]any{"type": "adaptive"}}
		require.Equal(t, map[string]any{"type": "adaptive", "display": "summarized"}, claudeThinking(t, model), id)
	}
}

func TestVercelReplaysOldReasoning(t *testing.T) {
	t.Parallel()
	const id = "moonshotai/kimi-k2"
	stored := message.Message{Role: message.Assistant, Model: id, Parts: []message.ContentPart{
		message.ReasoningContent{Thinking: "I should look"},
		message.ToolCall{ID: "c1", Name: "view", Input: "{}", Finished: true},
	}}
	cfg := config.ProviderConfig{ID: string(catwalk.InferenceProviderVercel), Type: catwalk.TypeCompletions, APIKey: "k"}
	model := wireModel(id, catwalk.Reasoning{})
	body := sendWire(t, cfg, model, getProviderOptions(model, cfg), stored.ToAIMessage()...).body

	sent := body["messages"].([]any)
	require.Equal(t, "I should look", sent[len(sent)-1].(map[string]any)["reasoning_content"])
}

// Gemini 2.5 Pro answers 400 to a budget under 128, such as the 0 that turns
// thinking off elsewhere.
func TestGeminiProBudgetHasAFloor(t *testing.T) {
	t.Parallel()
	cfg := config.ProviderConfig{ID: "gemini", Type: catwalk.TypeCompletions, APIKey: "k"}
	for _, tc := range []struct {
		id           string
		budget, want int
	}{
		{"gemini-2.5-pro", 0, 128},
		{"gemini-2.5-pro-preview-06-05", 64, 128},
		{"gemini-2.5-pro", 512, 512},
		{"gemini-2.5-pro", -1, -1},
		{"gemini-2.5-flash", 0, 0},
	} {
		model := wireModel(tc.id, catwalk.Reasoning{})
		model.ModelCfg.ProviderOptions = map[string]any{
			"thinking_config": map[string]any{"thinking_budget": tc.budget},
		}
		body := sendWire(t, cfg, model, getProviderOptions(model, cfg)).body
		thinking := body["generationConfig"].(map[string]any)["thinkingConfig"].(map[string]any)
		require.InDelta(t, tc.want, thinking["thinkingBudget"], 0, "%s budget %d", tc.id, tc.budget)
	}
}
