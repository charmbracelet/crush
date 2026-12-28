package agent

import (
	"cmp"
	"encoding/json"
	"encoding/json/jsontext"
	"log/slog"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"charm.land/catwalk/v3/pkg/catwalk"
	"charm.land/fantasy/v2"
	"charm.land/fantasy/v2/adapters/openrouter"
	"charm.land/fantasy/v2/adapters/vercel"
	"charm.land/fantasy/v2/api/chatcompletions"
	"charm.land/fantasy/v2/api/generatecontent"
	"charm.land/fantasy/v2/api/messages"
	"charm.land/fantasy/v2/api/responses"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/discover"
)

// ProviderOptions carries everything Crush configures on a model request:
// typed v2 request options, the reasoning configuration, and extra top-level
// body fields.
type ProviderOptions struct {
	Options           []fantasy.Option
	Reasoning         *fantasy.ReasoningConfig
	ParallelToolCalls *bool
	// API is the wire API that serves the request, such as messages.API.
	// Extra is sent through that API's options only.
	API   string
	Extra map[string]jsontext.Value
	// noSampling is set for OpenAI reasoning models, which reject the
	// sampling parameters.
	noSampling bool
}

// apply writes o onto req. It never mutates o.
func (o ProviderOptions) apply(req *fantasy.Request) {
	if req == nil {
		return
	}
	for _, opt := range o.Options {
		req.SetOption(opt)
	}
	if o.Reasoning != nil {
		rc := *o.Reasoning
		// fantasy rejects a budget for thinking that is turned off.
		if rc.Effort == fantasy.EffortNone {
			rc.Budget = 0
		}
		req.Reasoning = &rc
	}
	if o.ParallelToolCalls != nil {
		parallel := *o.ParallelToolCalls
		req.ParallelToolCalls = &parallel
	}
	if o.noSampling {
		req.Temperature, req.TopP = nil, nil
	}
	if o.API == responses.API {
		req.TopK = nil // the Responses API has no top_k
	}
	// Ahead of Extra, so a configured body field still wins.
	o.keepMaxEffort(req)
	if len(o.Extra) == 0 {
		return
	}
	switch o.API {
	case chatcompletions.API:
		addExtra(req, o.Extra, func(v *chatcompletions.Options) *map[string]jsontext.Value { return &v.Extra })
	case responses.API:
		addExtra(req, o.Extra, func(v *responses.Options) *map[string]jsontext.Value { return &v.Extra })
	case messages.API:
		addExtra(req, o.Extra, func(v *messages.Options) *map[string]jsontext.Value { return &v.Extra })
	case generatecontent.API:
		addExtra(req, o.Extra, func(v *generatecontent.Options) *map[string]jsontext.Value { return &v.Extra })
	}
}

// keepMaxEffort asks for the max effort by name where fantasy would lower it
// to xhigh, the top of OpenAI's scale: chat completions, Responses and the
// gateways' reasoning objects.
func (o ProviderOptions) keepMaxEffort(req *fantasy.Request) {
	if o.Reasoning == nil || o.Reasoning.Effort != fantasy.EffortMax {
		return
	}
	name := fantasy.EffortMax.String()
	switch o.API {
	case responses.API:
		next := &responses.Options{}
		if current, ok := fantasy.OptionFor[*responses.Options](req); ok {
			*next = *current
		}
		next.Effort = name
		req.SetOption(next)
	case chatcompletions.API:
		// The gateways send a reasoning object in place of
		// reasoning_effort, and in it a budget stands for the level.
		if current, ok := fantasy.OptionFor[*openrouter.Options](req); ok {
			if current.Reasoning == nil && o.Reasoning.Budget == 0 {
				next := *current
				next.Reasoning = &openrouter.Reasoning{Effort: name}
				req.SetOption(&next)
			}
			return
		}
		if current, ok := fantasy.OptionFor[*vercel.Options](req); ok {
			if current.Reasoning == nil && o.Reasoning.Budget == 0 {
				next := *current
				next.Reasoning = &vercel.Reasoning{Effort: name}
				req.SetOption(&next)
			}
			return
		}
		extra := map[string]jsontext.Value{"reasoning_effort": jsontext.Value(strconv.Quote(name))}
		addExtra(req, extra, func(v *chatcompletions.Options) *map[string]jsontext.Value { return &v.Extra })
	}
}

