package agent

import (
	"context"
	"strings"
	"testing"
	"time"

	"charm.land/fantasy/v2"
	fantasyagent "charm.land/fantasy/v2/agent"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/stretchr/testify/require"
)

// sleepTool runs for its delay, mirroring a long-running tool.
type sleepTool struct{ delay time.Duration }

func (t *sleepTool) run(ctx context.Context, _ fantasy.ToolCall) (fantasyagent.Result, error) {
	select {
	case <-ctx.Done():
		return fantasyagent.Result{}, ctx.Err()
	case <-time.After(t.delay):
		return fantasyagent.Text("ok"), nil
	}
}

func cacheWarmTestTool(delay time.Duration, warmer *cacheWarmer) fantasyagent.Tool {
	return wrapToolsWithCacheWarmer(
		[]fantasyagent.Tool{{Name: "sleep", Run: (&sleepTool{delay: delay}).run}},
		warmer,
	)[0]
}

func TestCacheWarmingToolWarmsLongRunningTool(t *testing.T) {
	model := textModel("ok")
	warmer := &cacheWarmer{
		model:     model,
		messages:  []fantasy.Message{fantasy.User("hello")},
		warmEvery: 10 * time.Millisecond,
	}
	tool := cacheWarmTestTool(35*time.Millisecond, warmer)

	_, err := tool.Run(t.Context(), fantasy.ToolCall{Name: "sleep"})

	require.NoError(t, err)
	require.Eventually(t, func() bool {
		return len(model.Requests()) > 0
	}, time.Second, time.Millisecond)
}

func TestCacheWarmingToolSkipsShortRunningTool(t *testing.T) {
	model := textModel("ok")
	warmer := &cacheWarmer{
		model:     model,
		messages:  []fantasy.Message{fantasy.User("hello")},
		warmEvery: 50 * time.Millisecond,
	}
	tool := cacheWarmTestTool(time.Millisecond, warmer)

	_, err := tool.Run(t.Context(), fantasy.ToolCall{Name: "sleep"})

	require.NoError(t, err)
	time.Sleep(75 * time.Millisecond)
	require.Empty(t, model.Requests())
}

func TestNewCacheWarmerWarmsEveryProvider(t *testing.T) {
	model := Model{Model: textModel("ok")}
	messages := []fantasy.Message{fantasy.User("hello")}

	for _, provider := range []string{"anthropic", "bedrock", "bedrock-europe", "vercel", "openai", "gemini", "openrouter"} {
		model.ModelCfg.Provider = provider
		require.NotNil(t, newCacheWarmer(model, "", "", messages, nil, ProviderOptions{}, nil, time.Minute), provider)
	}
	require.Nil(t, newCacheWarmer(model, "", "", nil, nil, ProviderOptions{}, nil, time.Minute))
	require.Nil(t, newCacheWarmer(model, "", "", messages, nil, ProviderOptions{}, nil, 0), "off by default")
}

func thinkingOpts(budget int) ProviderOptions {
	return ProviderOptions{Reasoning: &fantasy.ReasoningConfig{Budget: budget}}
}

func TestNewCacheWarmerThinkingBelowThresholdSkips(t *testing.T) {
	model := Model{
		Model:    textModel("ok"),
		ModelCfg: config.SelectedModel{Provider: "bedrock", Think: true},
	}
	messages := []fantasy.Message{fantasy.User("hello")}

	require.Nil(t, newCacheWarmer(model, "", "", messages, nil, thinkingOpts(2000), nil, time.Minute))
}

