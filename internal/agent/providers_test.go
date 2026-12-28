package agent

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"charm.land/catwalk/v3/pkg/catwalk"
	"charm.land/fantasy/v2"
	"charm.land/fantasy/v2/api/chatcompletions"
	"charm.land/fantasy/v2/api/generatecontent"
	"charm.land/fantasy/v2/api/messages"
	"charm.land/fantasy/v2/api/responses"
	"github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/oauth"
	openaioauth "github.com/charmbracelet/crush/internal/oauth/openai"
	"github.com/stretchr/testify/require"
)

// wireRequest is what a provider client put on the wire.
type wireRequest struct {
	method string
	url    string
	header http.Header
	body   map[string]any
}

// sendWire builds the client of providerCfg for model as production does and
// returns the request it sends for msgs with opts applied.
func sendWire(t *testing.T, providerCfg config.ProviderConfig, model Model, opts ProviderOptions, msgs ...fantasy.Message) wireRequest {
	t.Helper()
	c := &coordinator{cfg: config.NewTestStore(&config.Config{Options: &config.Options{}})}
	client, err := c.buildProvider(t.Context(), providerCfg, model.ModelCfg, false, model.CatwalkCfg.EffectiveType(providerCfg.Type))
	require.NoError(t, err)

	req := &fantasy.Request{
		Model:     model.ModelCfg.Model,
		MaxTokens: 8000,
		Messages:  append([]fantasy.Message{fantasy.User("hi")}, msgs...),
	}
	opts.apply(req)
	return sendRequest(t, client, req)
}

// sendRequest runs req through client, unwrapping middleware to reach its
// transport, and captures what was put on the wire.
func sendRequest(t *testing.T, client fantasy.Model, req *fantasy.Request) wireRequest {
	t.Helper()
	return captureWire(t, client, func() { _, _ = fantasy.Generate(t.Context(), client, req) })
}

// captureWire unwraps middleware to reach client's transport and captures
// what send puts on the wire.
func captureWire(t *testing.T, client fantasy.Model, send func()) wireRequest {
	t.Helper()
	wire := client
	for {
		wrapper, ok := wire.(interface{ Unwrap() fantasy.Model })
		if !ok {
			break
		}
		wire = wrapper.Unwrap()
	}
	var got wireRequest
	hc := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, err
		}
		got.method, got.url, got.header = r.Method, r.URL.String(), r.Header
		if err := json.Unmarshal(raw, &got.body); err != nil {
			return nil, err
		}
		return &http.Response{StatusCode: http.StatusBadRequest, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("{}")), Request: r}, nil
	})}
	switch client := wire.(type) {
	case *chatcompletions.Client:
		client.Transport.HTTP = hc
	case *responses.Client:
		client.Transport.HTTP = hc
	case *messages.Client:
		client.Transport.HTTP = hc
	case *generatecontent.Client:
		client.Transport.HTTP = hc
	default:
		t.Fatalf("Unexpected client %T", client)
	}

	send()
	require.NotEmpty(t, got.url, "the client sent a request")
	return got
}

func wireModel(id string, reasoning catwalk.Reasoning) Model {
	return Model{
		CatwalkCfg: catwalk.Model{ID: id, Reasoning: reasoning},
		ModelCfg:   config.SelectedModel{Model: id},
	}
}

// OpenAI and Gemini answer 400 to a body field they do not know, so
// session_id may only go to OpenRouter.
func TestSessionIDOnlyReachesOpenRouter(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name  string
		cfg   config.ProviderConfig
		model string
		want  bool
	}{
		{"openrouter", config.ProviderConfig{ID: "openrouter", Type: catwalk.TypeCompletions, APIKey: "k"}, "vendor/model", true},
		{"anthropic", config.ProviderConfig{ID: "anthropic", Type: catwalk.TypeMessages, APIKey: "k"}, "claude-sonnet-4", false},
		{"openai", config.ProviderConfig{ID: "openai", Type: catwalk.TypeResponses, APIKey: "k"}, "gpt-5", false},
		{"openai login", config.ProviderConfig{ID: "openai", Type: catwalk.TypeResponses, OAuthToken: &oauth.Token{AccessToken: "t"}}, "gpt-5", false},
		{"gemini", config.ProviderConfig{ID: "gemini", Type: catwalk.TypeCompletions, APIKey: "k"}, "gemini-3-pro", false},
		{"openai-compatible", config.ProviderConfig{ID: "custom", Type: catwalk.TypeCompletions, BaseURL: "https://llm.example/v1", APIKey: "k"}, "m", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			model := wireModel(tt.model, catwalk.Reasoning{})
			opts := getProviderOptions(model, tt.cfg)
			injectOpenrouterSessionID(&opts, tt.cfg, "session")
			body := sendWire(t, tt.cfg, model, opts).body
			if tt.want {
				require.NotEmpty(t, body["session_id"])
			} else {
				require.NotContains(t, body, "session_id")
			}
		})
	}
}