// withPenalties returns o with the sampling penalties set as body fields.
// fantasy has no request field for them, and of the APIs only chat
// completions takes them at the top level. A penalty already configured
// through provider_options wins.
func (o ProviderOptions) withPenalties(frequency, presence *float64) ProviderOptions {
	if o.API != chatcompletions.API || o.noSampling {
		return o
	}
	o.Extra = maps.Clone(o.Extra)
	for key, penalty := range map[string]*float64{
		"frequency_penalty": frequency,
		"presence_penalty":  presence,
	} {
		if _, ok := o.Extra[key]; !ok && penalty != nil {
			o.setExtra(key, *penalty)
		}
	}
	return o
}

// addExtra sets extra on a copy of req's options of type *T, adding them if
// req has none. field selects the options' extra body map.
func addExtra[T any, P interface {
	*T
	fantasy.Option
}](req *fantasy.Request, extra map[string]jsontext.Value, field func(P) *map[string]jsontext.Value) {
	next := P(new(T))
	if current, ok := fantasy.OptionFor[P](req); ok {
		*next = *current
	}
	dst := field(next)
	merged := make(map[string]jsontext.Value, len(*dst)+len(extra))
	maps.Copy(merged, *dst)
	maps.Copy(merged, extra)
	*dst = merged
	req.SetOption(next)
}

// setExtra stores value as a JSON body field on o.
func (o *ProviderOptions) setExtra(key string, value any) {
	raw, err := json.Marshal(value)
	if err != nil {
		slog.Warn("Could not encode request option", "key", key, "error", err)
		return
	}
	if o.Extra == nil {
		o.Extra = make(map[string]jsontext.Value)
	}
	o.Extra[key] = jsontext.Value(raw)
}

// mergeExtraBody copies an extra_body map onto o.Extra.
func (o *ProviderOptions) mergeExtraBody(body map[string]any) {
	for k, v := range body {
		o.setExtra(k, v)
	}
}

// Request API names used for configuring provider options.
const (
	apiAnthropic    = "anthropic"
	apiOpenAI       = "openai"
	apiAzure        = "azure"
	apiGoogle       = "google"
	apiOpenRouter   = "openrouter"
	apiVercel       = "vercel"
	apiOpenAICompat = "openaicompat"
	apiBedrock      = "bedrock"
	apiHyper        = "hyper"
)

// optionsProvider returns the api name whose options model's requests take. It
// is servingProvider, except where buildProvider picks the client by wire type,
// login or model instead: Hyper, a ChatGPT login and Claude on Vertex AI.
func optionsProvider(providerCfg config.ProviderConfig, model catwalk.Model) string {
	model.Type = config.NormalizeProviderType(model.EffectiveType(providerCfg.Type))
	api := servingProvider(providerCfg, model)
	switch {
	case usesCodex(providerCfg.ID, providerCfg.OAuthToken):
		return apiOpenAI
	case providerCfg.ID == string(catwalk.InferenceProviderVertexAI) && isClaudeModelID(model.ID):
		return apiAnthropic
	case api == apiHyper && model.Type == catwalk.TypeMessages:
		return apiAnthropic
	case api == apiHyper && model.Type == catwalk.TypeResponses:
		return apiOpenAI
	}
	return api
}

