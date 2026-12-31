package agent

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"charm.land/catwalk/v3/pkg/catwalk"
	"charm.land/fantasy"
	"charm.land/fantasy/providers/anthropic"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/stretchr/testify/require"
)

// warmedAt runs tools after a request that took reply, and returns when each
// warm went out, counted from the start of the request.
func warmedAt(t *testing.T, every, reply time.Duration, fail error, run func(tool func(time.Duration))) []time.Duration {
	t.Helper()
	model := &fakeCacheWarmModel{err: fail}
	warmer := newCacheWarmer(Model{Model: model}, []fantasy.Message{fantasy.NewUserMessage("hello")}, nil, nil, nil, every)
	start := time.Now()
	warmer.requestStarted()
	time.Sleep(reply)
	run(func(d time.Duration) {
		tool := wrapToolsWithCacheWarmer([]fantasy.AgentTool{&sleepTool{delay: d}}, warmer)[0]
		_, err := tool.Run(t.Context(), fantasy.ToolCall{Name: "sleep"})
		require.NoError(t, err)
	})
	synctest.Wait()
	var at []time.Duration
	for _, sent := range model.sent() {
		at = append(at, sent.Sub(start))
	}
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
		// The warm outlives its tool and the step after it.
		warms := &fakeCacheWarmModel{takes: 3 * time.Minute, usage: fantasy.Usage{CacheReadTokens: 1_000_000, OutputTokens: 16}}
		var attempts []time.Time
		model := &warmedModel{fakeCacheWarmModel: warms, stream: func() (fantasy.StreamResponse, error) {
			attempts = append(attempts, time.Now())
			switch len(attempts) {
			case 1:
				time.Sleep(30 * time.Second)
				return nil, &fantasy.ProviderError{StatusCode: 529, Message: "overloaded"}
			case 2:
				time.Sleep(70 * time.Second)
				return func(yield func(fantasy.StreamPart) bool) {
					if yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeToolCall, ID: "call-1", ToolCallName: "sleep", ToolCallInput: "{}"}) {
						yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonToolCalls})
					}
				}, nil
			}
			return (&finishStreamModel{}).Stream(t.Context(), fantasy.Call{})
		}}
		agent := testSessionAgent(env, model, &finishStreamModel{}, "test", &sleepTool{delay: 5 * time.Minute}).(*sessionAgent)
		agent.cfg.Config().Options.CacheWarming = true
		large := agent.Model()
		large.CatwalkCfg.Pricing = catwalk.Pricing{CacheHit: 0.5, Output: 25}
		session, err := env.sessions.Create(t.Context(), "warm")
		require.NoError(t, err)

		_, err = agent.Run(t.Context(), SessionAgentCall{SessionID: session.ID, Prompt: "hi", MaxOutputTokens: 1000, Model: large})
		require.NoError(t, err)
		require.Len(t, attempts, 3)
		saved, err := env.sessions.Get(t.Context(), session.ID)
		require.NoError(t, err)
		require.InDelta(t, usageCost(large.CatwalkCfg.Pricing, warms.usage), saved.Cost, 1e-9, "the warm is paid for")
		require.Positive(t, saved.Cost)
		require.Less(t, saved.PromptTokens, int64(1000), "a warm is not part of the conversation")
		sent := warms.sent()
		require.Len(t, sent, 1)
		require.Equal(t, 4*time.Minute, sent[0].Sub(attempts[1]))
	})
}

type warmedModel struct {
	*fakeCacheWarmModel
	stream func() (fantasy.StreamResponse, error)
}

func (m *warmedModel) Stream(context.Context, fantasy.Call) (fantasy.StreamResponse, error) {
	return m.stream()
}

func TestNewCacheWarmerWarmsEveryProvider(t *testing.T) {
	model := Model{Model: &fakeCacheWarmModel{}}
	messages := []fantasy.Message{fantasy.NewUserMessage("hello")}

	for _, provider := range []string{"anthropic", "bedrock", "bedrock-europe", "vercel", "openai", "gemini", "openrouter"} {
		model.ModelCfg.Provider = provider
		require.NotNil(t, newCacheWarmer(model, messages, nil, nil, nil, time.Minute), provider)
	}
	require.Nil(t, newCacheWarmer(model, nil, nil, nil, nil, time.Minute))
	require.Nil(t, newCacheWarmer(model, messages, nil, nil, nil, 0), "off by default")
}

func thinkingOpts(budget int64) fantasy.ProviderOptions {
	return fantasy.ProviderOptions{
		anthropic.Name: &anthropic.ProviderOptions{
			Thinking: &anthropic.ThinkingProviderOption{BudgetTokens: budget},
		},
	}
}

func TestNewCacheWarmerThinkingBelowThresholdSkips(t *testing.T) {
	model := Model{
		Model:    &fakeCacheWarmModel{},
		ModelCfg: config.SelectedModel{Provider: "bedrock", Think: true},
	}
	messages := []fantasy.Message{fantasy.NewUserMessage("hello")}

	require.Nil(t, newCacheWarmer(model, messages, nil, thinkingOpts(2000), nil, time.Minute))
}

