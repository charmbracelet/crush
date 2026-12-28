package agent

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"charm.land/catwalk/v3/pkg/catwalk"
	"charm.land/fantasy/v2"
	"charm.land/fantasy/v2/adapters/azure"
	"charm.land/fantasy/v2/adapters/bedrock"
	"charm.land/fantasy/v2/adapters/bedrock/awsauth"
	"charm.land/fantasy/v2/adapters/codex"
	fantasyhyper "charm.land/fantasy/v2/adapters/hyper"
	"charm.land/fantasy/v2/adapters/openrouter"
	"charm.land/fantasy/v2/adapters/vercel"
	"charm.land/fantasy/v2/adapters/vertex"
	"charm.land/fantasy/v2/adapters/vertex/googleauth"
	"charm.land/fantasy/v2/api/chatcompletions"
	"charm.land/fantasy/v2/api/generatecontent"
	"charm.land/fantasy/v2/api/messages"
	"charm.land/fantasy/v2/api/responses"
	"charm.land/fantasy/v2/transport"
	"charm.land/fantasy/v2/transport/brotli"
	"github.com/charmbracelet/crush/internal/agent/hyper"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/discover"
	"github.com/charmbracelet/crush/internal/event"
	"github.com/charmbracelet/crush/internal/gateway"
	"github.com/charmbracelet/crush/internal/httpx"
	"github.com/charmbracelet/crush/internal/log"
	"github.com/charmbracelet/crush/internal/oauth"
	"github.com/charmbracelet/crush/internal/oauth/copilot"
	openaioauth "github.com/charmbracelet/crush/internal/oauth/openai"
)

// headerFor installs configured headers and the default user agent.
func headerFor(headers map[string]string) http.Header {
	h := make(http.Header, len(headers)+1)
	for k, v := range headers {
		h.Set(k, v)
	}
	if h.Get("User-Agent") == "" {
		h.Set("User-Agent", userAgent)
	}
	return h
}

// transportFor builds the HTTP transport shared by every v2 client: base URL,
// auth, default headers (the user agent included) and HTTP client.
func transportFor(baseURL string, auth transport.Authorizer, headers map[string]string, hc *http.Client) transport.Client {
	return transport.Client{BaseURL: baseURL, Auth: auth, Header: headerFor(headers), HTTP: hc}
}

// hasHeader reports whether headers sets name, in any case, to a value.
func hasHeader(headers map[string]string, name string) bool {
	for k, v := range headers {
		if v != "" && strings.EqualFold(k, name) {
			return true
		}
	}
	return false
}

// keyAuth is auth, the API key's authorizer writing the name header, unless
// headers (extra_headers) sets that header: auth runs after the headers and
// would replace the credential the user configured.
func keyAuth(headers map[string]string, name string, auth transport.Authorizer) transport.Authorizer {
	if hasHeader(headers, name) {
		return nil
	}
	return auth
}

// bearerAuth authorizes an OpenAI-style client. A login's token is the
// credential whatever extra_headers says; an API key gives way to it.
func bearerAuth(headers map[string]string, providerID, apiKey string, token *oauth.Token) transport.Authorizer {
	// HYPER_API_KEY replaces the key but leaves a stored Hyper login behind.
	if token != nil && (providerID != hyper.Name || apiKey == "" || apiKey == token.AccessToken) {
		return transport.Bearer(token.AccessToken)
	}
	return keyAuth(headers, "Authorization", transport.Bearer(apiKey))
}

// hyperAdapter is fantasy's Hyper adapter without its effort mapping: the
// level the catalog offers and the user chose goes to Hyper unchanged.
func hyperAdapter() chatcompletions.Adapter {
	adapter := fantasyhyper.Adapter()
	prepare := adapter.Prepare
	adapter.Prepare = func(ctx context.Context, call *chatcompletions.Call) error {
		effort := call.Request.ReasoningEffort
		if err := prepare(ctx, call); err != nil {
			return err
		}
		call.Request.ReasoningEffort = effort
		return nil
	}
	return adapter
}