// buildProviderOptions builds the request options for model and providerCfg.
func buildProviderOptions(model Model, providerCfg config.ProviderConfig, withDefaults bool) ProviderOptions {
	// Merge catwalk defaults, provider options and model options, most
	// specific winning.
	merged := map[string]any{}
	if withDefaults {
		mergeMaps(merged, model.CatwalkCfg.Options.ProviderOptions)
	}
	mergeMaps(merged, providerCfg.ProviderOptions)
	mergeMaps(merged, model.ModelCfg.ProviderOptions)

	var opts ProviderOptions
	if rc := requestReasoning(model, providerCfg, merged, withDefaults); rc != nil {
		opts.Reasoning = rc
	}
	switch optionsProvider(providerCfg, model.CatwalkCfg) {
	case apiAnthropic, apiBedrock:
		opts.configureMessages(requestModelID(model), merged)
	case apiOpenAI:
		opts.configureResponses(model, merged, withDefaults)
	case apiAzure:
		// Azure picks the responses API per model with a model-ID heuristic,
		// as v1 did.
		if isAzureResponsesModel(model.CatwalkCfg.ID) {
			opts.configureResponses(model, merged, withDefaults)
		} else {
			opts.configureChatCompletions(merged)
		}
	case apiOpenRouter:
		opts.configureOpenRouter(merged)
	case apiVercel:
		opts.configureVercel(merged)
	case apiGoogle:
		opts.configureGoogle(model, merged, withDefaults)
	default:
		opts.configureOpenAICompat(model, providerCfg, merged, withDefaults)
	}
	opts.configureReasoningModel(requestModelID(model), merged)
	// Provider-level extra body fields apply to every request.
	for k, v := range providerCfg.ExtraBody {
		opts.setExtra(k, v)
	}
	return opts
}

// requestModelID is the id of the model the options are built for.
func requestModelID(model Model) string {
	return cmp.Or(model.ModelCfg.Model, model.CatwalkCfg.ID)
}

// reasoningModelPattern, nonReasoningModelPattern and the two functions
// below them are v1 fantasy's rules for which models reason.
var (
	reasoningModelPattern    = regexp.MustCompile(`(?:^|[-.])(?:o[134]|oss)|gpt-[5-9]|codex-|computer-use`)
	nonReasoningModelPattern = regexp.MustCompile(`gpt-3|gpt-4|chatgpt-|-chat`)
)

// isReasoningModel reports whether a Chat Completions model reasons. Chat
// Completions serves arbitrary models, so only known families qualify.
func isReasoningModel(modelID string) bool {
	id := strings.ToLower(modelID)
	return reasoningModelPattern.MatchString(id) && !nonReasoningModelPattern.MatchString(id)
}

// isResponsesReasoningModel reports whether a Responses API model reasons.
// Every current OpenAI generation does, so only known exceptions don't.
func isResponsesReasoningModel(modelID string) bool {
	return !nonReasoningModelPattern.MatchString(strings.ToLower(modelID))
}

// configureReasoningModel adapts the request for OpenAI reasoning models:
// they take no sampling parameters, and on Chat Completions cap output with
// max_completion_tokens instead of max_tokens. A configured cap field wins.
func (o *ProviderOptions) configureReasoningModel(modelID string, merged map[string]any) {
	switch o.API {
	case responses.API:
		o.noSampling = isResponsesReasoningModel(modelID)
	case chatcompletions.API:
		if !isReasoningModel(modelID) {
			return
		}
		o.noSampling = true
		_, maxTokens := merged["max_tokens"]
		_, maxCompletionTokens := merged["max_completion_tokens"]
		if !maxTokens && !maxCompletionTokens {
			o.chatOptions().MaxCompletionTokens = true
		}
	}
}

// chatOptions returns o's chat completions options, adding them if o has
// none.
func (o *ProviderOptions) chatOptions() *chatcompletions.Options {
	for _, opt := range o.Options {
		if chat, ok := opt.(*chatcompletions.Options); ok {
			return chat
		}
	}
	chat := &chatcompletions.Options{}
	o.Options = append(o.Options, chat)
	return chat
}

// defaultsToAdaptiveThinking reports whether the model thinks adaptively
// even when nothing asks for thinking.
func defaultsToAdaptiveThinking(modelID string) bool {
	return strings.Contains(strings.ToLower(modelID), "claude-mythos-preview")
}

