//go:build liteprovider

// Package openrouter implements an OpenRouter provider on the lite
// OpenAI-compatible core.
package openrouter

import (
	"encoding/json"

	"charm.land/fantasy"

	"github.com/charmbracelet/crush/internal/agent/liteprovider/openai"
	"github.com/charmbracelet/crush/internal/agent/liteprovider/openaicompat"
)

const (
	// DefaultURL is the default OpenRouter API URL.
	DefaultURL = "https://openrouter.ai/api/v1"
	// Name is the name of the OpenRouter provider.
	Name = "openrouter"
)

// Global type identifiers for OpenRouter provider data.
const (
	TypeProviderOptions  = Name + ".options"
	TypeProviderMetadata = Name + ".metadata"
)

func init() {
	fantasy.RegisterProviderType(TypeProviderOptions, func(data []byte) (fantasy.ProviderOptionsData, error) {
		var v ProviderOptions
		if err := json.Unmarshal(data, &v); err != nil {
			return nil, err
		}
		return &v, nil
	})
	fantasy.RegisterProviderType(TypeProviderMetadata, func(data []byte) (fantasy.ProviderOptionsData, error) {
		var v ProviderMetadata
		if err := json.Unmarshal(data, &v); err != nil {
			return nil, err
		}
		return &v, nil
	})
}

// ReasoningEffort represents the reasoning effort level.
type ReasoningEffort string

const (
	// ReasoningEffortNone disables reasoning.
	ReasoningEffortNone ReasoningEffort = "none"
	// ReasoningEffortMinimal represents minimal reasoning effort.
	ReasoningEffortMinimal ReasoningEffort = "minimal"
	// ReasoningEffortLow represents low reasoning effort.
	ReasoningEffortLow ReasoningEffort = "low"
	// ReasoningEffortMedium represents medium reasoning effort.
	ReasoningEffortMedium ReasoningEffort = "medium"
	// ReasoningEffortHigh represents high reasoning effort.
	ReasoningEffortHigh ReasoningEffort = "high"
	// ReasoningEffortXHigh represents extra-high reasoning effort.
	ReasoningEffortXHigh ReasoningEffort = "xhigh"
)

// PromptTokensDetails represents prompt token details.
type PromptTokensDetails struct {
	CachedTokens int64 `json:"cached_tokens"`
}

// CompletionTokensDetails represents completion token details.
type CompletionTokensDetails struct {
	ReasoningTokens int64 `json:"reasoning_tokens"`
}

// CostDetails represents cost breakdown.
type CostDetails struct {
	UpstreamInferenceCost            float64 `json:"upstream_inference_cost"`
	UpstreamInferencePromptCost      float64 `json:"upstream_inference_prompt_cost"`
	UpstreamInferenceCompletionsCost float64 `json:"upstream_inference_completions_cost"`
}

// UsageAccounting represents OpenRouter usage accounting.
type UsageAccounting struct {
	PromptTokens            int64                   `json:"prompt_tokens"`
	PromptTokensDetails     PromptTokensDetails     `json:"prompt_tokens_details"`
	CompletionTokens        int64                   `json:"completion_tokens"`
	CompletionTokensDetails CompletionTokensDetails `json:"completion_tokens_details"`
	TotalTokens             int64                   `json:"total_tokens"`
	Cost                    float64                 `json:"cost"`
	CostDetails             CostDetails             `json:"cost_details"`
}

// ProviderMetadata represents metadata from OpenRouter.
type ProviderMetadata struct {
	Provider string          `json:"provider"`
	Usage    UsageAccounting `json:"usage"`
}

// Options implements the ProviderOptionsData interface.
func (*ProviderMetadata) Options() {}

// MarshalJSON implements custom JSON marshaling with type info.
func (m ProviderMetadata) MarshalJSON() ([]byte, error) {
	type plain ProviderMetadata
	return fantasy.MarshalProviderType(TypeProviderMetadata, plain(m))
}

// UnmarshalJSON implements custom JSON unmarshaling with type info.
func (m *ProviderMetadata) UnmarshalJSON(data []byte) error {
	type plain ProviderMetadata
	var p plain
	if err := fantasy.UnmarshalProviderType(data, &p); err != nil {
		return err
	}
	*m = ProviderMetadata(p)
	return nil
}

// ReasoningOptions represents reasoning options.
type ReasoningOptions struct {
	Enabled   *bool            `json:"enabled,omitempty"`
	Exclude   *bool            `json:"exclude,omitempty"`
	MaxTokens *int64           `json:"max_tokens,omitempty"`
	Effort    *ReasoningEffort `json:"effort,omitempty"`
}