// The configured extra body must reach the client that actually serves the
// model, also where that is not the provider's usual API.
func TestExtraBodyReachesTheServingAPI(t *testing.T) {
	t.Parallel()
	extra := map[string]any{"custom_field": "value"}
	for _, tt := range []struct {
		name  string
		cfg   config.ProviderConfig
		model string
		api   string
	}{
		{"anthropic", config.ProviderConfig{ID: "anthropic", Type: catwalk.TypeMessages}, "claude-sonnet-4", messages.API},
		{"claude on vertex", config.ProviderConfig{ID: "vertexai", Type: catwalk.TypeCompletions}, "claude-sonnet-4", messages.API},
		{"gemini on vertex", config.ProviderConfig{ID: "vertexai", Type: catwalk.TypeCompletions}, "gemini-3-pro", generatecontent.API},
		{"openai login", config.ProviderConfig{ID: "openai", Type: catwalk.TypeCompletions, OAuthToken: &oauth.Token{AccessToken: "t"}}, "gpt-5", responses.API},
		{"hyper", config.ProviderConfig{ID: "hyper", Type: catwalk.TypeCompletions}, "m", chatcompletions.API},
		{"hyper messages", config.ProviderConfig{ID: "hyper", Type: catwalk.TypeMessages}, "m", messages.API},
		{"hyper responses", config.ProviderConfig{ID: "hyper", Type: catwalk.TypeResponses}, "m", responses.API},
		{"vercel", config.ProviderConfig{ID: "vercel", Type: catwalk.TypeCompletions}, "m", chatcompletions.API},
		{"local", config.ProviderConfig{ID: "local", Type: "ollama"}, "m", chatcompletions.API},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			tt.cfg.ExtraBody = extra
			opts := getProviderOptions(wireModel(tt.model, catwalk.Reasoning{}), tt.cfg)
			require.Equal(t, tt.api, opts.API)

			req := &fantasy.Request{}
			opts.apply(req)
			got := map[string]bool{}
			if o, ok := fantasy.OptionFor[*chatcompletions.Options](req); ok {
				_, got[chatcompletions.API] = o.Extra["custom_field"]
			}
			if o, ok := fantasy.OptionFor[*responses.Options](req); ok {
				_, got[responses.API] = o.Extra["custom_field"]
			}
			if o, ok := fantasy.OptionFor[*messages.Options](req); ok {
				_, got[messages.API] = o.Extra["custom_field"]
			}
			if o, ok := fantasy.OptionFor[*generatecontent.Options](req); ok {
				_, got[generatecontent.API] = o.Extra["custom_field"]
			}
			require.Equal(t, map[string]bool{tt.api: true}, got)
		})
	}
}

// Another provider's login must stay with that provider.
func TestOAuthOnlyOpenAIUsesCodex(t *testing.T) {
	t.Parallel()
	token := &oauth.Token{AccessToken: "secret", AccountID: "acct"}
	model := wireModel("m", catwalk.Reasoning{})

	custom := config.ProviderConfig{ID: "custom", Type: catwalk.TypeResponses, BaseURL: "https://llm.example/v1", OAuthToken: token}
	got := sendWire(t, custom, model, getProviderOptions(model, custom))
	require.Equal(t, "https://llm.example/v1/responses", got.url)
	require.Equal(t, "Bearer secret", got.header.Get("Authorization"))
	require.Empty(t, got.header.Get("Chatgpt-Account-Id"))

	openai := config.ProviderConfig{ID: "openai", Type: catwalk.TypeResponses, BaseURL: "https://llm.example/v1", OAuthToken: token}
	got = sendWire(t, openai, model, getProviderOptions(model, openai))
	require.True(t, strings.HasPrefix(got.url, openaioauth.CodexBaseURL), got.url)
	require.Equal(t, "acct", got.header.Get("Chatgpt-Account-Id"))
}

func TestGeminiBaseURL(t *testing.T) {
	t.Parallel()
	const host = "https://generativelanguage.googleapis.com"
	for in, want := range map[string]string{
		host:                        host + "/v1beta",
		host + "/":                  host + "/v1beta",
		host + "/v1beta":            host + "/v1beta",
		host + "/v1beta/":           host + "/v1beta",
		host + "/v1":                host + "/v1",
		host + "/v1alpha":           host + "/v1alpha",
		"https://gw.example/gemini": "https://gw.example/gemini/v1beta",
	} {
		require.Equal(t, want, geminiBaseURL(in), in)
	}

	cfg := config.ProviderConfig{ID: "gemini", Type: catwalk.TypeCompletions, BaseURL: "https://gw.example", APIKey: "k"}
	model := wireModel("gemini-3-pro", catwalk.Reasoning{})
	got := sendWire(t, cfg, model, getProviderOptions(model, cfg))
	require.True(t, strings.HasPrefix(got.url, "https://gw.example/v1beta/models/gemini-3-pro:"), got.url)
}