// omittedDisplayFamilies are the model families, besides the adaptive-only
// ones, that omit thinking text unless a display is requested. They are
// matched by substring, so dated and platform-qualified ids resolve like the
// bare alias.
var omittedDisplayFamilies = []string{
	"claude-opus-5",
	"claude-sonnet-5",
	"claude-fable-5",
}

// opus4Minor captures the minor version of an Opus 4.x id; a longer number
// is a date.
var opus4Minor = regexp.MustCompile(`claude-opus-4[-.](\d{1,2})(?:\D|$)`)

// claudeNeedsDisplay reports whether the model returns empty thinking text
// unless a display is requested. A display is accepted with either kind of
// thinking.
func claudeNeedsDisplay(modelID string) bool {
	id := strings.ToLower(modelID)
	return claudeAdaptiveOnly(id) ||
		slices.ContainsFunc(omittedDisplayFamilies, func(family string) bool { return strings.Contains(id, family) })
}

// claudeAdaptiveOnly reports whether the model rejects a manual thinking
// budget and must be sent adaptive thinking.
func claudeAdaptiveOnly(modelID string) bool {
	id := strings.ToLower(strings.TrimSpace(modelID))
	if strings.Contains(id, "claude-mythos") {
		return true
	}
	match := opus4Minor.FindStringSubmatch(id)
	if match == nil {
		return false
	}
	minor, err := strconv.Atoi(match[1])
	return err == nil && minor >= 7
}

// mergeMaps deep-merges src into dst, with src winning. Nested maps are
// copied, so a later merge never mutates a configured provider_options map.
func mergeMaps(dst, src map[string]any) {
	for k, v := range src {
		if sub, ok := v.(map[string]any); ok {
			child, _ := dst[k].(map[string]any)
			if child == nil {
				child = make(map[string]any, len(sub))
				dst[k] = child
			}
			mergeMaps(child, sub)
			continue
		}
		if v != nil {
			dst[k] = v
		}
	}
}

// parseEffort maps a configured effort name onto fantasy's scale.
func parseEffort(name string) (fantasy.Effort, bool) {
	name = strings.ToLower(strings.TrimSpace(name))
	if name == "on" {
		return fantasy.EffortAuto, true
	}
	// UnmarshalText reads "" as EffortAuto, but here it means no level was
	// configured.
	var e fantasy.Effort
	if name == "" || e.UnmarshalText([]byte(name)) != nil {
		return fantasy.EffortAuto, false
	}
	return e, true
}

// asInt reads a JSON number from a provider_options map, which may hold
// float64 after a JSON decode or int when the caller wrote the map in Go.
func asInt(v any) (int, bool) {
	switch n := v.(type) {
	case float64:
		return int(n), true
	case int:
		return n, true
	case int64:
		return int(n), true
	case json.Number:
		i, err := n.Int64()
		return int(i), err == nil
	}
	return 0, false
}