// debugHTTPClient returns the logging HTTP client when debug logging is on.
func (c *coordinator) debugHTTPClient() *http.Client {
	if c.cfg.Config().Options.Debug {
		return log.NewHTTPClient()
	}
	return nil
}

func (c *coordinator) buildAnthropicModel(ctx context.Context, baseURL, apiKey string, headers map[string]string, providerID string, isSubAgent bool, token *oauth.Token, gw *oauth.GatewaySpec) (fantasy.Model, error) {
	var (
		hc     *http.Client
		bearer string
	)
	switch {
	case providerID == string(catwalk.InferenceProviderCopilot):
		// Copilot's Messages endpoint authenticates with a bearer token and
		// derives billing from the X-Initiator header, which the Copilot
		// client sets.
		bearer = "Bearer " + apiKey
		hc = copilot.NewClient(isSubAgent, c.cfg.Config().Options.Debug)
	case token != nil:
		// A subscription login: the OAuth access token is the credential,
		// carried as a bearer header, with no API key at all. Sending
		// x-api-key too would make the API answer 401.
		bearer = "Bearer " + token.AccessToken
	case strings.HasPrefix(apiKey, "Bearer "):
		bearer = apiKey
	case providerID == string(catwalk.InferenceProviderMiniMax) || providerID == string(catwalk.InferenceProviderMiniMaxChina):
		bearer = "Bearer " + apiKey
	}
	if hc == nil {
		hc = c.debugHTTPClient()
	}
	if gw != nil {
		gatewayToken := apiKey
		if token != nil {
			gatewayToken = token.AccessToken
		}
		adapter, err := gatewayTransport(gw, gatewayToken, c.cfg.Config().Options.Debug)
		if err != nil {
			return nil, err
		}
		hc = &http.Client{Transport: adapter}
	}
	var auth transport.Authorizer
	switch {
	case bearer != "":
		auth = transport.Header("Authorization", bearer)
	case apiKey != "":
		auth = keyAuth(headers, "x-api-key", transport.Header("x-api-key", apiKey))
	}
	tr := transportFor(baseURL, auth, headers, hc)
	if baseURL == "" {
		tr.BaseURL = messages.DefaultBaseURL
	}
	return &messages.Client{Transport: tr}, nil
}

// usesCodex reports whether a provider's requests go to the ChatGPT Codex
// backend: only OpenAI's own login does. Another provider's OAuth token
// belongs to that provider and must never leave for ChatGPT.
func usesCodex(providerID string, token *oauth.Token) bool {
	return providerID == string(catwalk.InferenceProviderOpenAI) && token != nil
}

func (c *coordinator) buildOpenAIModel(baseURL, apiKey string, headers map[string]string, providerID string, token *oauth.Token, wireType catwalk.Type) (fantasy.Model, error) {
	hc := c.debugHTTPClient()
	if usesCodex(providerID, token) {
		// ChatGPT OAuth: requests go through the Codex backend.
		h := make(map[string]string, len(headers)+2)
		for k, v := range headers {
			h[k] = v
		}
		h["originator"] = "crush"
		if token.AccountID != "" {
			h["chatgpt-account-id"] = token.AccountID
		}
		tr := transportFor(openaioauth.CodexBaseURL, transport.Bearer(token.AccessToken), h, hc)
		return &responses.Client{Transport: tr, Adapter: codex.Adapter()}, nil
	}
	auth := bearerAuth(headers, providerID, apiKey, token)
	if wireType == catwalk.TypeResponses {
		return c.buildResponsesModel(baseURL, auth, headers, hc)
	}
	tr := transportFor(cmp.Or(baseURL, "https://api.openai.com/v1"), auth, headers, hc)
	return &chatcompletions.Client{Transport: tr}, nil
}

// buildResponsesModel builds a Responses API client on baseURL.
func (c *coordinator) buildResponsesModel(baseURL string, auth transport.Authorizer, headers map[string]string, hc *http.Client) (fantasy.Model, error) {
	tr := transportFor(cmp.Or(baseURL, responses.DefaultBaseURL), auth, headers, hc)
	return &responses.Client{Transport: tr}, nil
}