func TestBuildProviderRejectsUnknownType(t *testing.T) {
	t.Parallel()
	c := &coordinator{cfg: config.NewTestStore(&config.Config{Options: &config.Options{}})}
	for providerType, wantErr := range map[catwalk.Type]bool{
		"bogus":                 true,
		"":                      true,
		"ollama":                false,
		"openai-compat":         false, // A catwalk v2 name.
		catwalk.TypeCompletions: false,
	} {
		_, err := c.buildProvider(t.Context(), config.ProviderConfig{ID: "custom", Type: providerType}, config.SelectedModel{Model: "m"}, false, providerType)
		if wantErr {
			require.ErrorContains(t, err, "provider type not supported", string(providerType))
		} else {
			require.NoError(t, err, string(providerType))
		}
	}
}

// The observer keeps its small output cap, named as the model requires, and
// takes no thinking budget that would not fit under it.
func TestObserverOutputCapOnTheWire(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		cfg   config.ProviderConfig
		model Model
		field string
	}{
		{"openai reasoning model", compatProvider("custom"), wireModel("gpt-5-nano", toggleable("low", "high")), "max_completion_tokens"},
		{"openrouter reasoning model", config.ProviderConfig{ID: "openrouter", Type: catwalk.TypeCompletions, APIKey: "k"}, wireModel("openai/gpt-5-nano", toggleable("high")), "max_completion_tokens"},
		{"other chat model", compatProvider("custom"), wireModel("qwen3", catwalk.Reasoning{}), "max_tokens"},
		{"claude", config.ProviderConfig{ID: "anthropic", Type: catwalk.TypeMessages, APIKey: "k"}, wireModel("claude-haiku-4-5", toggleable()), "max_tokens"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			model := tc.model
			model.ModelCfg.Provider = tc.cfg.ID
			model.ModelCfg.Think = true
			c := &coordinator{cfg: config.NewTestStore(&config.Config{Options: &config.Options{}})}
			client, err := c.buildProvider(t.Context(), tc.cfg, model.ModelCfg, false, model.CatwalkCfg.EffectiveType(tc.cfg.Type))
			require.NoError(t, err)
			model.Model = client

			providers := csync.NewMap[string, config.ProviderConfig]()
			providers.Set(tc.cfg.ID, tc.cfg)
			sa := NewSessionAgent(SessionAgentOptions{
				MCP:    mcp.NewManager(nil),
				Models: fixedModels(model, model),
				Cfg:    config.NewTestStore(&config.Config{Options: &config.Options{}, Providers: providers}),
			}).(*sessionAgent)

			got := captureWire(t, client, func() {
				_, err := sa.askObserver(t.Context(), "session", "transcript")
				require.Error(t, err, "the capture answers 400")
			})
			require.InDelta(t, 2048, got.body[tc.field], 0)
			require.NotContains(t, got.body, "thinking")
			other := map[string]string{"max_tokens": "max_completion_tokens", "max_completion_tokens": "max_tokens"}
			require.NotContains(t, got.body, other[tc.field])
		})
	}
}

// A credential in extra_headers, as for a proxy that wants its own, must not
// be replaced by the API key, which is often a placeholder then.
func TestExtraHeadersOverrideAPIKey(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name   string
		id     string
		typ    catwalk.Type
		model  string
		header string
		sent   string // the header the API key would be sent in
		keyed  string // what it carries for the key alone
	}{
		{"completions", "custom", catwalk.TypeCompletions, "m", "Authorization", "Authorization", "Bearer dummy"},
		{"responses", "custom", catwalk.TypeResponses, "m", "Authorization", "Authorization", "Bearer dummy"},
		{"lower case", "custom", catwalk.TypeCompletions, "m", "authorization", "Authorization", "Bearer dummy"},
		{"openai completions", "openai", catwalk.TypeCompletions, "m", "Authorization", "Authorization", "Bearer dummy"},
		{"openai responses", "openai", catwalk.TypeResponses, "gpt-5", "Authorization", "Authorization", "Bearer dummy"},
		{"openrouter", "openrouter", catwalk.TypeCompletions, "vendor/model", "Authorization", "Authorization", "Bearer dummy"},
		{"messages", "anthropic", catwalk.TypeMessages, "claude-sonnet-4", "X-Api-Key", "X-Api-Key", "dummy"},
		{"azure completions", "azure", catwalk.Type("azure"), "m", "api-key", "Api-Key", "dummy"},
		{"azure responses", "azure", catwalk.Type("azure"), "gpt-5", "api-key", "Api-Key", "dummy"},
		{"gemini", "gemini", catwalk.Type("google"), "gemini-2.5-pro", "X-Goog-Api-Key", "X-Goog-Api-Key", "dummy"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cfg := config.ProviderConfig{ID: tt.id, Type: tt.typ, APIKey: "dummy", BaseURL: "https://llm.example/v1"}
			model := wireModel(tt.model, catwalk.Reasoning{})
			header := sendWire(t, cfg, model, ProviderOptions{}).header
			require.Equal(t, tt.keyed, header.Get(tt.sent), "the key alone authorizes")

			real := "REALKEY"
			if tt.sent == "Authorization" {
				real = "Bearer REAL"
			}
			cfg.ExtraHeaders = map[string]string{tt.header: real}
			header = sendWire(t, cfg, model, ProviderOptions{}).header
			require.Equal(t, []string{real}, header.Values(tt.sent))
		})
	}
}