// requestReasoning builds the reasoning configuration from the model's
// catalog entry and the user's settings. A model with effort levels always gets
// one, its default when none was chosen, as a resumed session has none. Think
// only decides for models without levels, the ones the UI toggles it on.
func requestReasoning(model Model, providerCfg config.ProviderConfig, merged map[string]any, withDefaults bool) *fantasy.ReasoningConfig {
	var cfg *fantasy.ReasoningConfig
	ensure := func() *fantasy.ReasoningConfig {
		if cfg == nil {
			cfg = &fantasy.ReasoningConfig{}
		}
		return cfg
	}
	setEffort := func(name string) {
		if e, ok := parseEffort(name); ok {
			ensure().Effort = e
		}
	}
	setBudget := func(v any) {
		if n, ok := asInt(v); ok && n > 0 {
			ensure().Budget = n
		}
	}

	if withDefaults {
		if effort, ok := effectiveReasoningEffort(model); ok {
			ensure().Effort = effort
		} else if model.ModelCfg.Think && model.CatwalkCfg.CanReason() {
			ensure()
			// The Messages API has no "on" without a level or a budget.
			if api := optionsProvider(providerCfg, model.CatwalkCfg); api == apiAnthropic || api == apiBedrock {
				cfg.Budget = 2000
			}
		}
	}

	// Explicit options from provider_options or model config always win.
	if s, ok := merged["reasoning_effort"].(string); ok && s != "" {
		setEffort(s)
	}
	if s, ok := merged["effort"].(string); ok && s != "" {
		setEffort(s)
	}
	if thinking, ok := merged["thinking"].(map[string]any); ok {
		setBudget(thinking["budget_tokens"])
		switch typ, _ := thinking["type"].(string); typ {
		case "disabled":
			ensure().Effort = fantasy.EffortNone
		case "enabled", "adaptive":
			ensure()
		}
	}
	if tc, ok := merged["thinking_config"].(map[string]any); ok {
		setBudget(tc["thinking_budget"])
		if lvl, ok := tc["thinking_level"].(string); ok && lvl != "" {
			setEffort(lvl)
		}
	}
	if r, ok := merged["reasoning"].(map[string]any); ok {
		if lvl, ok := r["effort"].(string); ok && lvl != "" {
			setEffort(lvl)
		}
		setBudget(r["max_tokens"])
		if enabled, ok := r["enabled"].(bool); ok && !enabled {
			ensure().Effort = fantasy.EffortNone
		}
	}
	return cfg
}

// isAzureResponsesModel mirrors v1's heuristic for which Azure deployments
// speak the Responses API.
func isAzureResponsesModel(id string) bool {
	lower := strings.ToLower(id)
	if azureResponsesGeneration.MatchString(lower) {
		return true
	}
	for _, known := range []string{"o1", "o3", "o4", "codex"} {
		if strings.Contains(lower, known) {
			return true
		}
	}
	return false
}

// azureResponsesGeneration matches the model generations that speak the
// Responses API, as v1's heuristic did.
var azureResponsesGeneration = regexp.MustCompile(`gpt-(?:[4-9]|[1-9]\d)`)

func (o *ProviderOptions) configureMessages(modelID string, merged map[string]any) {
	o.API = messages.API
	opts := &messages.Options{}
	opts.ThinkingDisplay, _ = merged["thinking_display"].(string)
	if v, ok := merged["disable_parallel_tool_use"].(bool); ok {
		parallel := !v
		o.ParallelToolCalls = &parallel
	}
	opts.User, _ = merged["user"].(string)
	if betas, ok := merged["betas"]; ok {
		_ = decodeInto(betas, &opts.Betas)
	}
	if o.Reasoning == nil && defaultsToAdaptiveThinking(modelID) {
		o.Reasoning = &fantasy.ReasoningConfig{}
	}
	adaptiveOnly, needsDisplay := claudeAdaptiveOnly(modelID), claudeNeedsDisplay(modelID)
	// Effort levels use adaptive thinking; a manual budget uses the classic
	// thinking parameter, on the models that still take one. An effort, chosen
	// or the model's default, wins over a budget, as in v1.
	if rc := o.Reasoning; rc != nil {
		if adaptiveOnly || rc.Effort != fantasy.EffortAuto {
			rc.Budget = 0
		}
		opts.AdaptiveThinking = adaptiveOnly ||
			rc.Budget == 0 && (needsDisplay || rc.Effort != fantasy.EffortAuto)
		if needsDisplay {
			opts.ThinkingDisplay = cmp.Or(opts.ThinkingDisplay, "summarized")
		}
	}
	if body, ok := merged["extra_body"].(map[string]any); ok {
		o.mergeExtraBody(body)
	}
	o.Options = append(o.Options, opts)
}

