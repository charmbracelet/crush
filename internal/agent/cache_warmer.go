package agent

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"sync"
	"time"

	"charm.land/fantasy"
	"charm.land/fantasy/providers/anthropic"
	"charm.land/fantasy/schema"

	"github.com/charmbracelet/crush/internal/compaction"
	"github.com/charmbracelet/crush/internal/config"
)

const (
	// cacheWarmMaxOutputTokens is the smallest output cap every provider
	// accepts; the OpenAI Responses API rejects anything below 16.
	cacheWarmMaxOutputTokens = int64(16)

	// cacheWarmMaxPerStep keeps a hung tool from paying for warms forever.
	cacheWarmMaxPerStep = 3

	// cacheWarmGrace is how long a tool runs before it may send a warm. The
	// request after a quick one refreshes the cache by itself.
	cacheWarmGrace = 5 * time.Second

	// cacheWarmThinkingBreakEven is how many times its max_tokens T the
	// prefix P must be for a manual-thinking warm to pay off: it costs up to
	// 5T plus a 0.1P read, against a 1.25P rewrite.
	cacheWarmThinkingBreakEven = 5

	// Providers keep an unused prefix for one of these.
	shortCacheLifetime = 5 * time.Minute
	longCacheLifetime  = time.Hour
)

// cacheWarmer keeps one step's cached prompt alive while its tools run. They
// share one clock, which starts with the model request.
type cacheWarmer struct {
	model   Model
	request fantasy.Call
	every   time.Duration
	// lifetime is how long the provider keeps an unused cache.
	lifetime time.Duration

	// running holds until no warm is in flight, and paid takes each reply.
	running *sync.WaitGroup
	paid    func(*fantasy.Response)

	mu       sync.Mutex
	lastUsed time.Time
	left     int
}

// newCacheWarmer returns nil when every is zero, which means cache warming is
// off, or when a warm would cost more than it saves.
func newCacheWarmer(model Model, messages []fantasy.Message, tools []fantasy.AgentTool, providerOptions fantasy.ProviderOptions, headers map[string]string, every time.Duration) *cacheWarmer {
	if every <= 0 || len(messages) == 0 {
		return nil
	}
	warmTools := cacheWarmTools(tools)

	// Manual thinking needs max_tokens above its budget, and the budget is
	// part of the cached prefix, so it cannot be lowered for the warm.
	maxOutputTokens := cacheWarmMaxOutputTokens
	if budget := thinkingBudget(providerOptions); budget > 0 {
		maxOutputTokens = budget + 1
		if estimatePromptTokens(messages, warmTools) < cacheWarmThinkingBreakEven*maxOutputTokens {
			return nil
		}
	}
	every, lifetime := cacheTimes(model, every)
	return &cacheWarmer{
		model: model,
		// The prefix must match the real request byte for byte. Temperature
		// is left out, as Anthropic rejects one alongside thinking.
		request: fantasy.Call{
			Prompt:          cloneFantasyMessages(messages),
			Tools:           warmTools,
			MaxOutputTokens: &maxOutputTokens,
			UserAgent:       userAgent,
			Headers:         headers,
			ProviderOptions: providerOptions,
		},
		every:    every,
		lifetime: lifetime,
		running:  &sync.WaitGroup{},
		paid:     func(*fantasy.Response) {},
		left:     cacheWarmMaxPerStep,
	}
}

// cacheTimes returns when to warm model's cache and how long it lasts. Crush
// marks Claude's cache itself and never asks for the hour-long one, so there
// a longer interval cannot work. Elsewhere the interval tells which it is.
func cacheTimes(model Model, every time.Duration) (warmEvery, lifetime time.Duration) {
	switch {
	case every < shortCacheLifetime:
		return every, shortCacheLifetime
	case servesClaude(model):
		return config.DefaultCacheWarmingInterval, shortCacheLifetime
	default:
		return every, max(longCacheLifetime, every+time.Minute)
	}
}

// servesClaude goes by the model's ID, as gateways serve Claude too.
func servesClaude(model Model) bool {
	return strings.Contains(strings.ToLower(model.ModelCfg.Model), "claude")
}

// report has paid called with the reply to each warm, all of them before
// running is done.
func (w *cacheWarmer) report(running *sync.WaitGroup, paid func(*fantasy.Response)) {
	if w != nil {
		w.running, w.paid = running, paid
	}
}

