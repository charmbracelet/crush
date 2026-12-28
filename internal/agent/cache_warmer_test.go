package agent

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"charm.land/catwalk/v3/pkg/catwalk"
	"charm.land/fantasy/v2"
	fantasyagent "charm.land/fantasy/v2/agent"
	"charm.land/fantasy/v2/api/messages"
	"charm.land/fantasy/v2/fantasytest"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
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

// warmedAt runs tools after a request that took reply, and returns when each
// warm went out, counted from the start of the request.
func warmedAt(t *testing.T, every, reply time.Duration, fail error, run func(tool func(time.Duration))) []time.Duration {
	t.Helper()
	var mu sync.Mutex
	var at []time.Duration
	start := time.Now()
	model := &fantasytest.Fake{Reply: func(context.Context, int, *fantasy.Request) fantasytest.Turn {
		mu.Lock()
		defer mu.Unlock()
		at = append(at, time.Since(start))
		turn := textTurn("ok")
		turn.Err = fail
		return turn
	}}
	warmer := newCacheWarmer(Model{Model: model}, "", "", []fantasy.Message{fantasy.User("hello")}, nil, ProviderOptions{}, nil, every)
	warmer.requestStarted()
	time.Sleep(reply)
	run(func(d time.Duration) {
		tool := wrapToolsWithCacheWarmer([]fantasyagent.Tool{{Name: "sleep", Run: (&sleepTool{delay: d}).run}}, warmer)[0]
		_, err := tool.Run(t.Context(), fantasy.ToolCall{Name: "sleep"})
		require.NoError(t, err)
	})
	synctest.Wait()
	mu.Lock()
	defer mu.Unlock()
	return at
}

func TestCacheWarmerTiming(t *testing.T) {
	t.Parallel()
	const every = 4 * time.Minute
	one := func(d time.Duration) func(func(time.Duration)) {
		return func(tool func(time.Duration)) { tool(d) }
	}
	for name, tc := range map[string]struct {
		every, reply time.Duration
		fail         error
		run          func(func(time.Duration))
		want         []time.Duration
	}{
		"counts a long reply":             {every: every, reply: 70 * time.Second, run: one(5 * time.Minute), want: []time.Duration{4 * time.Minute}},
		"a reply past the interval":       {every: every, reply: 270 * time.Second, run: one(time.Minute), want: []time.Duration{275 * time.Second}},
		"a quick tool after a long reply": {every: every, reply: 270 * time.Second, run: one(time.Second)},
		"a reply past the lifetime":       {every: every, reply: 6 * time.Minute, run: one(10 * time.Minute)},
		"a short tool":                    {every: every, reply: time.Minute, run: one(time.Minute)},
		"a hung tool":                     {every: every, run: one(time.Hour), want: []time.Duration{4 * time.Minute, 8 * time.Minute, 12 * time.Minute}},
		"stops after a failure":           {every: every, fail: errors.New("overloaded"), run: one(time.Hour), want: []time.Duration{4 * time.Minute}},
		"an hour-long cache":              {every: 50 * time.Minute, reply: 10 * time.Minute, run: one(time.Hour), want: []time.Duration{50 * time.Minute}},
		"tools that run after another":    {every: every, run: func(tool func(time.Duration)) { tool(3 * time.Minute); tool(3 * time.Minute) }, want: []time.Duration{4 * time.Minute}},
		"tools that run together": {every: every, run: func(tool func(time.Duration)) {
			var wg sync.WaitGroup
			for range 3 {
				wg.Go(func() { tool(9 * time.Minute) })
			}
			wg.Wait()
		}, want: []time.Duration{4 * time.Minute, 8 * time.Minute}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				require.Equal(t, tc.want, warmedAt(t, tc.every, tc.reply, tc.fail, tc.run))
			})
		})
	}
}

