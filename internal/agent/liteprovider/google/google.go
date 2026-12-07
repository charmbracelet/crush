//go:build liteprovider && !nogoogle

// Package google implements the Gemini and Vertex AI Generative Language API
// on top of the lite HTTP transport. It mirrors the public surface of
// charm.land/fantasy/providers/google.
package google

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"strings"

	"charm.land/fantasy"
	"github.com/google/uuid"
	"golang.org/x/oauth2"

	"github.com/charmbracelet/crush/internal/agent/liteprovider/anthropic"
	"github.com/charmbracelet/crush/internal/agent/liteprovider/transport"
)

// Name is the name of the Google provider.
const Name = "google"

// Global type identifiers for Google-specific provider data.
const (
	TypeProviderOptions   = Name + ".options"
	TypeReasoningMetadata = Name + ".reasoning_metadata"
)

type backend int

const (
	backendGemini backend = iota
	backendVertex
)

type options struct {
	apiKey     string
	name       string
	baseURL    string
	headers    map[string]string
	userAgent  string
	client     *http.Client
	backend    backend
	project    string
	location   string
	skipAuth   bool
	objectMode fantasy.ObjectMode

	toolCallIDFunc func() string
}

// Option defines a function that configures Google provider options.
type Option = func(*options)

// New creates a new Google provider with the given options.
func New(opts ...Option) (fantasy.Provider, error) {
	providerOptions := options{
		headers: map[string]string{},
		toolCallIDFunc: func() string {
			return uuid.NewString()
		},
	}
	for _, opt := range opts {
		opt(&providerOptions)
	}
	providerOptions.name = cmp.Or(providerOptions.name, Name)
	return &provider{options: providerOptions}, nil
}

// WithBaseURL sets the base URL for the Google provider.
func WithBaseURL(baseURL string) Option {
	return func(o *options) {
		o.baseURL = baseURL
	}
}

// WithGeminiAPIKey sets the Gemini API key for the Google provider.
func WithGeminiAPIKey(apiKey string) Option {
	return func(o *options) {
		o.backend = backendGemini
		o.apiKey = apiKey
		o.project = ""
		o.location = ""
	}
}

// WithVertex configures the Google provider to use Vertex AI.
func WithVertex(project, location string) Option {
	if project == "" || location == "" {
		panic("project and location must be provided")
	}
	return func(o *options) {
		o.backend = backendVertex
		o.apiKey = ""
		o.project = project
		o.location = location
	}
}

// WithSkipAuth configures whether to skip authentication for the Google
// provider.
func WithSkipAuth(skipAuth bool) Option {
	return func(o *options) {
		o.skipAuth = skipAuth
	}
}

// WithName sets the name for the Google provider.
func WithName(name string) Option {
	return func(o *options) {
		o.name = name
	}
}

// WithHeaders sets the headers for the Google provider.
func WithHeaders(headers map[string]string) Option {
	return func(o *options) {
		maps.Copy(o.headers, headers)
	}
}

// WithHTTPClient sets the HTTP client for the Google provider.
func WithHTTPClient(client *http.Client) Option {
	return func(o *options) {
		o.client = client
	}
}

// ToolCallIDFunc defines a function that generates a tool call ID.
type ToolCallIDFunc = func() string

// WithToolCallIDFunc sets the function that generates a tool call ID.
func WithToolCallIDFunc(f ToolCallIDFunc) Option {
	return func(o *options) {
		o.toolCallIDFunc = f
	}
}

// WithUserAgent sets an explicit User-Agent header, overriding the default and
// any value set via WithHeaders.
func WithUserAgent(ua string) Option {
	return func(o *options) {
		o.userAgent = ua
	}
}

// WithObjectMode sets the object generation mode for the Google provider.
func WithObjectMode(om fantasy.ObjectMode) Option {
	return func(o *options) {
		o.objectMode = om
	}
}

type provider struct {
	options options
}

// Name implements fantasy.Provider.
func (*provider) Name() string {
	return Name
}

type languageModel struct {
	provider    string
	modelID     string
	options     options
	objectMode  fantasy.ObjectMode
	client      *transport.Client
	tokenSource oauth2.TokenSource
}

// LanguageModel implements fantasy.Provider.
func (a *provider) LanguageModel(ctx context.Context, modelID string) (fantasy.LanguageModel, error) {
	if strings.Contains(modelID, "anthropic") || strings.Contains(modelID, "claude") {
		anthropicOpts := []anthropic.Option{
			anthropic.WithVertex(a.options.project, a.options.location),
			anthropic.WithHTTPClient(a.options.client),
			anthropic.WithSkipAuth(a.options.skipAuth),
		}
		if a.options.baseURL != "" {
			anthropicOpts = append(anthropicOpts, anthropic.WithBaseURL(a.options.baseURL))
		}
		if a.options.userAgent != "" {
			anthropicOpts = append(anthropicOpts, anthropic.WithUserAgent(a.options.userAgent))
		}
		p, err := anthropic.New(anthropicOpts...)
		if err != nil {
			return nil, err
		}
		return p.LanguageModel(ctx, modelID)
	}

	headers := make(http.Header, len(a.options.headers)+1)
	for key, value := range resolveHeaders(a.options.headers, a.options.userAgent) {
		headers.Set(key, value)
	}

	var tokenSource oauth2.TokenSource
	if a.options.backend == backendVertex {
		ts, err := tokenSourceFor(ctx, a.options.skipAuth)
		if err != nil {
			return nil, err
		}
		tokenSource = ts
	}

	objectMode := a.options.objectMode
	if objectMode == "" {
		objectMode = fantasy.ObjectModeAuto
	}

	return &languageModel{
		provider:    a.options.name,
		modelID:     modelID,
		options:     a.options,
		objectMode:  objectMode,
		tokenSource: tokenSource,
		client: transport.New(transport.Options{
			HTTPClient: a.options.client,
			Headers:    headers,
		}),
	}, nil
}