// buildGatewayModel builds a chat-completions client that runs through an
// OpenRouter-style gateway adapter.
func (c *coordinator) buildGatewayModel(baseURL, apiKey string, headers map[string]string, adapter chatcompletions.Adapter) (fantasy.Model, error) {
	auth := keyAuth(headers, "Authorization", transport.Bearer(apiKey))
	tr := transportFor(baseURL, auth, headers, c.debugHTTPClient())
	return &chatcompletions.Client{Transport: tr, Adapter: adapter}, nil
}

// openrouterHeaders adds the attribution headers OpenRouter asks for.
func openrouterHeaders(headers map[string]string) map[string]string {
	if headers == nil {
		headers = map[string]string{}
	}
	if _, ok := headers["HTTP-Referer"]; !ok {
		headers["HTTP-Referer"] = "https://charm.land/crush"
	}
	if _, ok := headers["X-Title"]; !ok {
		headers["X-Title"] = "Crush"
	}
	return headers
}

func (c *coordinator) buildOpenaiCompatModel(baseURL, apiKey string, headers map[string]string, providerID string, isSubAgent bool, token *oauth.Token, wireType catwalk.Type) (fantasy.Model, error) {
	var hc *http.Client
	switch providerID {
	case string(catwalk.InferenceProviderCopilot):
		hc = copilot.NewClient(isSubAgent, c.cfg.Config().Options.Debug)
	}
	if hc == nil {
		hc = c.debugHTTPClient()
	}
	auth := bearerAuth(headers, providerID, apiKey, token)
	if wireType == catwalk.TypeResponses {
		return c.buildResponsesModel(baseURL, auth, headers, hc)
	}
	tr := transportFor(baseURL, auth, headers, hc)
	var adapter chatcompletions.Adapter
	if providerID == hyper.Name {
		// Hyper may route requests through a Prism model; the adapter
		// puts the path under /v1, so the base URL must not have it, and
		// adds the thinking switch. Compressed requests use brotli.
		tr.BaseURL = strings.TrimSuffix(strings.TrimRight(baseURL, "/"), "/v1")
		adapter = hyperAdapter()
		tr.Compress = transport.Chain(brotli.Compressor{}, &transport.Gzip{})
	}
	return &chatcompletions.Client{Transport: tr, Adapter: adapter}, nil
}

func (c *coordinator) buildAzureModel(baseURL, apiKey string, headers map[string]string, modelID string) (fantasy.Model, error) {
	auth := keyAuth(headers, "Api-Key", azure.APIKey(apiKey))
	if isAzureResponsesModel(modelID) {
		client := azure.NewResponses(baseURL, auth)
		c.configureClient(&client.Transport, headers)
		return client, nil
	}
	client := azure.NewChatCompletions(baseURL, auth)
	c.configureClient(&client.Transport, headers)
	return client, nil
}

func (c *coordinator) buildBedrockModel(_ context.Context, apiKey string, headers map[string]string, providerID string) (fantasy.Model, error) {
	region := "us-east-1"
	if providerID == string(catwalk.InferenceProviderBedrockEurope) {
		region = "eu-west-1"
	}
	auth := awsauth.Lazy(awsauth.Config{Region: region, APIKey: apiKey})
	client := bedrock.NewMessages(region, auth)
	c.configureClient(&client.Transport, headers)
	return client, nil
}

// geminiVersion matches a base URL that already ends in an API version.
var geminiVersion = regexp.MustCompile(`/v\d+(?:(?:alpha|beta)\d*)?$`)

// geminiBaseURL adds the API version to a configured Gemini endpoint, which is
// usually given as the bare host.
func geminiBaseURL(baseURL string) string {
	baseURL = strings.TrimRight(baseURL, "/")
	if geminiVersion.MatchString(baseURL) {
		return baseURL
	}
	return baseURL + "/v1beta"
}