// estimatePromptTokens approximates the cached prefix size of a request.
func estimatePromptTokens(messages []fantasy.Message, tools []fantasy.Tool) int64 {
	var chars int64
	for _, part := range []any{messages, tools} {
		if data, err := json.Marshal(part); err == nil {
			chars += int64(len(data))
		}
	}
	return compaction.TokensForChars(chars)
}

// thinkingBudget returns the Anthropic manual extended-thinking budget set
// on the call, or 0 when thinking is off or adaptive/effort-based.
func thinkingBudget(opts fantasy.ProviderOptions) int64 {
	o, ok := opts[anthropic.Name].(*anthropic.ProviderOptions)
	if !ok || o == nil || o.Thinking == nil {
		return 0
	}
	return o.Thinking.BudgetTokens
}

// cacheWarmTools mirrors how fantasy converts AgentTools into request
// tools. The provider cache prefix is hashed over tools, then system, then
// messages, so the warm request must carry an identical tool list or it
// writes a separate cache entry instead of refreshing the live one.
func cacheWarmTools(tools []fantasy.AgentTool) []fantasy.Tool {
	if len(tools) == 0 {
		return nil
	}
	prepared := make([]fantasy.Tool, 0, len(tools))
	for _, tool := range tools {
		info := tool.Info()
		inputSchema := map[string]any{
			"type":       "object",
			"properties": info.Parameters,
			"required":   info.Required,
		}
		schema.Normalize(inputSchema)
		prepared = append(prepared, fantasy.FunctionTool{
			Name:            info.Name,
			Description:     info.Description,
			InputSchema:     inputSchema,
			ProviderOptions: tool.ProviderOptions(),
		})
	}
	return prepared
}

func wrapToolsWithCacheWarmer(tools []fantasy.AgentTool, warmer *cacheWarmer) []fantasy.AgentTool {
	if warmer == nil {
		return tools
	}
	wrapped := make([]fantasy.AgentTool, len(tools))
	for i, tool := range tools {
		wrapped[i] = &cacheWarmingTool{AgentTool: tool, warmer: warmer}
	}
	return wrapped
}

type cacheWarmingTool struct {
	fantasy.AgentTool
	warmer *cacheWarmer
}

func (t *cacheWarmingTool) Run(ctx context.Context, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
	done := make(chan struct{})
	defer close(done)
	t.warmer.running.Go(func() { t.warmer.keepWarm(ctx, done) })
	return t.AgentTool.Run(ctx, call)
}

// requestStarted restarts the clock: the provider counts the cache's lifetime
// from the start of a request, not from the end of its reply.
func (w *cacheWarmer) requestStarted() {
	if w == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.lastUsed = wallClock()
}

// keepWarm warms the cache whenever it is due, until done closes. A warm
// already sent is left to finish, as other tools may count on it.
func (w *cacheWarmer) keepWarm(ctx context.Context, done <-chan struct{}) {
	for wait, ok := cacheWarmGrace, true; ok; wait, ok = w.claim(wallClock()) {
		if wait == 0 {
			w.warm(ctx)
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-done:
			return
		case <-time.After(wait):
		}
	}
}

// claim returns how long until a warm is due, or zero when the caller must
// send it now. It returns false once warming can no longer help: a cache that
// has lapsed is written again by the next turn either way.
func (w *cacheWarmer) claim(now time.Time) (wait time.Duration, ok bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	idle := now.Sub(w.lastUsed)
	if w.left <= 0 || idle >= w.lifetime {
		return 0, false
	}
	if idle < w.every {
		return w.every - idle, true
	}
	w.lastUsed = now
	w.left--
	return 0, true
}

func (w *cacheWarmer) warm(ctx context.Context) {
	resp, err := w.model.latest().Generate(ctx, w.request)
	if err != nil {
		slog.Debug("Failed to warm provider cache", "error", err)
		// The cache may lapse before the next one is due.
		w.mu.Lock()
		w.left = 0
		w.mu.Unlock()
		return
	}
	w.paid(resp)
}

// wallClock drops the monotonic reading, which stops while the machine sleeps.
func wallClock() time.Time { return time.Now().Round(0) }