func (o *ProviderOptions) configureResponses(model Model, merged map[string]any, withDefaults bool) {
	o.API = responses.API
	// Reasoning summaries and encrypted reasoning come only when the request
	// configures reasoning, and a model whose catalog entry offers no control
	// over it still reasons. Only known families: the API also serves models
	// that reject a reasoning object.
	if withDefaults && o.Reasoning == nil && isReasoningModel(model.CatwalkCfg.ID) {
		o.Reasoning = &fantasy.ReasoningConfig{}
	}
	opts := &responses.Options{}
	if v, ok := merged["store"].(bool); ok {
		opts.Store = &v
	}
	opts.ReasoningSummary, _ = merged["reasoning_summary"].(string)
	opts.Verbosity, _ = merged["text_verbosity"].(string)
	o.passThroughExtras(merged,
		"store", "reasoning_summary", "text_verbosity", "reasoning_effort", "reasoning", "thinking")
	o.Options = append(o.Options, opts)
}

// chatCompletionsOptions reads the chat-completions fields every OpenAI-
// compatible endpoint shares.
func chatCompletionsOptions(merged map[string]any) *chatcompletions.Options {
	// Reasoning is replayed whoever produced it: messages stored before
	// producers were recorded have none, and Kimi rejects a tool-call turn
	// without its reasoning.
	opts := &chatcompletions.Options{ReplayReasoning: true}
	opts.User, _ = merged["user"].(string)
	if v, ok := merged["strict_tools"].(bool); ok {
		opts.StrictTools = &v
	}
	if v, ok := merged["max_completion_tokens"]; ok {
		enabled, isBool := v.(bool)
		opts.MaxCompletionTokens = !isBool || enabled
	}
	return opts
}

func (o *ProviderOptions) configureChatCompletions(merged map[string]any) {
	o.API = chatcompletions.API
	o.Options = append(o.Options, chatCompletionsOptions(merged))
	o.passThroughExtras(merged,
		"user", "max_completion_tokens", "strict_tools", "reasoning_effort", "reasoning", "thinking")
}

func (o *ProviderOptions) configureOpenRouter(merged map[string]any) {
	o.API = chatcompletions.API
	opts := &openrouter.Options{}
	if v, ok := merged["include_usage"].(bool); ok && !v {
		opts.OmitUsage = true
	}
	if v, ok := merged["omit_usage"].(bool); ok {
		opts.OmitUsage = v
	}
	if body, ok := merged["extra_body"].(map[string]any); ok {
		o.mergeExtraBody(body)
	}
	o.passThroughExtras(merged,
		"include_usage", "omit_usage", "extra_body", "reasoning_effort", "thinking")
	// Messages stored before producers were recorded replay only as text,
	// and Kimi rejects a tool-call turn without its reasoning.
	o.Options = append(o.Options, opts, &chatcompletions.Options{ReplayReasoning: true})
}

func (o *ProviderOptions) configureVercel(merged map[string]any) {
	o.API = chatcompletions.API
	opts := &vercel.Options{}
	if po, ok := merged["providerOptions"].(map[string]any); ok {
		if gw, ok := po["gateway"].(map[string]any); ok {
			var g vercel.Gateway
			if decodeInto(gw, &g) == nil {
				opts.Gateway = &g
			}
		}
	}
	if body, ok := merged["extra_body"].(map[string]any); ok {
		o.mergeExtraBody(body)
	}
	o.passThroughExtras(merged,
		"providerOptions", "reasoning_effort", "extra_body", "thinking")
	// As for OpenRouter, older messages name no producer.
	o.Options = append(o.Options, opts, &chatcompletions.Options{ReplayReasoning: true})
}

// geminiProMinBudget is the smallest thinking budget Gemini 2.5 Pro takes.
const geminiProMinBudget = 128

