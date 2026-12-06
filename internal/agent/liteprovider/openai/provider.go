//go:build liteprovider

// Package openai implements the lite OpenAI provider for both the Chat
// Completions and Responses APIs. It mirrors the fantasy provider surface
// without depending on the generated OpenAI SDK.
package openai

import (
	"cmp"
	"context"
	"net/http"
	"strings"

	"charm.land/fantasy"

	"github.com/charmbracelet/crush/internal/agent/liteprovider/transport"
)

const (
	// Name is the name of the OpenAI provider.
	Name = "openai"
	// DefaultURL is the default URL for the OpenAI API.
	DefaultURL = "https://api.openai.com/v1"
)

type provider struct {
	options options
}

type options struct {
	baseURL              string
	apiKey               string
	name                 string
	useResponsesAPI      bool
	responsesAPIFunc     func(modelID string) bool
	headers              map[string]string
	httpClient           *http.Client
	objectMode           fantasy.ObjectMode
	languageModelOptions []LanguageModelOption
	extraBody            map[string]any
}

// Option defines a function that configures OpenAI provider options.
type Option = func(*options)

// LanguageModelHeaderFunc receives the HTTP response headers of a completed
// call. It may copy headers of interest into the provider metadata.
type LanguageModelHeaderFunc = func(header http.Header, metadata *ProviderMetadata)

// languageModelConfig holds the language-model options shared by both wire
// protocols.
type languageModelConfig struct {
	headerFunc LanguageModelHeaderFunc
}

// LanguageModelOption configures a language model.
type LanguageModelOption func(*languageModelConfig)

// WithLanguageModelHeaderFunc sets the response header function for the
// language model.
func WithLanguageModelHeaderFunc(fn LanguageModelHeaderFunc) LanguageModelOption {
	return func(c *languageModelConfig) {
		c.headerFunc = fn
	}
}

// WithLanguageModelOptions sets the language model options for the provider.
func WithLanguageModelOptions(opts ...LanguageModelOption) Option {
	return func(o *options) {
		o.languageModelOptions = append(o.languageModelOptions, opts...)
	}
}

// WithObjectMode sets the object generation mode.
func WithObjectMode(om fantasy.ObjectMode) Option {
	return func(o *options) {
		if om == fantasy.ObjectModeJSON {
			om = fantasy.ObjectModeAuto
		}
		o.objectMode = om
	}
}

// WithExtraBody merges extra top-level fields into every request body.
func WithExtraBody(extra map[string]any) Option {
	return func(o *options) {
		if o.extraBody == nil {
			o.extraBody = make(map[string]any, len(extra))
		}
		for k, v := range extra {
			o.extraBody[k] = v
		}
	}
}

// New creates a new OpenAI provider with the given options.
func New(opts ...Option) (fantasy.Provider, error) {
	providerOptions := options{
		headers:              map[string]string{},
		languageModelOptions: make([]LanguageModelOption, 0),
	}
	for _, o := range opts {
		o(&providerOptions)
	}

	providerOptions.baseURL = cmp.Or(providerOptions.baseURL, DefaultURL)
	providerOptions.name = cmp.Or(providerOptions.name, Name)

	return &provider{options: providerOptions}, nil
}

// WithBaseURL sets the base URL for the OpenAI provider.
func WithBaseURL(baseURL string) Option {
	return func(o *options) {
		o.baseURL = baseURL
	}
}

// WithAPIKey sets the API key for the OpenAI provider.
func WithAPIKey(apiKey string) Option {
	return func(o *options) {
		o.apiKey = apiKey
	}
}

// WithName sets the name for the OpenAI provider.
func WithName(name string) Option {
	return func(o *options) {
		o.name = name
	}
}

// WithHeaders sets the headers for the OpenAI provider.
func WithHeaders(headers map[string]string) Option {
	return func(o *options) {
		for k, v := range headers {
			o.headers[k] = v
		}
	}
}

// WithHTTPClient sets the HTTP client for the OpenAI provider.
func WithHTTPClient(client *http.Client) Option {
	return func(o *options) {
		o.httpClient = client
	}
}

// WithUseResponsesAPI configures the provider to use the Responses API for
// models that support it.
func WithUseResponsesAPI() Option {
	return func(o *options) {
		o.useResponsesAPI = true
	}
}

// WithResponsesAPIFunc sets a custom filter for which models use the Responses
// API. When set, this function is called instead of the default
// IsResponsesModel.
func WithResponsesAPIFunc(fn func(modelID string) bool) Option {
	return func(o *options) {
		o.responsesAPIFunc = fn
	}
}

// LanguageModel implements fantasy.Provider.
func (o *provider) LanguageModel(_ context.Context, modelID string) (fantasy.LanguageModel, error) {
	client := o.client()
	config := &languageModelConfig{}
	for _, opt := range o.options.languageModelOptions {
		opt(config)
	}

	if o.options.useResponsesAPI && o.isResponsesModel(modelID) {
		objectMode := o.options.objectMode
		if objectMode == fantasy.ObjectModeJSON {
			objectMode = fantasy.ObjectModeAuto
		}
		return newResponsesLanguageModel(modelID, o.options.name, client, o.endpoint("/responses"), objectMode, config.headerFunc, o.options.extraBody), nil
	}

	return newLanguageModel(modelID, o.options.name, client, o.endpoint("/chat/completions"), o.options.objectMode, config.headerFunc, o.options.extraBody), nil
}

// Name implements fantasy.Provider.
func (o *provider) Name() string {
	return o.options.name
}

func (o *provider) isResponsesModel(modelID string) bool {
	if o.options.responsesAPIFunc != nil {
		return o.options.responsesAPIFunc(modelID)
	}
	return IsResponsesModel(modelID)
}

func (o *provider) client() *transport.Client {
	headers := make(http.Header, len(o.options.headers)+1)
	for key, value := range o.options.headers {
		headers.Set(key, value)
	}
	if o.options.apiKey != "" && headers.Get("Authorization") == "" {
		headers.Set("Authorization", "Bearer "+o.options.apiKey)
	}
	return transport.New(transport.Options{
		HTTPClient: o.options.httpClient,
		Headers:    headers,
	})
}

func (o *provider) endpoint(path string) string {
	return strings.TrimRight(o.options.baseURL, "/") + path
}
