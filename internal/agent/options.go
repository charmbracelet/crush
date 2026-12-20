package agent

import (
	"cmp"
	"encoding/json"
	"encoding/json/jsontext"
	"log/slog"
	"maps"
	"regexp"
	"slices"
	"strings"

	"charm.land/catwalk/v3/pkg/catwalk"
	"charm.land/fantasy/v2"
	"charm.land/fantasy/v2/adapters/openrouter"
	"charm.land/fantasy/v2/adapters/vercel"
	"charm.land/fantasy/v2/api/chatcompletions"
	"charm.land/fantasy/v2/api/generatecontent"
	"charm.land/fantasy/v2/api/messages"
	"charm.land/fantasy/v2/api/responses"
	"charm.land/fantasy/v2/modelcatalog"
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
	Extra             map[string]jsontext.Value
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
	if len(o.Extra) == 0 {
		return
	}
	// Extra body fields live on each API's own options, and an encoder reads
	// only its own type. Set them for every API Crush builds clients for: the
	// serving client is not always the one the options were built for (Hyper,
	// Codex and Claude on Vertex pick theirs by wire type, login or model).
	addExtra(req, o.Extra, func(v *chatcompletions.Options) *map[string]jsontext.Value { return &v.Extra })
	addExtra(req, o.Extra, func(v *responses.Options) *map[string]jsontext.Value { return &v.Extra })
	addExtra(req, o.Extra, func(v *messages.Options) *map[string]jsontext.Value { return &v.Extra })
	addExtra(req, o.Extra, func(v *generatecontent.Options) *map[string]jsontext.Value { return &v.Extra })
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
	api := servingProvider(providerCfg, model.CatwalkCfg)
	wireType := model.CatwalkCfg.EffectiveType(providerCfg.Type)

	switch api {
	case apiAnthropic, apiBedrock:
		opts.configureMessages(merged)
	case apiOpenAI, apiAzure:
		// Azure picks the responses API per model with a model-ID heuristic,
		// as v1 did; every other provider follows the model's wire type.
		responsesAPI := wireType == catwalk.TypeResponses
		if api == apiAzure {
			responsesAPI = isAzureResponsesModel(model.CatwalkCfg.ID)
		}
		if responsesAPI {
			opts.configureResponses(merged)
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
	// Provider-level extra body fields apply to every request.
	for k, v := range providerCfg.ExtraBody {
		opts.setExtra(k, v)
	}
	return opts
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
// catalog entry and the user's settings. Toggleable models only turn thinking
// on when Think is set or an effort level was chosen explicitly.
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

	base, canReason := modelcatalog.Reasoning(model.CatwalkCfg)
	toggleable := model.CatwalkCfg.Reasoning.Thinking == catwalk.ThinkingToggleable
	if withDefaults && canReason {
		explicit := strings.TrimSpace(model.ModelCfg.ReasoningEffort)
		if !toggleable || model.ModelCfg.Think || explicit != "" {
			rc := fantasy.ReasoningConfig{Effort: base.Effort}
			if !toggleable && model.ModelCfg.Think && explicit == "" {
				// Manual extended thinking, as the Anthropic provider defaults
				// to when Think is on without a level.
				if api := servingProvider(providerCfg, model.CatwalkCfg); api == apiAnthropic || api == apiBedrock {
					rc.Effort = fantasy.EffortAuto
					rc.Budget = 2000
				}
			}
			if effort, ok := effectiveReasoningEffort(model); ok {
				if e, ok := modelcatalog.Effort(model.CatwalkCfg, effort); ok {
					rc.Effort = e
				}
			}
			cfg = &rc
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

func (o *ProviderOptions) configureMessages(merged map[string]any) {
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
	if o.Reasoning != nil && o.Reasoning.Effort != fantasy.EffortAuto && o.Reasoning.Budget == 0 {
		// Effort levels use adaptive thinking; a manual budget uses the
		// classic thinking parameter.
		opts.AdaptiveThinking = true
	}
	if body, ok := merged["extra_body"].(map[string]any); ok {
		o.mergeExtraBody(body)
	}
	o.Options = append(o.Options, opts)
}

func (o *ProviderOptions) configureResponses(merged map[string]any) {
	opts := &responses.Options{}
	if v, ok := merged["store"].(bool); ok {
		opts.Store = &v
	}
	opts.ReasoningSummary, _ = merged["reasoning_summary"].(string)
	opts.Verbosity, _ = merged["text_verbosity"].(string)
	o.passThroughExtras(merged,
		"store", "reasoning_summary", "text_verbosity", "reasoning_effort", "reasoning")
	o.Options = append(o.Options, opts)
}

// chatCompletionsOptions reads the chat-completions fields every OpenAI-
// compatible endpoint shares.
func chatCompletionsOptions(merged map[string]any) *chatcompletions.Options {
	opts := &chatcompletions.Options{}
	opts.User, _ = merged["user"].(string)
	if v, ok := merged["strict_tools"].(bool); ok {
		opts.StrictTools = &v
	}
	if _, ok := merged["max_completion_tokens"]; ok {
		opts.MaxCompletionTokens = true
	}
	return opts
}

func (o *ProviderOptions) configureChatCompletions(merged map[string]any) {
	o.Options = append(o.Options, chatCompletionsOptions(merged))
	o.passThroughExtras(merged,
		"user", "max_completion_tokens", "strict_tools", "reasoning_effort", "reasoning")
}

func (o *ProviderOptions) configureOpenRouter(merged map[string]any) {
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
		"include_usage", "omit_usage", "extra_body", "reasoning_effort")
	o.Options = append(o.Options, opts)
}

func (o *ProviderOptions) configureVercel(merged map[string]any) {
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
		"providerOptions", "reasoning_effort", "extra_body")
	o.Options = append(o.Options, opts)
}

func (o *ProviderOptions) configureGoogle(model Model, merged map[string]any, withDefaults bool) {
	opts := &generatecontent.Options{}
	if tc, ok := merged["thinking_config"].(map[string]any); ok {
		if budget, ok := asInt(tc["thinking_budget"]); ok {
			opts.ThinkingBudget = &budget
		}
		if s, ok := tc["thinking_level"].(string); ok && s != "" {
			opts.ThinkingLevel = strings.ToUpper(s)
		}
		if b, ok := tc["include_thoughts"].(bool); ok && !b {
			opts.HideThoughts = true
		}
	}
	if _, hasThinking := merged["thinking_config"]; withDefaults && !hasThinking && strings.HasPrefix(model.CatwalkCfg.ID, "gemini-2") {
		budget := 2000
		opts.ThinkingBudget = &budget
	}
	opts.CachedContent, _ = merged["cached_content"].(string)
	if ss, ok := merged["safety_settings"]; ok {
		o.setExtra("safetySettings", ss)
	}
	o.passThroughExtras(merged,
		"thinking_config", "cached_content", "safety_settings", "reasoning_effort")
	o.Options = append(o.Options, opts)
}

func (o *ProviderOptions) configureOpenAICompat(model Model, providerCfg config.ProviderConfig, merged map[string]any, withDefaults bool) {
	opts := chatCompletionsOptions(merged)
	extraBody := map[string]any{}
	if body, ok := merged["extra_body"].(map[string]any); ok {
		for k, v := range body {
			extraBody[k] = v
		}
	}
	reasoningEffort, hasEffort := effectiveReasoningEffort(model)
	shouldSetEffort := withDefaults && hasEffort

	if _, has := merged["reasoning_effort"]; !has && shouldSetEffort {
		if o.Reasoning == nil {
			o.Reasoning = &fantasy.ReasoningConfig{}
		}
		o.Reasoning.Effort = reasoningEffort
	}

	if withDefaults {
		if rule, ok := compatThinkingRules[providerCfg.ID]; ok {
			rule(model, reasoningEffort, shouldSetEffort, extraBody)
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
		"reasoning", "extra_body", "reasoning_effort_levels")
	o.mergeExtraBody(extraBody)
	o.Options = append(o.Options, opts)
}

// compatThinkingRules adapts the thinking parameter for providers whose
// chat-completions endpoint does not follow the standard one.
var compatThinkingRules = map[string]func(model Model, effort fantasy.Effort, hasEffort bool, body map[string]any){
	apiHyper: func(m Model, _ fantasy.Effort, _ bool, b map[string]any) {
		b["thinking"] = m.ModelCfg.Think
	},
	string(catwalk.InferenceProviderIoNet): func(m Model, _ fantasy.Effort, _ bool, b map[string]any) {
		if _, ok := b["reasoning"]; !ok && m.CatwalkCfg.CanReason() {
			effort := "none"
			if m.ModelCfg.Think {
				effort = "medium"
			}
			b["reasoning"] = map[string]string{"effort": effort}
		}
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

func minimaxThinking(m Model, _ fantasy.Effort, hasEffort bool, b map[string]any) {
	if !strings.HasPrefix(strings.ToLower(m.CatwalkCfg.ID), "minimax") {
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