func (o *ProviderOptions) configureGoogle(model Model, merged map[string]any, withDefaults bool) {
	o.API = generatecontent.API
	opts := &generatecontent.Options{}
	if tc, ok := merged["thinking_config"].(map[string]any); ok {
		if budget, ok := asInt(tc["thinking_budget"]); ok {
			// 2.5 Pro cannot turn thinking off and rejects less than its
			// minimum; -1 asks for a dynamic budget.
			if budget >= 0 && strings.Contains(strings.ToLower(requestModelID(model)), "gemini-2.5-pro") {
				budget = max(budget, geminiProMinBudget)
			}
			opts.ThinkingBudget = &budget
		}
		if s, ok := tc["thinking_level"].(string); ok && s != "" {
			opts.ThinkingLevel = strings.ToUpper(s)
		}
		if b, ok := tc["include_thoughts"].(bool); ok && !b {
			opts.HideThoughts = true
		}
	}
	if _, hasThinking := merged["thinking_config"]; withDefaults && !hasThinking {
		if strings.HasPrefix(model.CatwalkCfg.ID, "gemini-2") {
			budget := 2000
			opts.ThinkingBudget = &budget
		} else if rc := o.Reasoning; rc != nil && rc.Effort != fantasy.EffortAuto {
			// The level goes as chosen: fantasy would move it to the
			// nearest it lists for the model's family, and sends none for a
			// family it does not know.
			opts.ThinkingLevel = strings.ToUpper(rc.Effort.String())
		}
	}
	// fantasy asks for thought summaries only when the request configures
	// reasoning, so a budget sent on its own would hide them.
	if o.Reasoning == nil && !opts.HideThoughts && opts.ThinkingBudget != nil && *opts.ThinkingBudget != 0 {
		o.Reasoning = &fantasy.ReasoningConfig{}
	}
	opts.CachedContent, _ = merged["cached_content"].(string)
	if ss, ok := merged["safety_settings"]; ok {
		o.setExtra("safetySettings", ss)
	}
	o.passThroughExtras(merged,
		"thinking_config", "cached_content", "safety_settings", "reasoning_effort", "thinking")
	o.Options = append(o.Options, opts)
}

func (o *ProviderOptions) configureOpenAICompat(model Model, providerCfg config.ProviderConfig, merged map[string]any, withDefaults bool) {
	o.API = chatcompletions.API
	opts := chatCompletionsOptions(merged)
	extraBody := map[string]any{}
	if body, ok := merged["extra_body"].(map[string]any); ok {
		for k, v := range body {
			extraBody[k] = v
		}
	}

	if withDefaults {
		effort, hasEffort := effectiveReasoningEffort(model)
		_, explicitEffort := merged["reasoning_effort"]
		// Some models take the level in a field of their own, and
		// reasoning_effort next to it would contradict or be rejected.
		ownField := false
		switch providerCfg.ID {
		case string(catwalk.InferenceProviderIoNet):
			ownField = model.CatwalkCfg.CanReason()
			if o.Reasoning != nil && o.Reasoning.Effort != fantasy.EffortAuto {
				effort, hasEffort = o.Reasoning.Effort, true
			}
		case string(catwalk.InferenceProviderOpenCodeGo), string(catwalk.InferenceProviderOpenCodeZen):
			ownField = isMiniMaxModel(model) && !explicitEffort
		}
		if rule, ok := compatThinkingRules[providerCfg.ID]; ok {
			rule(model, effort, hasEffort, extraBody)
		}
		if ownField {
			o.Reasoning = nil
		}
	}
	// Z.AI streams tool call arguments only when asked to.
	if providerCfg.ID == string(catwalk.InferenceProviderZAI) {
		if _, has := extraBody["tool_stream"]; !has {
			extraBody["tool_stream"] = true
		}
	}
	// Known custom providers put top_k under extra_body; hosted ones take
	// it as a request field, which the caller sets from callTopK.
	if discover.IsKnownCustomProvider(string(providerCfg.Type)) {
		topK := cmp.Or(model.ModelCfg.TopK, model.CatwalkCfg.Options.TopK)
		if topK != nil {
			if _, has := extraBody["top_k"]; !has {
				extraBody["top_k"] = *topK
			}
		}
	}

	o.passThroughExtras(merged,
		"user", "strict_tools", "max_completion_tokens", "reasoning_effort",
		"reasoning", "thinking", "extra_body", "reasoning_effort_levels")
	o.mergeExtraBody(extraBody)
	o.Options = append(o.Options, opts)
}