func TestCacheTimes(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		model                  string
		every, want, wantLives time.Duration
	}{
		{"claude-opus-5-6", 270 * time.Second, 270 * time.Second, 5 * time.Minute},
		{"claude-opus-5-6", 5 * time.Minute, 4 * time.Minute, 5 * time.Minute},
		{"us.anthropic.claude-opus-5-6-v1:0", 50 * time.Minute, 4 * time.Minute, 5 * time.Minute},
		{"gpt-5", 50 * time.Minute, 50 * time.Minute, time.Hour},
		{"gpt-5", 2 * time.Hour, 2 * time.Hour, 121 * time.Minute},
	} {
		every, lives := cacheTimes(Model{ModelCfg: config.SelectedModel{Model: tc.model}}, tc.every)
		require.Equal(t, tc.want, every, "%s every %s", tc.model, tc.every)
		require.Equal(t, tc.wantLives, lives, "%s every %s", tc.model, tc.every)
	}
}

// The clock starts with the attempt that got the reply, not a failed one.
func TestTurnWarmsTheCacheFromItsLastAttempt(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		env := testEnv(t)
		var mu sync.Mutex
		var sent []time.Time
		warmUsage := fantasy.Usage{InputTokens: 1_000_000, CacheReadTokens: 1_000_000, OutputTokens: 16}
		model := &fantasytest.Fake{Reply: func(_ context.Context, n int, _ *fantasy.Request) fantasytest.Turn {
			mu.Lock()
			sent = append(sent, time.Now())
			mu.Unlock()
			switch n {
			case 0:
				time.Sleep(30 * time.Second)
				return fantasytest.Turn{Err: &fantasy.Error{Kind: fantasy.ErrOverloaded, RetryAfter: time.Millisecond}}
			case 1:
				time.Sleep(70 * time.Second)
				return toolCallTurn("sleep", "{}")
			case 2:
				// The warm outlives its tool and the step after it.
				time.Sleep(3 * time.Minute)
				return fantasytest.Turn{Parts: textTurn("ok").Parts, Usage: warmUsage}
			}
			return textTurn("done")
		}}
		sleep := fantasyagent.Tool{Name: "sleep", Run: (&sleepTool{delay: 5 * time.Minute}).run}
		sa := testSessionAgent(env, model, textModel("title"), "test", sleep).(*sessionAgent)
		sa.cfg.Config().Options.CacheWarming = true
		large := sa.Model()
		large.CatwalkCfg.Pricing = catwalk.Pricing{CacheHit: 0.5, Output: 25}
		sess, err := env.sessions.Create(t.Context(), "warm")
		require.NoError(t, err)

		_, err = sa.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, Prompt: "hi", Model: large})
		require.NoError(t, err)
		require.Len(t, sent, 4, "failed attempt, step, warm, step")
		require.Equal(t, 4*time.Minute, sent[2].Sub(sent[1]))
		saved, err := env.sessions.Get(t.Context(), sess.ID)
		require.NoError(t, err)
		require.GreaterOrEqual(t, saved.Cost, usageCost(large.CatwalkCfg.Pricing, warmUsage), "the warm is paid for")
		require.Less(t, saved.PromptTokens, int64(10_000), "a warm is not part of the conversation")
	})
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
	big := strings.Repeat("x", int(cacheWarmThinkingBreakEven*(budget+1)*4)+1000)
	messages := []fantasy.Message{fantasy.User(big)}
	opts := thinkingOpts(budget)

	warmer := newCacheWarmer(model, "", "", messages, nil, opts, nil, time.Minute)
	require.NotNil(t, warmer)
	warmer.warm(t.Context())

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
	warmer.warm(t.Context())

	reqs := inner.Requests()
	require.Len(t, reqs, 1)
	req := &reqs[0]
	require.Equal(t, cacheWarmMaxOutputTokens, req.MaxTokens)
	require.Equal(t, opts.Reasoning, req.Reasoning)
}

// A warm only helps when the prefix it sends is the one the step sent, down
// to the cache breakpoints, so this compares the two on the wire.
func TestCacheWarmerSendsSamePrefixAsStep(t *testing.T) {
	t.Setenv("CRUSH_DISABLE_ANTHROPIC_CACHE", "")
	synctest.Test(t, testCacheWarmerSendsSamePrefixAsStep)
}

