package agent

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"charm.land/fantasy/v2"
	fantasyagent "charm.land/fantasy/v2/agent"
)

const (
	// cacheWarmMaxOutputTokens is the smallest output cap every provider
	// accepts; the OpenAI Responses API rejects anything below 16.
	cacheWarmMaxOutputTokens = int64(16)

	// cacheWarmMaxPerRun caps how many warm requests a single tool run may
	// send, so a hung tool cannot keep paying for warms indefinitely.
	cacheWarmMaxPerRun = 3

	// cacheWarmThinkingBreakEven is the minimum ratio of estimated cached
	// prefix tokens to warm-call max_tokens before a manual-thinking warm is
	// worth sending. A warm costs up to T output tokens (~5x input price)
	// plus a 0.1x cache read; letting the cache lapse costs a 1.25x rewrite
	// of the P-token prefix, i.e. ~1.15P extra. Break-even is roughly
	// P > 5T/1.05, rounded up to 5x.
	cacheWarmThinkingBreakEven = 5

	// cacheWarmCharsPerToken is the heuristic used to estimate prefix size
	// from the serialized prompt. We don't have a pre-request token count
	// for the step being warmed, so a chars/4 estimate over the exact
	// messages and tools being sent is used instead.
	cacheWarmCharsPerToken = 4
)

type cacheWarmer struct {
	model           fantasy.Model
	modelID         string
	system          []fantasy.Part
	messages        []fantasy.Message
	tools           []fantasy.ToolSpec
	header          http.Header
	options         ProviderOptions
	maxOutputTokens int
	warmEvery       time.Duration
	maxPerRun       int

	mu       sync.Mutex
	lastWarm time.Time
}

// newCacheWarmer returns nil when warmEvery is zero, which means cache
// warming is off.
func newCacheWarmer(model Model, system, promptPrefix string, messages []fantasy.Message, tools []fantasyagent.Tool, providerOptions ProviderOptions, headers map[string]string, warmEvery time.Duration) *cacheWarmer {
	if warmEvery <= 0 || len(messages) == 0 {
		return nil
	}

	// The thinking config is part of the cached prefix, so the warm call
	// must send the exact same provider options as the real request. In
	// manual thinking mode max_tokens must exceed budget_tokens, so the warm
	// call may produce up to budget+1 output tokens; only warm when the
	// prefix is large enough for that to pay off. Adaptive/effort-only
	// setups have no budget rule and keep the minimal warm.
	maxOutputTokens := int(cacheWarmMaxOutputTokens)
	if budget := thinkingBudget(providerOptions); budget > 0 {
		maxOutputTokens = int(budget) + 1
		if estimatePromptTokens(messages, tools) < cacheWarmThinkingBreakEven*int64(maxOutputTokens) {
			return nil
		}
	}
	req := &fantasy.Request{
		Model:     model.modelID(),
		MaxTokens: maxOutputTokens,
		Header:    headerMap(headers),
	}
	if promptPrefix != "" {
		req.System = append(req.System, fantasy.TextPart(promptPrefix))
	}
	if system != "" {
		req.System = append(req.System, fantasy.TextPart(system))
	}
	providerOptions.apply(req)
	systemParts := req.System
	warmTools := make([]fantasy.ToolSpec, 0, len(tools))
	for _, t := range tools {
		spec := t.Spec()
		if spec.Cache != nil {
			h := *spec.Cache
			spec.Cache = &h
		}
		warmTools = append(warmTools, spec)
	}
	if cacheHintsEnabled() && len(warmTools) > 0 {
		warmTools[len(warmTools)-1].Cache = &fantasy.CacheHint{}
	}
	return &cacheWarmer{
		model:           model.latest(),
		modelID:         model.modelID(),
		system:          systemParts,
		messages:        cloneFantasyMessages(messages),
		tools:           warmTools,
		header:          req.Header,
		options:         providerOptions,
		maxOutputTokens: maxOutputTokens,
		warmEvery:       warmEvery,
		maxPerRun:       cacheWarmMaxPerRun,
	}
}

// estimatePromptTokens approximates the cached prefix size of a request
// using a chars/4 heuristic over the serialized messages and tools.
func estimatePromptTokens(messages []fantasy.Message, tools []fantasyagent.Tool) int64 {
	var chars int
	if data, err := json.Marshal(messages); err == nil {
		chars += len(data)
	}
	if len(tools) > 0 {
		specs := make([]fantasy.ToolSpec, len(tools))
		for i, t := range tools {
			specs[i] = t.Spec()
		}
		if data, err := json.Marshal(specs); err == nil {
			chars += len(data)
		}
	}
	return int64(chars / cacheWarmCharsPerToken)
}

// thinkingBudget returns the manual extended-thinking budget set on the
// request, or 0 when thinking is off or adaptive/effort-based.
func thinkingBudget(opts ProviderOptions) int64 {
	if opts.Reasoning == nil {
		return 0
	}
	return int64(opts.Reasoning.Budget)
}

func wrapToolsWithCacheWarmer(tools []fantasyagent.Tool, warmer *cacheWarmer) []fantasyagent.Tool {
	if warmer == nil || len(tools) == 0 {
		return tools
	}
	wrapped := make([]fantasyagent.Tool, len(tools))
	for i, tool := range tools {
		wrapped[i] = tool.With(func(next fantasyagent.RunFunc) fantasyagent.RunFunc {
			return func(ctx context.Context, call fantasy.ToolCall) (fantasyagent.Result, error) {
				stop := warmer.start(ctx)
				defer stop()
				return next(ctx, call)
			}
		})
	}
	return wrapped
}

func (w *cacheWarmer) start(ctx context.Context) func() {
	ctx, cancel := context.WithCancel(ctx)
	go func() {
		timer := time.NewTimer(w.warmEvery)
		defer timer.Stop()
		for warms := 0; w.maxPerRun <= 0 || warms < w.maxPerRun; {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				if w.warm(ctx) {
					warms++
				}
				timer.Reset(w.warmEvery)
			}
		}
	}()
	return cancel
}

// warm sends one warm request and reports whether it was sent. The
// prompt is sent unchanged (no trailing "Reply OK." turn) so the cached
// prefix and its breakpoints stay byte-identical to the real request.
func (w *cacheWarmer) warm(ctx context.Context) bool {
	if !w.reserveWarm(time.Now()) {
		return false
	}
	maxOutputTokens := w.maxOutputTokens
	if maxOutputTokens <= 0 {
		maxOutputTokens = int(cacheWarmMaxOutputTokens)
	}
	req := &fantasy.Request{
		Model:     w.modelID,
		System:    w.system,
		Messages:  w.messages,
		Tools:     w.tools,
		MaxTokens: maxOutputTokens,
		Header:    w.header.Clone(),
	}
	if req.Header == nil {
		req.Header = make(http.Header)
	}
	if w.header.Get("User-Agent") == "" {
		req.Header.Set("User-Agent", userAgent)
	}
	// The thinking config is part of the cached prefix, so the warm call
	// must carry the same provider options as the real request.
	w.options.apply(req)
	// Temperature is intentionally omitted: a fixed value is rejected by
	// Bedrock/Anthropic when thinking or adaptive reasoning is enabled.
	for _, err := range w.model.Stream(ctx, req) {
		if err != nil {
			slog.Debug("Failed to warm provider cache", "error", err)
			break
		}
	}
	return true
}

func (w *cacheWarmer) reserveWarm(now time.Time) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.lastWarm.IsZero() && now.Sub(w.lastWarm) < w.warmEvery {
		return false
	}
	w.lastWarm = now
	return true
}