// compatThinkingRules adapts the thinking parameter for providers whose
// chat-completions endpoint does not follow the standard one.
var compatThinkingRules = map[string]func(model Model, effort fantasy.Effort, hasEffort bool, body map[string]any){
	apiHyper: func(m Model, _ fantasy.Effort, _ bool, b map[string]any) {
		b["thinking"] = m.ModelCfg.Think
	},
	string(catwalk.InferenceProviderIoNet): func(m Model, effort fantasy.Effort, hasEffort bool, b map[string]any) {
		if _, ok := b["reasoning"]; ok || !m.CatwalkCfg.CanReason() {
			return
		}
		if !hasEffort {
			effort = fantasy.EffortNone
			if m.ModelCfg.Think {
				effort = fantasy.EffortMedium
			}
		}
		b["reasoning"] = map[string]string{"effort": effort.String()}
	},
	string(catwalk.InferenceProviderZAI):                    toggleThinking,
	string(catwalk.InferenceProviderDeepSeek):               toggleThinking,
	string(catwalk.InferenceProviderXiaomiMimo):             toggleThinking,
	string(catwalk.InferenceProviderFireworks):              toggleThinkingIfNoEffort,
	string(catwalk.InferenceProviderBaseten):                basetenThinking,
	string(catwalk.InferenceProviderOpenCodeGo):             minimaxThinking,
	string(catwalk.InferenceProviderOpenCodeZen):            minimaxThinking,
	string(catwalk.InferenceProviderAlibabaSingapore):       alibabaThinking,
	string(catwalk.InferenceProviderAlibabaUS):              alibabaThinking,
	string(catwalk.InferenceProviderQwenCloudTokenPlan):     alibabaThinking,
	string(catwalk.InferenceProviderQwenCloudPaygSingapore): alibabaThinking,
	string(catwalk.InferenceProviderQwenCloudPaygUS):        alibabaThinking,
	string(catwalk.InferenceProviderQianwenTokenPlan):       alibabaThinking,
	string(catwalk.InferenceProviderQianwenPaygChina):       alibabaThinking,
}

func toggleThinking(m Model, _ fantasy.Effort, hasEffort bool, b map[string]any) {
	kind := "disabled"
	if m.ModelCfg.Think || hasEffort {
		kind = "enabled"
	}
	b["thinking"] = map[string]any{"type": kind}
}

func toggleThinkingIfNoEffort(m Model, effort fantasy.Effort, hasEffort bool, b map[string]any) {
	if !hasEffort {
		toggleThinking(m, effort, hasEffort, b)
	}
}

func basetenThinking(m Model, effort fantasy.Effort, hasEffort bool, b map[string]any) {
	b["chat_template_args"] = map[string]any{
		"enable_thinking": m.ModelCfg.Think || hasEffort && effort != fantasy.EffortNone,
	}
}

func isMiniMaxModel(m Model) bool {
	return strings.HasPrefix(strings.ToLower(m.CatwalkCfg.ID), "minimax")
}

func minimaxThinking(m Model, _ fantasy.Effort, hasEffort bool, b map[string]any) {
	if !isMiniMaxModel(m) {
		return
	}
	if m.CatwalkCfg.CanReason() && (m.ModelCfg.Think || hasEffort) {
		b["thinking"] = map[string]any{"type": "adaptive"}
		b["reasoning_split"] = true
		return
	}
	b["thinking"] = map[string]any{"type": "disabled"}
}

func alibabaThinking(m Model, _ fantasy.Effort, hasEffort bool, b map[string]any) {
	if m.CatwalkCfg.CanReason() && !hasEffort {
		b["enable_thinking"] = m.ModelCfg.Think
	}
}

// passThroughExtras copies merged fields not named in known into
// o.Extra, so provider-specific settings survive the move to v2 typed
// options.
func (o *ProviderOptions) passThroughExtras(merged map[string]any, known ...string) {
	for k, v := range merged {
		if v == nil || slices.Contains(known, k) {
			continue
		}
		o.setExtra(k, v)
	}
}

// decodeInto converts a generic JSON value into a typed struct.
func decodeInto(in any, out any) error {
	raw, err := json.Marshal(in)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}
