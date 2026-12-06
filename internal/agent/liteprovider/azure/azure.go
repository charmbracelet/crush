//go:build liteprovider

// Package azure implements Azure OpenAI support on the lite OpenAI-compatible
// core.
package azure

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"charm.land/fantasy"

	"github.com/charmbracelet/crush/internal/agent/liteprovider/openai"
	"github.com/charmbracelet/crush/internal/agent/liteprovider/openaicompat"
)

const (
	// Name is the name of the Azure provider.
	Name = "azure"
	// defaultAPIVersion is the default Azure API version.
	defaultAPIVersion = "2025-01-01-preview"
)

// azureURLPattern matches Azure OpenAI endpoint URLs in various formats.
var azureURLPattern = regexp.MustCompile(`^(?:https?://)?([a-zA-Z0-9-]+)\.(?:openai|cognitiveservices|services\.ai)\.azure\.com(?:/.*)?$`)

type options struct {
	baseURL       string
	apiKey        string
	apiVersion    string
	headers       map[string]string
	httpClient    *http.Client
	userAgent     string
	useResponses  bool
	responsesFunc func(string) bool
}

// Option configures the Azure provider.
type Option = func(*options)

// New creates a new Azure provider.
func New(opts ...Option) (fantasy.Provider, error) {
	o := options{
		apiVersion: defaultAPIVersion,
		headers:    map[string]string{},
	}
	for _, opt := range opts {
		opt(&o)
	}

	if o.apiKey != "" {
		o.headers["Api-Key"] = o.apiKey
	}
	if o.userAgent != "" {
		o.headers["User-Agent"] = o.userAgent
	}

	chatOpts := []openaicompat.Option{
		openaicompat.WithName(Name),
		openaicompat.WithMetadataName(openai.Name),
		openaicompat.WithBaseURL(o.baseURL),
		openaicompat.WithDisableAuthorization(),
		openaicompat.WithHeaders(o.headers),
		openaicompat.WithQueryParam("api-version", o.apiVersion),
		openaicompat.WithPrepareCallFunc(prepareCall),
	}
	if o.httpClient != nil {
		chatOpts = append(chatOpts, openaicompat.WithHTTPClient(o.httpClient))
	}
	if o.userAgent != "" {
		chatOpts = append(chatOpts, openaicompat.WithUserAgent(o.userAgent))
	}
	chat, err := openaicompat.New(chatOpts...)
	if err != nil {
		return nil, err
	}
	if !o.useResponses {
		return chat, nil
	}

	responsesOpts := []openai.Option{
		openai.WithName(Name),
		openai.WithBaseURL(o.baseURL),
		openai.WithHeaders(o.headers),
		openai.WithUseResponsesAPI(),
	}
	if o.httpClient != nil {
		responsesOpts = append(responsesOpts, openai.WithHTTPClient(o.httpClient))
	}
	if o.responsesFunc != nil {
		responsesOpts = append(responsesOpts, openai.WithResponsesAPIFunc(o.responsesFunc))
	}
	responses, err := openai.New(responsesOpts...)
	if err != nil {
		return nil, err
	}

	return &provider{
		chat:          chat,
		responses:     responses,
		useResponses:  true,
		responsesFunc: o.responsesFunc,
	}, nil
}

// provider routes models between the Chat Completions and Responses APIs.
type provider struct {
	chat          fantasy.Provider
	responses     fantasy.Provider
	useResponses  bool
	responsesFunc func(string) bool
}

// Name implements fantasy.Provider.
func (p *provider) Name() string {
	return Name
}

// LanguageModel implements fantasy.Provider.
func (p *provider) LanguageModel(ctx context.Context, modelID string) (fantasy.LanguageModel, error) {
	if p.useResponses && p.isResponsesModel(modelID) {
		return p.responses.LanguageModel(ctx, modelID)
	}
	return p.chat.LanguageModel(ctx, modelID)
}

func (p *provider) isResponsesModel(modelID string) bool {
	if p.responsesFunc != nil {
		return p.responsesFunc(modelID)
	}
	return IsResponsesModel(modelID)
}

// WithBaseURL sets the base URL.
func WithBaseURL(baseURL string) Option {
	return func(o *options) {
		o.baseURL = parseAzureURL(baseURL)
	}
}

// parseAzureURL extracts the resource ID and returns the standardized
// OpenAI-compatible endpoint URL.
func parseAzureURL(baseURL string) string {
	matches := azureURLPattern.FindStringSubmatch(baseURL)
	if len(matches) >= 2 {
		return fmt.Sprintf("https://%s.openai.azure.com/openai/v1", matches[1])
	}
	if !strings.HasPrefix(baseURL, "http://") && !strings.HasPrefix(baseURL, "https://") {
		return "https://" + baseURL
	}
	return baseURL
}

// WithAPIKey sets the API key.
func WithAPIKey(apiKey string) Option {
	return func(o *options) { o.apiKey = apiKey }
}

// WithHeaders sets request headers.
func WithHeaders(headers map[string]string) Option {
	return func(o *options) {
		for k, v := range headers {
			o.headers[k] = v
		}
	}
}

// WithAPIVersion sets the API version.
func WithAPIVersion(version string) Option {
	return func(o *options) { o.apiVersion = version }
}

// WithHTTPClient sets the HTTP client.
func WithHTTPClient(client HTTPClient) Option {
	return func(o *options) { o.httpClient = client }
}

// HTTPClient is the HTTP client type accepted by WithHTTPClient.
type HTTPClient = openaicompat.HTTPClient

// WithUserAgent sets an explicit User-Agent.
func WithUserAgent(ua string) Option {
	return func(o *options) { o.userAgent = ua }
}

// WithUseResponsesAPI enables the Responses API for matching models.
func WithUseResponsesAPI() Option {
	return func(o *options) { o.useResponses = true }
}

// WithResponsesAPIFunc sets a custom Responses API model filter.
func WithResponsesAPIFunc(fn func(modelID string) bool) Option {
	return func(o *options) { o.responsesFunc = fn }
}

// IsResponsesModel reports whether a model uses the Responses API.
func IsResponsesModel(modelID string) bool {
	return openai.IsResponsesModel(modelID)
}

func prepareCall(model fantasy.LanguageModel, params map[string]any, call fantasy.Call) ([]fantasy.CallWarning, error) {
	providerOptions := &openai.ProviderOptions{}
	if v, ok := call.ProviderOptions[Name]; ok {
		providerOptions, ok = v.(*openai.ProviderOptions)
		if !ok {
			return nil, &fantasy.Error{Title: "invalid argument", Message: "azure provider options should be *openai.ProviderOptions"}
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
	if providerOptions.ReasoningEffort != nil {
		params["reasoning_effort"] = string(*providerOptions.ReasoningEffort)
	}
	if providerOptions.MaxCompletionTokens != nil {
		params["max_completion_tokens"] = *providerOptions.MaxCompletionTokens
	}
	if providerOptions.TextVerbosity != nil {
		params["verbosity"] = *providerOptions.TextVerbosity
	}
	if providerOptions.Store != nil {
		params["store"] = *providerOptions.Store
	}
	if providerOptions.PromptCacheKey != nil {
		params["prompt_cache_key"] = *providerOptions.PromptCacheKey
	}
	if providerOptions.SafetyIdentifier != nil {
		params["safety_identifier"] = *providerOptions.SafetyIdentifier
	}
	if providerOptions.ServiceTier != nil {
		params["service_tier"] = *providerOptions.ServiceTier
	}
	return nil, nil
}