func (c *coordinator) buildGoogleModel(baseURL, apiKey string, headers map[string]string, providerCfg config.ProviderConfig) (fantasy.Model, error) {
	client := generatecontent.New(apiKey)
	client.Transport.Auth = keyAuth(headers, "x-goog-api-key", client.Transport.Auth)
	if baseURL != "" {
		client.Transport.BaseURL = geminiBaseURL(baseURL)
	}
	hc := c.debugHTTPClient()
	if providerCfg.Gateway != nil {
		token := apiKey
		if providerCfg.OAuthToken != nil {
			token = providerCfg.OAuthToken.AccessToken
		}
		adapter, err := gatewayTransport(providerCfg.Gateway, token, c.cfg.Config().Options.Debug)
		if err != nil {
			return nil, err
		}
		hc = &http.Client{Transport: adapter}
	}
	if hc != nil {
		client.Transport.HTTP = hc
	}
	client.Transport.Header = headerFor(headers)
	return client, nil
}

func (c *coordinator) buildGoogleVertexModel(ctx context.Context, headers map[string]string, options map[string]string, modelID string) (fantasy.Model, error) {
	auth := googleauth.Lazy(ctx)
	project := options["project"]
	if project == "" {
		var err error
		project, err = auth.Project(ctx)
		if err != nil {
			return nil, err
		}
	}
	location := options["location"]
	if isClaudeModelID(modelID) {
		client := vertex.NewMessages(project, location, auth)
		c.configureClient(&client.Transport, headers)
		return client, nil
	}
	client := vertex.NewGenerateContent(project, location, auth)
	c.configureClient(&client.Transport, headers)
	return client, nil
}

// isClaudeModelID reports whether a Vertex model id names a Claude model,
// which speaks the Messages API rather than generateContent.
func isClaudeModelID(id string) bool {
	lower := strings.ToLower(id)
	return strings.Contains(lower, "claude") || strings.Contains(lower, "anthropic")
}

// configureClient installs headers and the debug HTTP client on a client
// built by an adapter constructor.
func (c *coordinator) configureClient(tr *transport.Client, headers map[string]string) {
	if hc := c.debugHTTPClient(); hc != nil {
		tr.HTTP = hc
	}
	tr.Header = headerFor(headers)
}

// gatewayTransport puts the adapter under the HTTP client so it sees the
// requests the SDK built, on an HTTP/1.1 base when the gateway pins it.
func gatewayTransport(gw *oauth.GatewaySpec, token string, debug bool) (*gateway.Adapter, error) {
	base := http.DefaultTransport
	if gw.HTTP1 {
		base = httpx.HTTP1Transport()
	}
	if debug {
		base = &log.HTTPRoundTripLogger{Transport: base}
	}
	return gateway.New(gw, token, base)
}

func (c *coordinator) isAnthropicThinking(model config.SelectedModel) bool {
	if model.Think {
		return true
	}
	if model.ProviderOptions != nil {
		if v, ok := model.ProviderOptions["thinking"]; ok && v != nil {
			return true
		}
		if v, ok := model.ProviderOptions["effort"]; ok && v != nil {
			return true
		}
	}
	return false
}

