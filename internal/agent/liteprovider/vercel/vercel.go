//go:build liteprovider

// Package vercel implements a Vercel AI Gateway provider on the lite
// OpenAI-compatible core.
package vercel

import (
	"encoding/json"
	"strings"

	"charm.land/fantasy"

	"github.com/charmbracelet/crush/internal/agent/liteprovider/anthropic"
	"github.com/charmbracelet/crush/internal/agent/liteprovider/openai"
	"github.com/charmbracelet/crush/internal/agent/liteprovider/openaicompat"
)

const (
	// DefaultURL is the default Vercel AI Gateway URL.
	DefaultURL = "https://ai-gateway.vercel.sh/v1"
	// Name is the name of the Vercel provider.
	Name = "vercel"
)

// Global type identifiers for Vercel provider data.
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

// ReasoningOptions represents reasoning configuration.
type ReasoningOptions struct {
	Enabled   *bool            `json:"enabled,omitempty"`
	MaxTokens *int64           `json:"max_tokens,omitempty"`
	Effort    *ReasoningEffort `json:"effort,omitempty"`
	Exclude   *bool            `json:"exclude,omitempty"`
}

// GatewayProviderOptions represents gateway routing preferences.
type GatewayProviderOptions struct {
	Order             []string `json:"order,omitempty"`
	Models            []string `json:"models,omitempty"`
	ZeroDataRetention *bool    `json:"zeroDataRetention,omitempty"`
}

// BYOKCredential represents a single provider credential.
type BYOKCredential struct {
	APIKey string `json:"apiKey,omitempty"`
}

// BYOKOptions represents Bring Your Own Key options.
type BYOKOptions struct {
	Anthropic map[string][]BYOKCredential `json:"anthropic,omitempty"`
	OpenAI    map[string][]BYOKCredential `json:"openai,omitempty"`
	Vertex    map[string][]BYOKCredential `json:"vertex,omitempty"`
	Bedrock   map[string][]BYOKCredential `json:"bedrock,omitempty"`
}