// A subscription login's token is the credential, whatever extra_headers says.
func TestOAuthTokenBeatsExtraHeaders(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name   string
		id     string
		typ    catwalk.Type
		apiKey string // as loaded: empty, or the token a login mirrors there
		sent   string
	}{
		{"messages", "xai", catwalk.TypeMessages, "", "Bearer token"},
		{"completions", "xai", catwalk.TypeCompletions, "token", "Bearer token"},
		{"completions without a key", "xai", catwalk.TypeCompletions, "", "Bearer token"},
		{"responses", "xai", catwalk.TypeResponses, "token", "Bearer token"},
		{"responses without a key", "xai", catwalk.TypeResponses, "", "Bearer token"},
		{"gateway completions", "copilot", catwalk.TypeCompletions, "token", "Bearer token"},
		{"gateway responses", "copilot", catwalk.TypeResponses, "token", "Bearer token"},
		{"hyper completions", "hyper", catwalk.TypeCompletions, "token", "Bearer token"},
		{"hyper responses", "hyper", catwalk.TypeResponses, "token", "Bearer token"},
		// HYPER_API_KEY outranks the stored login, and as an API key it
		// gives way to extra_headers.
		{"hyper env key", "hyper", catwalk.TypeCompletions, "envkey", "Bearer STALE"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cfg := config.ProviderConfig{
				ID:           tt.id,
				Type:         tt.typ,
				BaseURL:      "https://llm.example/v1",
				APIKey:       tt.apiKey,
				Auth:         &oauth.AuthSpec{},
				OAuthToken:   &oauth.Token{AccessToken: "token"},
				ExtraHeaders: map[string]string{"Authorization": "Bearer STALE"},
			}
			header := sendWire(t, cfg, wireModel("m", catwalk.Reasoning{}), ProviderOptions{}).header
			require.Equal(t, []string{tt.sent}, header.Values("Authorization"))
		})
	}
}

// An explicitly configured API key beats a stored OAuth login on every
// provider, not just Hyper.
func TestExplicitAPIKeyBeatsStoredLogin(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		id   string
		typ  catwalk.Type
	}{
		{"hyper completions", "hyper", catwalk.TypeCompletions},
		{"xai completions", "xai", catwalk.TypeCompletions},
		{"copilot completions", "copilot", catwalk.TypeCompletions},
		{"copilot responses", "copilot", catwalk.TypeResponses},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cfg := config.ProviderConfig{
				ID:         tt.id,
				Type:       tt.typ,
				BaseURL:    "https://llm.example/v1",
				APIKey:     "PROJECT_KEY",
				OAuthToken: &oauth.Token{AccessToken: "GLOBAL_LOGIN"},
			}
			header := sendWire(t, cfg, wireModel("m", catwalk.Reasoning{}), ProviderOptions{}).header
			require.Equal(t, "Bearer PROJECT_KEY", header.Get("Authorization"))
		})
	}
}

// provider_options.thinking is consumed by requestReasoning and must not
// leak as a raw top-level field on OpenAI Responses or Gemini requests.
func TestThinkingOptionDoesNotLeakToNonAnthropicAPIs(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name  string
		id    string
		typ   catwalk.Type
		model string
	}{
		{"openai responses", "openai", catwalk.TypeResponses, "gpt-4.1"},
		{"gemini", "gemini", catwalk.Type("google"), "gemini-2.5-pro"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cfg := config.ProviderConfig{
				ID:      tt.id,
				Type:    tt.typ,
				BaseURL: "https://llm.example/v1",
				APIKey:  "k",
			}
			m := wireModel(tt.model, catwalk.Reasoning{})
			m.ModelCfg.Provider = tt.id
			m.ModelCfg.ProviderOptions = map[string]any{"thinking": map[string]any{"budget_tokens": 3000}}
			opts := buildProviderOptions(m, cfg, true)
			body := sendWire(t, cfg, m, opts).body
			require.NotContains(t, body, "thinking")
		})
	}
}