func (c *coordinator) buildProvider(ctx context.Context, providerCfg config.ProviderConfig, model config.SelectedModel, isSubAgent bool, wireType catwalk.Type) (fantasy.Model, error) {
	wireType = config.NormalizeProviderType(wireType)
	headers := make(map[string]string, len(providerCfg.ExtraHeaders)+2)
	for k, v := range providerCfg.ExtraHeaders {
		headers[k] = v
	}

	// handle special headers for anthropic
	if wireType == catwalk.TypeMessages && c.isAnthropicThinking(model) {
		headers["anthropic-beta"] = strings.TrimPrefix(headers["anthropic-beta"]+",", ",") + "interleaved-thinking-2025-05-14"
	}

	apiKey, _ := c.cfg.Resolve(providerCfg.APIKey)
	baseURL, _ := c.cfg.Resolve(providerCfg.BaseURL)
	modelID := model.Model

	// OpenAI is the one provider whose client is chosen by ID regardless of
	// the model's wire type; everything else routes through servingProvider.
	if providerCfg.ID == string(catwalk.InferenceProviderOpenAI) {
		return c.buildOpenAIModel(baseURL, apiKey, headers, providerCfg.ID, providerCfg.OAuthToken, wireType)
	}

	switch servingProvider(providerCfg, catwalk.Model{ID: modelID, Type: wireType}) {
	case apiBedrock:
		return c.buildBedrockModel(ctx, apiKey, headers, providerCfg.ID)
	case apiAzure:
		return c.buildAzureModel(baseURL, apiKey, headers, modelID)
	case apiGoogle:
		if providerCfg.ID == string(catwalk.InferenceProviderVertexAI) {
			return c.buildGoogleVertexModel(ctx, headers, providerCfg.ExtraParams, modelID)
		}
		return c.buildGoogleModel(baseURL, apiKey, headers, providerCfg)
	case apiOpenRouter:
		return c.buildGatewayModel(openrouter.DefaultBaseURL, apiKey, openrouterHeaders(headers), openrouter.Adapter(nil))
	case apiVercel:
		return c.buildGatewayModel(vercel.DefaultBaseURL, apiKey, headers, vercel.Adapter(nil))
	case apiAnthropic:
		var token *oauth.Token
		if isGatewayProvider(providerCfg.ID) {
			// Messages models on the OpenCode gateways are served at the
			// endpoint root, without the /v1 prefix the other APIs use.
			baseURL = strings.TrimSuffix(baseURL, "/v1")
		} else if providerCfg.UsesOAuth() {
			// A provider that declares its own OAuth flow authenticates with
			// the login's bearer token rather than an API key.
			token = providerCfg.OAuthToken
		}
		return c.buildAnthropicModel(ctx, baseURL, apiKey, headers, providerCfg.ID, isSubAgent, token, providerCfg.Gateway)
	case apiOpenAI:
		if isGatewayProvider(providerCfg.ID) {
			return c.buildOpenaiCompatModel(baseURL, apiKey, headers, providerCfg.ID, isSubAgent, providerCfg.OAuthToken, wireType)
		}
		return c.buildOpenAIModel(baseURL, apiKey, headers, providerCfg.ID, providerCfg.OAuthToken, wireType)
	case apiHyper:
		switch wireType {
		case catwalk.TypeMessages:
			var token *oauth.Token
			if providerCfg.UsesOAuth() {
				token = providerCfg.OAuthToken
			}
			return c.buildAnthropicModel(ctx, baseURL, apiKey, headers, providerCfg.ID, isSubAgent, token, providerCfg.Gateway)
		case catwalk.TypeResponses:
			return c.buildOpenAIModel(baseURL, apiKey, headers, providerCfg.ID, providerCfg.OAuthToken, wireType)
		}
		// Hyper speaks chat completions; its adapter maps paths and settings.
		headers["x-crush-id"] = event.GetID()
		return c.buildOpenaiCompatModel(hyper.BaseURL(), apiKey, headers, providerCfg.ID, isSubAgent, providerCfg.OAuthToken, wireType)
	default:
		// Known custom providers (litellm, llamacpp, lmstudio, ollama, omlx)
		// are openai-compat under the hood, and Hyper's own type speaks chat
		// completions.
		if wireType != catwalk.TypeCompletions && wireType != catwalk.Type(hyper.Name) &&
			!discover.IsKnownCustomProvider(string(providerCfg.Type)) {
			return nil, fmt.Errorf("provider type not supported: %q", providerCfg.Type)
		}
		return c.buildOpenaiCompatModel(baseURL, apiKey, headers, providerCfg.ID, isSubAgent, providerCfg.OAuthToken, wireType)
	}
}

// isGatewayProvider reports whether id is a gateway whose completions and
// responses endpoints live under /v1 but whose Messages endpoint does not.
func isGatewayProvider(id string) bool {
	switch id {
	case string(catwalk.InferenceProviderCopilot),
		string(catwalk.InferenceProviderOpenCodeGo),
		string(catwalk.InferenceProviderOpenCodeZen):
		return true
	}
	return false
}