// Provider represents provider routing preferences.
type Provider struct {
	Order             []string `json:"order,omitempty"`
	AllowFallbacks    *bool    `json:"allow_fallbacks,omitempty"`
	RequireParameters *bool    `json:"require_parameters,omitempty"`
	DataCollection    *string  `json:"data_collection,omitempty"`
	Only              []string `json:"only,omitempty"`
	Ignore            []string `json:"ignore,omitempty"`
	Quantizations     []string `json:"quantizations,omitempty"`
	Sort              *string  `json:"sort,omitempty"`
}

// ProviderOptions represents additional options for OpenRouter.
type ProviderOptions struct {
	Reasoning         *ReasoningOptions `json:"reasoning,omitempty"`
	ExtraBody         map[string]any    `json:"extra_body,omitempty"`
	IncludeUsage      *bool             `json:"include_usage,omitempty"`
	LogitBias         map[string]int64  `json:"logit_bias,omitempty"`
	LogProbs          *bool             `json:"log_probs,omitempty"`
	ParallelToolCalls *bool             `json:"parallel_tool_calls,omitempty"`
	User              *string           `json:"user,omitempty"`
	Provider          *Provider         `json:"provider,omitempty"`
}

// Options implements the ProviderOptionsData interface.
func (*ProviderOptions) Options() {}

// MarshalJSON implements custom JSON marshaling with type info.
func (o ProviderOptions) MarshalJSON() ([]byte, error) {
	type plain ProviderOptions
	return fantasy.MarshalProviderType(TypeProviderOptions, plain(o))
}

// UnmarshalJSON implements custom JSON unmarshaling with type info.
func (o *ProviderOptions) UnmarshalJSON(data []byte) error {
	type plain ProviderOptions
	var p plain
	if err := fantasy.UnmarshalProviderType(data, &p); err != nil {
		return err
	}
	*o = ProviderOptions(p)
	return nil
}

// ReasoningDetail represents a reasoning detail.
type ReasoningDetail struct {
	ID        string `json:"id,omitempty"`
	Type      string `json:"type,omitempty"`
	Text      string `json:"text,omitempty"`
	Data      string `json:"data,omitempty"`
	Format    string `json:"format,omitempty"`
	Summary   string `json:"summary,omitempty"`
	Signature string `json:"signature,omitempty"`
	Index     int    `json:"index"`
}

// ReasoningData represents reasoning data.
type ReasoningData struct {
	Reasoning        string            `json:"reasoning"`
	ReasoningDetails []ReasoningDetail `json:"reasoning_details"`
}

// ReasoningEffortOption creates a pointer to a ReasoningEffort.
func ReasoningEffortOption(e ReasoningEffort) *ReasoningEffort {
	return new(e)
}

// NewProviderOptions creates new provider options for OpenRouter.
func NewProviderOptions(opts *ProviderOptions) fantasy.ProviderOptions {
	return fantasy.ProviderOptions{
		Name: opts,
	}
}

// ParseOptions parses provider options from a map.
func ParseOptions(data map[string]any) (*ProviderOptions, error) {
	var options ProviderOptions
	if err := fantasy.ParseOptions(data, &options); err != nil {
		return nil, err
	}
	return &options, nil
}

// Option configures the OpenRouter provider.
type Option = openaicompat.Option

// WithAPIKey sets the API key.
func WithAPIKey(apiKey string) Option {
	return openaicompat.WithAPIKey(apiKey)
}

// WithBaseURL sets the base URL.
func WithBaseURL(baseURL string) Option {
	return openaicompat.WithBaseURL(baseURL)
}

// WithName sets the provider name.
func WithName(name string) Option {
	return openaicompat.WithName(name)
}

// WithHeaders sets request headers.
func WithHeaders(headers map[string]string) Option {
	return openaicompat.WithHeaders(headers)
}

// WithHTTPClient sets the HTTP client.
func WithHTTPClient(client HTTPClient) Option {
	return openaicompat.WithHTTPClient(client)
}

// HTTPClient is the HTTP client type accepted by WithHTTPClient.
type HTTPClient = openaicompat.HTTPClient

// WithUserAgent sets an explicit User-Agent.
func WithUserAgent(ua string) Option {
	return openaicompat.WithUserAgent(ua)
}

// WithObjectMode sets the object generation mode.
func WithObjectMode(mode fantasy.ObjectMode) Option {
	return openaicompat.WithObjectMode(mode)
}

// WithExtraBody merges extra request body fields.
func WithExtraBody(extra map[string]any) Option {
	return openaicompat.WithExtraBody(extra)
}