// Model implements fantasy.LanguageModel.
func (g *languageModel) Model() string {
	return g.modelID
}

// Provider implements fantasy.LanguageModel.
func (g *languageModel) Provider() string {
	return g.provider
}

// send issues a generateContent request. The body is shared between the
// Gemini Developer API and Vertex AI, which differ only in endpoint prefix and
// authentication.
func (g *languageModel) send(ctx context.Context, call fantasy.Call, body *generateContentRequest, stream bool) (*http.Response, error) {
	headers := callHeaders(call)
	switch g.options.backend {
	case backendVertex:
		tok, err := g.tokenSource.Token()
		if err != nil {
			return nil, err
		}
		if tok.AccessToken != "" {
			headers.Set("Authorization", "Bearer "+tok.AccessToken)
		}
	case backendGemini:
		if g.options.apiKey != "" {
			headers.Set("x-goog-api-key", g.options.apiKey)
		}
	}

	url, err := g.endpoint(stream)
	if err != nil {
		return nil, err
	}

	resp, err := g.client.Do(ctx, &transport.Request{
		Method:  http.MethodPost,
		URL:     url,
		Headers: headers,
		Body:    body,
	})
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= http.StatusBadRequest {
		return nil, errorFromResponse(resp)
	}
	return resp, nil
}

func (g *languageModel) endpoint(stream bool) (string, error) {
	suffix := ":generateContent"
	query := ""
	if stream {
		suffix = ":streamGenerateContent"
		query = "alt=sse"
	}

	var base, path string
	if g.options.backend == backendVertex {
		base = g.options.baseURL
		if base == "" {
			base = vertexBaseURL(g.options.location)
		}
		path = fmt.Sprintf(
			"v1beta1/projects/%s/locations/%s/publishers/google/models/%s%s",
			g.options.project,
			g.options.location,
			g.modelID,
			suffix,
		)
	} else {
		base = g.options.baseURL
		if base == "" {
			base = "https://generativelanguage.googleapis.com/"
		}
		path = "v1beta/models/" + g.modelID + suffix
	}

	u, err := url.Parse(base)
	if err != nil {
		return "", fmt.Errorf("parse google base URL: %w", err)
	}
	u = u.JoinPath(path)
	u.RawQuery = query
	return u.String(), nil
}

func vertexBaseURL(location string) string {
	switch location {
	case "global":
		return "https://aiplatform.googleapis.com/"
	case "us":
		return "https://aiplatform.us.rep.googleapis.com/"
	case "eu":
		return "https://aiplatform.eu.rep.googleapis.com/"
	default:
		return fmt.Sprintf("https://%s-aiplatform.googleapis.com/", location)
	}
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

// resolveHeaders returns a header map with the User-Agent resolved following
// the same precedence as the SDK: explicit UA, then a header-provided UA, then
// the default.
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

// ReasoningMetadata represents reasoning metadata for the Google provider.
type ReasoningMetadata struct {
	Signature string `json:"signature"`
	ToolID    string `json:"tool_id"`
}

// Options implements the ProviderOptionsData interface for ReasoningMetadata.
func (*ReasoningMetadata) Options() {}

// MarshalJSON implements custom JSON marshaling with type info for
// ReasoningMetadata.
func (m ReasoningMetadata) MarshalJSON() ([]byte, error) {
	type plain ReasoningMetadata
	return fantasy.MarshalProviderType(TypeReasoningMetadata, plain(m))
}

// UnmarshalJSON implements custom JSON unmarshaling with type info for
// ReasoningMetadata.
func (m *ReasoningMetadata) UnmarshalJSON(data []byte) error {
	type plain ReasoningMetadata
	var p plain
	if err := fantasy.UnmarshalProviderType(data, &p); err != nil {
		return err
	}
	*m = ReasoningMetadata(p)
	return nil
}

// GetReasoningMetadata extracts reasoning metadata from provider options for
// Google models.
func GetReasoningMetadata(providerOptions fantasy.ProviderOptions) *ReasoningMetadata {
	if googleOptions, ok := providerOptions[Name]; ok {
		if reasoning, ok := googleOptions.(*ReasoningMetadata); ok {
			return reasoning
		}
	}
	return nil
}

var _ fantasy.Provider = (*provider)(nil)
var _ fantasy.LanguageModel = (*languageModel)(nil)