// ProviderOptions represents additional options for Vercel.
type ProviderOptions struct {
	Reasoning         *ReasoningOptions       `json:"reasoning,omitempty"`
	ProviderOptions   *GatewayProviderOptions `json:"providerOptions,omitempty"`
	BYOK              *BYOKOptions            `json:"byok,omitempty"`
	User              *string                 `json:"user,omitempty"`
	LogitBias         map[string]int64        `json:"logit_bias,omitempty"`
	LogProbs          *bool                   `json:"logprobs,omitempty"`
	TopLogProbs       *int64                  `json:"top_logprobs,omitempty"`
	ParallelToolCalls *bool                   `json:"parallel_tool_calls,omitempty"`
	ExtraBody         map[string]any          `json:"extra_body,omitempty"`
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

// ProviderMetadata represents metadata from Vercel.
type ProviderMetadata struct {
	Provider string `json:"provider,omitempty"`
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
	Reasoning        string            `json:"reasoning,omitempty"`
	ReasoningDetails []ReasoningDetail `json:"reasoning_details,omitempty"`
}

// ReasoningEffortOption creates a pointer to a ReasoningEffort.
func ReasoningEffortOption(e ReasoningEffort) *ReasoningEffort {
	return new(e)
}

// NewProviderOptions creates new provider options for Vercel.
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

// Option configures the Vercel provider.
type Option = openaicompat.Option

// WithAPIKey sets the API key.
func WithAPIKey(apiKey string) Option { return openaicompat.WithAPIKey(apiKey) }

// WithBaseURL sets the base URL.
func WithBaseURL(baseURL string) Option { return openaicompat.WithBaseURL(baseURL) }

// WithName sets the provider name.
func WithName(name string) Option { return openaicompat.WithName(name) }

// WithHeaders sets request headers.
func WithHeaders(headers map[string]string) Option { return openaicompat.WithHeaders(headers) }

// WithHTTPClient sets the HTTP client.
func WithHTTPClient(client HTTPClient) Option { return openaicompat.WithHTTPClient(client) }

// HTTPClient is the HTTP client type accepted by WithHTTPClient.
type HTTPClient = openaicompat.HTTPClient

// WithUserAgent sets an explicit User-Agent.
func WithUserAgent(ua string) Option { return openaicompat.WithUserAgent(ua) }

// WithObjectMode sets the object generation mode.
func WithObjectMode(mode fantasy.ObjectMode) Option { return openaicompat.WithObjectMode(mode) }

// New creates a new Vercel provider.
func New(opts ...Option) (fantasy.Provider, error) {
	base := []Option{
		openaicompat.WithName(Name),
		openaicompat.WithMetadataName(Name),
		openaicompat.WithBaseURL(DefaultURL),
		openaicompat.WithPrepareCallFunc(prepareCall),
		openaicompat.WithUsageFunc(usageFunc),
		openaicompat.WithStreamUsageFunc(streamUsageFunc),
		openaicompat.WithCacheControlFunc(cacheControl),
	}
	return openaicompat.New(append(base, opts...)...)
}

func prepareCall(_ fantasy.LanguageModel, params map[string]any, call fantasy.Call) ([]fantasy.CallWarning, error) {
	providerOptions := &ProviderOptions{}
	if v, ok := call.ProviderOptions[Name]; ok {
		providerOptions, ok = v.(*ProviderOptions)
		if !ok {
			return nil, &fantasy.Error{Title: "invalid argument", Message: "vercel provider options should be *vercel.ProviderOptions"}
		}
	}

	extraFields := map[string]any{}
	if providerOptions.Reasoning != nil {
		data, err := structToMapJSON(providerOptions.Reasoning)
		if err != nil {
			return nil, err
		}
		extraFields["reasoning"] = data
	}
	if providerOptions.ProviderOptions != nil {
		data, err := structToMapJSON(providerOptions.ProviderOptions)
		if err != nil {
			return nil, err
		}
		extraFields["providerOptions"] = map[string]any{"gateway": data}
	}
	if providerOptions.BYOK != nil {
		data, err := structToMapJSON(providerOptions.BYOK)
		if err != nil {
			return nil, err
		}
		if gateway, ok := extraFields["providerOptions"].(map[string]any); ok {
			gateway["byok"] = data
		} else {
			extraFields["providerOptions"] = map[string]any{
				"gateway": map[string]any{"byok": data},
			}
		}
	}
	if providerOptions.LogitBias != nil {
		params["logit_bias"] = providerOptions.LogitBias
	}
	if providerOptions.LogProbs != nil {
		params["logprobs"] = *providerOptions.LogProbs
	}
	if providerOptions.TopLogProbs != nil {
		params["top_logprobs"] = *providerOptions.TopLogProbs
	}
	if providerOptions.User != nil {
		params["user"] = *providerOptions.User
	}
	if providerOptions.ParallelToolCalls != nil {
		params["parallel_tool_calls"] = *providerOptions.ParallelToolCalls
	}
	if providerOptions.ProviderOptions != nil && len(providerOptions.ProviderOptions.Models) > 0 {
		extraFields["models"] = providerOptions.ProviderOptions.Models
	}
	for k, v := range providerOptions.ExtraBody {
		extraFields[k] = v
	}
	for k, v := range extraFields {
		params[k] = v
	}
	return nil, nil
}

func cacheControl(options fantasy.ProviderOptions) string {
	return anthropic.GetCacheControl(options).CacheType()
}

func usageFunc(chunk openaicompat.Chunk) (fantasy.Usage, fantasy.ProviderOptionsData) {
	usage := fantasy.Usage{}
	if chunk.Usage != nil {
		src := chunk.Usage
		inputTokens := max(src.PromptTokens-src.PromptTokensDetails.CachedTokens, 0)
		reasoning := src.CompletionTokensDetails.ReasoningTokens
		outputTokens := src.CompletionTokens
		totalTokens := inputTokens + src.CompletionTokens + src.PromptTokensDetails.CachedTokens
		provider := strings.Trim(chunk.Provider, `"`)
		if provider == "vertex" {
			// Vertex reports thoughts disjoint from completion_tokens, so fold
			// even when reasoning <= output.
			outputTokens += reasoning
			totalTokens += reasoning
		} else {
			outputTokens, totalTokens = openai.FoldDisjointReasoning(outputTokens, reasoning, totalTokens)
		}
		usage = fantasy.Usage{
			InputTokens:     inputTokens,
			OutputTokens:    outputTokens,
			TotalTokens:     totalTokens,
			ReasoningTokens: reasoning,
			CacheReadTokens: src.PromptTokensDetails.CachedTokens,
		}
	}
	return usage, &ProviderMetadata{Provider: chunk.Provider}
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