// New creates a new OpenRouter provider.
func New(opts ...Option) (fantasy.Provider, error) {
	base := []Option{
		openaicompat.WithName(Name),
		openaicompat.WithMetadataName(Name),
		openaicompat.WithBaseURL(DefaultURL),
		openaicompat.WithPrepareCallFunc(prepareCall),
		openaicompat.WithUsageFunc(usageFunc),
		openaicompat.WithStreamUsageFunc(streamUsageFunc),
	}
	return openaicompat.New(append(base, opts...)...)
}

func prepareCall(model fantasy.LanguageModel, params map[string]any, call fantasy.Call) ([]fantasy.CallWarning, error) {
	providerOptions := &ProviderOptions{}
	if v, ok := call.ProviderOptions[Name]; ok {
		providerOptions, ok = v.(*ProviderOptions)
		if !ok {
			return nil, &fantasy.Error{Title: "invalid argument", Message: "openrouter provider options should be *openrouter.ProviderOptions"}
		}
	}

	extraFields := map[string]any{}
	if providerOptions.Provider != nil {
		data, err := structToMapJSON(providerOptions.Provider)
		if err != nil {
			return nil, err
		}
		extraFields["provider"] = data
	}
	if providerOptions.Reasoning != nil {
		data, err := structToMapJSON(providerOptions.Reasoning)
		if err != nil {
			return nil, err
		}
		extraFields["reasoning"] = data
	}
	if providerOptions.IncludeUsage != nil {
		extraFields["usage"] = map[string]any{"include": *providerOptions.IncludeUsage}
	} else {
		extraFields["usage"] = map[string]any{"include": true}
	}
	if providerOptions.LogitBias != nil {
		params["logit_bias"] = providerOptions.LogitBias
	}
	if providerOptions.LogProbs != nil {
		params["logprobs"] = *providerOptions.LogProbs
	}
	if providerOptions.User != nil {
		params["user"] = *providerOptions.User
	}
	if providerOptions.ParallelToolCalls != nil {
		params["parallel_tool_calls"] = *providerOptions.ParallelToolCalls
	}
	for k, v := range providerOptions.ExtraBody {
		extraFields[k] = v
	}
	for k, v := range extraFields {
		params[k] = v
	}
	return nil, nil
}

func usageFunc(chunk openaicompat.Chunk) (fantasy.Usage, fantasy.ProviderOptionsData) {
	usage := fantasy.Usage{}
	accounting := UsageAccounting{}
	if chunk.Usage != nil {
		src := chunk.Usage
		accounting.PromptTokens = src.PromptTokens
		accounting.PromptTokensDetails.CachedTokens = src.PromptTokensDetails.CachedTokens
		accounting.CompletionTokens = src.CompletionTokens
		accounting.CompletionTokensDetails.ReasoningTokens = src.CompletionTokensDetails.ReasoningTokens
		accounting.TotalTokens = src.TotalTokens
		if raw, ok := src.ExtraFields["cost"]; ok {
			_ = json.Unmarshal(raw, &accounting.Cost)
		}
		if raw, ok := src.ExtraFields["cost_details"]; ok {
			_ = json.Unmarshal(raw, &accounting.CostDetails)
		}
		inputTokens := max(src.PromptTokens-src.PromptTokensDetails.CachedTokens, 0)
		outputTokens, totalTokens := openai.FoldDisjointReasoning(
			src.CompletionTokens,
			src.CompletionTokensDetails.ReasoningTokens,
			inputTokens+src.CompletionTokens+src.PromptTokensDetails.CachedTokens,
		)
		usage = fantasy.Usage{
			InputTokens:     inputTokens,
			OutputTokens:    outputTokens,
			TotalTokens:     totalTokens,
			ReasoningTokens: src.CompletionTokensDetails.ReasoningTokens,
			CacheReadTokens: src.PromptTokensDetails.CachedTokens,
		}
	}
	return usage, &ProviderMetadata{Provider: chunk.Provider, Usage: accounting}
}

func streamUsageFunc(chunk openaicompat.Chunk, _ map[string]any, metadata fantasy.ProviderMetadata) (fantasy.Usage, fantasy.ProviderMetadata) {
	if chunk.Usage == nil || chunk.Usage.TotalTokens == 0 {
		return fantasy.Usage{}, nil
	}
	usage, data := usageFunc(chunk)
	providerMetadata := &ProviderMetadata{}
	if metadata != nil {
		if existing, ok := metadata[Name].(*ProviderMetadata); ok {
			providerMetadata = existing
		}
	}
	if converted, ok := data.(*ProviderMetadata); ok {
		providerMetadata.Usage = converted.Usage
		providerMetadata.Provider = converted.Provider
	}
	return usage, fantasy.ProviderMetadata{Name: providerMetadata}
}

func structToMapJSON(s any) (map[string]any, error) {
	var result map[string]any
	encoded, err := json.Marshal(s)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(encoded, &result); err != nil {
		return nil, err
	}
	return result, nil
}