func testCacheWarmerSendsSamePrefixAsStep(t *testing.T) {
	env := testEnv(t)
	warmed := make(chan struct{})
	model := &fantasytest.Fake{Reply: func(_ context.Context, n int, _ *fantasy.Request) fantasytest.Turn {
		switch n {
		case 0:
			return toolCallTurn("wait", "{}")
		case 1:
			close(warmed)
		}
		return textTurn("done")
	}}
	wait := fantasyagent.NewTool("wait", "Waits for the warm request.", func(ctx context.Context, _ struct{}) (string, error) {
		select {
		case <-warmed:
			return "ok", nil
		case <-time.After(10 * time.Second):
			return "", errors.New("no warm request was sent")
		}
	})
	sa := testSessionAgent(env, model, textModel("title"), "the system prompt", textTool("first", "a"), wait).(*sessionAgent)
	sa.cfg = config.NewTestStore(&config.Config{
		Options:   &config.Options{CacheWarming: true, CacheWarmingInterval: ptr(1)},
		Providers: csync.NewMap[string, config.ProviderConfig](),
	})
	sess, err := env.sessions.Create(t.Context(), "s")
	require.NoError(t, err)
	large := sa.Model()
	large.SystemPromptPrefix = "the prefix"
	_, err = sa.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, Prompt: "go", Model: large})
	require.NoError(t, err)

	reqs := model.Requests()
	require.Len(t, reqs, 3, "step, warm, step")
	step, err := messages.NewRequest(&reqs[0], nil)
	require.NoError(t, err)
	warm, err := messages.NewRequest(&reqs[1], nil)
	require.NoError(t, err)
	require.Equal(t, step.System, warm.System)
	require.Equal(t, step.Tools, warm.Tools)
	require.Equal(t, step.Messages, warm.Messages)

	require.Len(t, step.System, 2)
	require.Nil(t, step.System[0].CacheControl)
	require.NotNil(t, step.System[1].CacheControl, "the system prompt ends a cached prefix")
	require.Len(t, step.Tools, 2)
	require.Nil(t, step.Tools[0].CacheControl)
	require.NotNil(t, step.Tools[1].CacheControl)
}

func TestCacheHintsCanBeTurnedOff(t *testing.T) {
	t.Setenv("CRUSH_DISABLE_ANTHROPIC_CACHE", "1")
	env := testEnv(t)
	model := textModel("done")
	sa := testSessionAgent(env, model, textModel("title"), "the system prompt")
	sess, err := env.sessions.Create(t.Context(), "s")
	require.NoError(t, err)
	_, err = sa.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, Prompt: "go"})
	require.NoError(t, err)
	require.Len(t, model.Requests()[0].System, 1)
	require.Nil(t, model.Requests()[0].System[0].Cache)
}

// The system prompt is part of the cached prefix, and often most of it.
func TestNewCacheWarmerCountsSystemPrompt(t *testing.T) {
	t.Parallel()
	const budget = 2000
	system := strings.Repeat("x", cacheWarmThinkingBreakEven*(budget+1)*4)
	hello := []fantasy.Message{fantasy.User("hello")}
	require.NotNil(t, newCacheWarmer(Model{Model: textModel("ok")}, system, "", hello, nil, thinkingOpts(budget), nil, time.Minute))
}

func TestCacheWarmerSendsSessionHeaders(t *testing.T) {
	inner := textModel("ok")
	headers := sessionHeaders("session-1", "")
	warmer := newCacheWarmer(Model{Model: inner}, "", "", []fantasy.Message{fantasy.User("hello")}, nil, ProviderOptions{}, headers, time.Minute)
	require.NotNil(t, warmer)
	warmer.warm(t.Context())

	reqs := inner.Requests()
	require.Len(t, reqs, 1)
	for k, v := range headers {
		require.Equal(t, v, reqs[0].Header.Get(k), "header %s", k)
	}
}