func TestNewCacheWarmerThinkingAboveThresholdWarmsWithSameBudget(t *testing.T) {
	fake := &fakeCacheWarmModel{}
	model := Model{
		Model:    fake,
		ModelCfg: config.SelectedModel{Provider: "anthropic", Think: true},
	}
	const budget = int64(2000)
	// ~4 chars/token: comfortably above 5x(budget+1) tokens.
	big := strings.Repeat("x", int(cacheWarmThinkingBreakEven*(budget+1)*4)+1000)
	messages := []fantasy.Message{fantasy.NewUserMessage(big)}
	opts := thinkingOpts(budget)

	warmer := newCacheWarmer(model, messages, nil, opts, nil, time.Minute)
	require.NotNil(t, warmer)
	warmer.warm(t.Context())

	call := fake.lastCall.Load()
	require.NotNil(t, call)
	require.Nil(t, call.Temperature)
	require.NotNil(t, call.MaxOutputTokens)
	require.Equal(t, budget+1, *call.MaxOutputTokens)
	got, ok := call.ProviderOptions[anthropic.Name].(*anthropic.ProviderOptions)
	require.True(t, ok)
	require.Equal(t, budget, got.Thinking.BudgetTokens)
	require.Len(t, call.Prompt, 1)
}

func TestNewCacheWarmerAdaptiveUsesMinimalTokens(t *testing.T) {
	fake := &fakeCacheWarmModel{}
	model := Model{
		Model:    fake,
		ModelCfg: config.SelectedModel{Provider: "bedrock-europe"},
	}
	effort := anthropic.Effort("high")
	opts := fantasy.ProviderOptions{anthropic.Name: &anthropic.ProviderOptions{Effort: &effort}}

	warmer := newCacheWarmer(model, []fantasy.Message{fantasy.NewUserMessage("hello")}, nil, opts, nil, time.Minute)
	require.NotNil(t, warmer)
	warmer.warm(t.Context())

	call := fake.lastCall.Load()
	require.NotNil(t, call)
	require.Equal(t, cacheWarmMaxOutputTokens, *call.MaxOutputTokens)
	require.Equal(t, opts, call.ProviderOptions)
}

func TestCacheWarmerSendsSameToolsAsStep(t *testing.T) {
	model := &fakeCacheWarmModel{}
	cacheOpts := fantasy.ProviderOptions{"anthropic": nil}
	tool := &sleepTool{delay: time.Millisecond}
	tool.SetProviderOptions(cacheOpts)
	warmer := newCacheWarmer(Model{Model: model}, []fantasy.Message{fantasy.NewUserMessage("hello")}, []fantasy.AgentTool{tool}, nil, nil, time.Minute)

	warmer.warm(t.Context())

	call := model.lastCall.Load()
	require.NotNil(t, call)
	require.Len(t, call.Tools, 1)
	fn, ok := call.Tools[0].(fantasy.FunctionTool)
	require.True(t, ok)
	require.Equal(t, "sleep", fn.Name)
	require.Equal(t, cacheOpts, fn.ProviderOptions)
}

type fakeCacheWarmModel struct {
	err      error
	takes    time.Duration
	usage    fantasy.Usage
	lastCall atomic.Pointer[fantasy.Call]
	mu       sync.Mutex
	times    []time.Time
}

func (m *fakeCacheWarmModel) sent() []time.Time {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.times
}

func (m *fakeCacheWarmModel) Generate(_ context.Context, call fantasy.Call) (*fantasy.Response, error) {
	m.mu.Lock()
	m.times = append(m.times, time.Now())
	m.mu.Unlock()
	m.lastCall.Store(&call)
	time.Sleep(m.takes)
	return &fantasy.Response{Usage: m.usage}, m.err
}

func (m *fakeCacheWarmModel) Stream(context.Context, fantasy.Call) (fantasy.StreamResponse, error) {
	return func(func(fantasy.StreamPart) bool) {}, nil
}

func (m *fakeCacheWarmModel) GenerateObject(context.Context, fantasy.ObjectCall) (*fantasy.ObjectResponse, error) {
	return &fantasy.ObjectResponse{}, nil
}

func (m *fakeCacheWarmModel) StreamObject(context.Context, fantasy.ObjectCall) (fantasy.ObjectStreamResponse, error) {
	return func(func(fantasy.ObjectStreamPart) bool) {}, nil
}

func (m *fakeCacheWarmModel) Provider() string {
	return "anthropic"
}

func (m *fakeCacheWarmModel) Model() string {
	return "test-model"
}

type sleepTool struct {
	delay time.Duration
	opts  fantasy.ProviderOptions
}

func (t *sleepTool) Info() fantasy.ToolInfo {
	return fantasy.ToolInfo{Name: "sleep"}
}

func (t *sleepTool) Run(ctx context.Context, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
	select {
	case <-ctx.Done():
		return fantasy.ToolResponse{}, ctx.Err()
	case <-time.After(t.delay):
		return fantasy.NewTextResponse("ok"), nil
	}
}

func (t *sleepTool) ProviderOptions() fantasy.ProviderOptions {
	return t.opts
}

func (t *sleepTool) SetProviderOptions(opts fantasy.ProviderOptions) {
	t.opts = opts
}

func TestCacheWarmerSendsSessionHeaders(t *testing.T) {
	fake := &fakeCacheWarmModel{}
	headers := sessionHeaders("session-1", "")
	warmer := newCacheWarmer(Model{Model: fake}, []fantasy.Message{fantasy.NewUserMessage("hello")}, nil, nil, headers, time.Minute)
	require.NotNil(t, warmer)
	warmer.warm(t.Context())

	call := fake.lastCall.Load()
	require.NotNil(t, call)
	require.Equal(t, headers, call.Headers)
}