func TestNewCacheWarmerThinkingAboveThresholdWarmsWithSameBudget(t *testing.T) {
	inner := textModel("ok")
	model := Model{
		Model:    inner,
		ModelCfg: config.SelectedModel{Provider: "anthropic", Think: true},
	}
	const budget = 2000
	// ~4 chars/token: comfortably above 5x(budget+1) tokens.
	big := strings.Repeat("x", int(cacheWarmThinkingBreakEven*(budget+1)*cacheWarmCharsPerToken)+1000)
	messages := []fantasy.Message{fantasy.User(big)}
	opts := thinkingOpts(budget)

	warmer := newCacheWarmer(model, "", "", messages, nil, opts, nil, time.Minute)
	require.NotNil(t, warmer)
	require.True(t, warmer.warm(t.Context()))

	reqs := inner.Requests()
	require.Len(t, reqs, 1)
	req := &reqs[0]
	require.Nil(t, req.Temperature)
	require.Equal(t, budget+1, req.MaxTokens)
	require.NotNil(t, req.Reasoning)
	require.Equal(t, budget, req.Reasoning.Budget)
	require.Len(t, req.Messages, 1)
}

func TestNewCacheWarmerAdaptiveUsesMinimalTokens(t *testing.T) {
	inner := textModel("ok")
	model := Model{
		Model:    inner,
		ModelCfg: config.SelectedModel{Provider: "bedrock-europe"},
	}
	opts := ProviderOptions{Reasoning: &fantasy.ReasoningConfig{Effort: fantasy.EffortHigh}}

	warmer := newCacheWarmer(model, "", "", []fantasy.Message{fantasy.User("hello")}, nil, opts, nil, time.Minute)
	require.NotNil(t, warmer)
	require.True(t, warmer.warm(t.Context()))

	reqs := inner.Requests()
	require.Len(t, reqs, 1)
	req := &reqs[0]
	require.Equal(t, int(cacheWarmMaxOutputTokens), req.MaxTokens)
	require.Equal(t, opts.Reasoning, req.Reasoning)
}

func TestCacheWarmerCapsWarmsPerRun(t *testing.T) {
	model := textModel("ok")
	warmer := &cacheWarmer{
		model:     model,
		messages:  []fantasy.Message{fantasy.User("hello")},
		warmEvery: 5 * time.Millisecond,
		maxPerRun: 2,
	}
	tool := cacheWarmTestTool(100*time.Millisecond, warmer)

	_, err := tool.Run(t.Context(), fantasy.ToolCall{Name: "sleep"})

	require.NoError(t, err)
	require.Len(t, model.Requests(), 2)
}

func TestCacheWarmerOmitsTemperature(t *testing.T) {
	model := textModel("ok")
	warmer := &cacheWarmer{
		model:     model,
		messages:  []fantasy.Message{fantasy.User("hello")},
		warmEvery: time.Millisecond,
	}

	warmer.warm(t.Context())

	reqs := model.Requests()
	require.Len(t, reqs, 1)
	require.Nil(t, reqs[0].Temperature)
	require.Equal(t, int(cacheWarmMaxOutputTokens), reqs[0].MaxTokens)
}

func TestCacheWarmerSendsSameToolsAsStep(t *testing.T) {
	model := textModel("ok")
	spec := fantasyagent.Tool{Name: "sleep", Run: (&sleepTool{}).run}.Spec()
	warmer := &cacheWarmer{
		model:     model,
		messages:  []fantasy.Message{fantasy.User("hello")},
		tools:     []fantasy.ToolSpec{spec},
		warmEvery: time.Millisecond,
	}

	warmer.warm(t.Context())

	reqs := model.Requests()
	require.Len(t, reqs, 1)
	require.Len(t, reqs[0].Tools, 1)
	require.Equal(t, "sleep", reqs[0].Tools[0].Name)
}

func TestCacheWarmerSendsSessionHeaders(t *testing.T) {
	inner := textModel("ok")
	headers := sessionHeaders("session-1", "")
	warmer := newCacheWarmer(Model{Model: inner}, "", "", []fantasy.Message{fantasy.User("hello")}, nil, ProviderOptions{}, headers, time.Minute)
	require.NotNil(t, warmer)
	require.True(t, warmer.warm(t.Context()))

	reqs := inner.Requests()
	require.Len(t, reqs, 1)
	for k, v := range headers {
		require.Equal(t, v, reqs[0].Header.Get(k), "header %s", k)
	}
}
