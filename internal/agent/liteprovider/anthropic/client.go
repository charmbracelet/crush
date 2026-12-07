//go:build liteprovider

// Package anthropic implements the Anthropic Messages API on top of the lite
// HTTP+SSE transport. It mirrors the public surface of
// charm.land/fantasy/providers/anthropic.
package anthropic

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"strings"

	"charm.land/fantasy"

	"github.com/charmbracelet/crush/internal/agent/liteprovider/transport"
)

const (
	anthropicVersion = "2023-06-01"
)

type options struct {
	baseURL   string
	apiKey    string
	name      string
	headers   map[string]string
	userAgent string
	client    *http.Client

	vertexProject  string
	vertexLocation string
	skipAuth       bool

	objectMode fantasy.ObjectMode
}

type provider struct {
	options options
}

// Option defines a function that configures Anthropic provider options.
type Option = func(*options)

// New creates a new Anthropic provider with the given options.
func New(opts ...Option) (fantasy.Provider, error) {
	providerOptions := options{
		headers:    map[string]string{},
		objectMode: fantasy.ObjectModeAuto,
	}
	for _, o := range opts {
		o(&providerOptions)
	}

	providerOptions.baseURL = strings.TrimRight(providerOptions.baseURL, "/")
	if providerOptions.baseURL == "" && !providerOptions.isVertex() {
		providerOptions.baseURL = DefaultURL
	}
	if providerOptions.name == "" {
		providerOptions.name = Name
	}
	return &provider{options: providerOptions}, nil
}

// WithBaseURL sets the base URL for the Anthropic provider.
func WithBaseURL(baseURL string) Option {
	return func(o *options) {
		o.baseURL = baseURL
	}
}

// WithAPIKey sets the API key for the Anthropic provider.
func WithAPIKey(apiKey string) Option {
	return func(o *options) {
		o.apiKey = apiKey
	}
}

// WithVertex configures the provider to use Vertex AI's Anthropic publisher
// endpoint instead of the first-party Messages API.
func WithVertex(project, location string) Option {
	return func(o *options) {
		o.vertexProject = project
		o.vertexLocation = location
	}
}

// WithSkipAuth disables credential lookup for Vertex AI and sends a dummy
// bearer token instead. It is intended for tests and local proxies.
func WithSkipAuth(skip bool) Option {
	return func(o *options) {
		o.skipAuth = skip
	}
}

func (o options) isVertex() bool {
	return o.vertexProject != "" && o.vertexLocation != ""
}

// WithName sets the name for the Anthropic provider.
func WithName(name string) Option {
	return func(o *options) {
		o.name = name
	}
}

// WithHeaders sets the headers for the Anthropic provider.
func WithHeaders(headers map[string]string) Option {
	return func(o *options) {
		maps.Copy(o.headers, headers)
	}
}

// WithHTTPClient sets the HTTP client for the Anthropic provider.
func WithHTTPClient(client *http.Client) Option {
	return func(o *options) {
		o.client = client
	}
}

// WithUserAgent sets an explicit User-Agent header, overriding the default and
// any value set via WithHeaders.
func WithUserAgent(ua string) Option {
	return func(o *options) {
		o.userAgent = ua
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

// Name implements fantasy.Provider.
func (a *provider) Name() string {
	return Name
}

// LanguageModel implements fantasy.Provider.
func (a *provider) LanguageModel(_ context.Context, modelID string) (fantasy.LanguageModel, error) {
	headers := make(http.Header, len(a.options.headers)+3)
	resolved := resolveHeaders(a.options.headers, a.options.userAgent)
	for key, value := range resolved {
		headers.Set(key, value)
	}
	headers.Set("anthropic-version", anthropicVersion)
	if headers.Get("Accept") == "" {
		headers.Set("Accept", "application/json")
	}
	if a.options.apiKey != "" {
		headers.Set("x-api-key", a.options.apiKey)
	}

	return languageModel{
		modelID:  modelID,
		provider: a.options.name,
		baseURL:  a.options.baseURL,
		options:  a.options,
		client: transport.New(transport.Options{
			HTTPClient: a.options.client,
			Headers:    headers,
		}),
	}, nil
}

type languageModel struct {
	provider string
	modelID  string
	baseURL  string
	client   *transport.Client
	options  options
}

// Model implements fantasy.LanguageModel.
func (a languageModel) Model() string {
	return a.modelID
}

// Provider implements fantasy.LanguageModel.
func (a languageModel) Provider() string {
	return a.provider
}

func (a languageModel) send(ctx context.Context, call fantasy.Call, params *messagesRequest, stream bool) (*http.Response, error) {
	params.Stream = stream
	if a.options.isVertex() {
		return a.sendVertex(ctx, call, params, stream)
	}
	resp, err := a.client.Do(ctx, &transport.Request{
		Method:    http.MethodPost,
		URL:       a.baseURL + "/v1/messages",
		Headers:   callHeaders(call),
		Body:      params,
		ExtraBody: callExtraBody(call),
	})
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= http.StatusBadRequest {
		return nil, errorFromResponse(resp)
	}
	return resp, nil
}

// errorFromResponse decodes an HTTP error and classifies it against the
// canonical transient set, matching the SDK providers that mark retryable
// payload types on an HTTP failure.
func errorFromResponse(resp *http.Response) error {
	err := transport.ErrorFromResponse(resp)
	var providerErr *fantasy.ProviderError
	if errors.As(err, &providerErr) {
		providerErr.TransientError = fantasy.TransientStreamErrorTypes[providerErr.ErrorType]
	}
	return err
}

func callHeaders(call fantasy.Call) http.Header {
	headers := make(http.Header, len(call.Headers)+1)
	for key, value := range call.Headers {
		headers.Set(key, value)
	}
	if call.UserAgent != "" {
		headers.Set("User-Agent", call.UserAgent)
	}
	return headers
}

func callExtraBody(call fantasy.Call) map[string]any {
	if v, ok := call.ProviderOptions[Name]; ok {
		if typed, ok := v.(*ProviderOptions); ok {
			return typed.ExtraBody
		}
	}
	return nil
}

// resolveHeaders returns a header map with the User-Agent resolved following
// the same precedence as the SDK: explicit UA, then a header-provided UA,
// then the default.
func resolveHeaders(headers map[string]string, explicitUA string) map[string]string {
	out := make(map[string]string, len(headers)+1)
	var uaKeys []string
	for key, value := range headers {
		out[key] = value
		if strings.EqualFold(key, "User-Agent") {
			uaKeys = append(uaKeys, key)
		}
	}

	defaultUA := "Charm-Fantasy/" + fantasy.Version + " (https://charm.land/fantasy)"
	switch {
	case explicitUA != "":
		for _, key := range uaKeys {
			delete(out, key)
		}
		out["User-Agent"] = explicitUA
	case len(uaKeys) > 0:
		value := out[uaKeys[0]]
		for _, key := range uaKeys {
			delete(out, key)
		}
		out["User-Agent"] = value
	default:
		out["User-Agent"] = defaultUA
	}
	return out
}
