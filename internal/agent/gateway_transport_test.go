package agent

import (
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"charm.land/catwalk/v3/pkg/catwalk"
	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/httpx"
	"github.com/charmbracelet/crush/internal/log"
	"github.com/charmbracelet/crush/internal/oauth"
	"github.com/stretchr/testify/require"
)

// A gateway that pins HTTP/1.1 gets the shared HTTP/1.1 pool as its base.
func TestGatewayTransportHonoursHTTP1(t *testing.T) {
	t.Parallel()
	spec := oauth.GatewaySpec{Request: `.`, Response: `.body`}

	plain, err := gatewayTransport(&spec, "", false)
	require.NoError(t, err)
	require.Same(t, http.DefaultTransport, plain.Base)

	spec.HTTP1 = true
	pinned, err := gatewayTransport(&spec, "", false)
	require.NoError(t, err)
	require.Same(t, httpx.HTTP1Transport(), pinned.Base)

	debug, err := gatewayTransport(&spec, "", true)
	require.NoError(t, err)
	logger, ok := debug.Base.(*log.HTTPRoundTripLogger)
	require.True(t, ok)
	require.Same(t, httpx.HTTP1Transport(), logger.Transport)
}

func TestStripAPIKeyTransportClonesRequest(t *testing.T) {
	t.Parallel()
	var gotAPIKey string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAPIKey = r.Header.Get("X-Api-Key")
	}))
	defer server.Close()

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL, nil)
	require.NoError(t, err)
	req.Header.Set("X-Api-Key", "sk-key")
	resp, err := (stripAPIKeyTransport{}).RoundTrip(req)
	require.NoError(t, err)
	resp.Body.Close()
	require.Empty(t, gotAPIKey)
	require.Equal(t, "sk-key", req.Header.Get("X-Api-Key"))
}

// Building a bearer-authenticated Anthropic provider must neither clear
// ANTHROPIC_API_KEY for the whole process nor send it as x-api-key.
func TestBuildAnthropicProviderBearerPreservesEnvAPIKey(t *testing.T) {
	tests := []struct {
		name       string
		providerID string
		apiKey     string
		bearer     bool
		token      *oauth.Token
		wantAuth   string
	}{
		{"copilot", string(catwalk.InferenceProviderCopilot), "cop-tok", false, nil, "Bearer cop-tok"},
		{"managed bearer", "custom", "managed-tok", true, nil, "Bearer managed-tok"},
		{"oauth token", "custom-sub", "", false, &oauth.Token{AccessToken: "oauth-tok"}, "Bearer oauth-tok"},
		{"bearer key", "custom", "Bearer custom-tok", false, nil, "Bearer custom-tok"},
		{"minimax", string(catwalk.InferenceProviderMiniMax), "mm-tok", false, nil, "Bearer mm-tok"},
		{"minimax china", string(catwalk.InferenceProviderMiniMaxChina), "mmc-tok", false, nil, "Bearer mmc-tok"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("ANTHROPIC_API_KEY", "sk-real-env-key")

			var gotAPIKey, gotAuth string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotAPIKey = r.Header.Get("X-Api-Key")
				gotAuth = r.Header.Get("Authorization")
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"id":"msg_1","type":"message","role":"assistant","model":"m","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`))
			}))
			defer server.Close()

			store := config.NewTestStore(&config.Config{Options: &config.Options{}})
			c := &coordinator{cfg: store}

			p, err := c.buildAnthropicProvider(server.URL, tt.apiKey, map[string]string{}, tt.providerID, false, tt.bearer, false, tt.token, nil)
			require.NoError(t, err)
			require.Equal(t, "sk-real-env-key", os.Getenv("ANTHROPIC_API_KEY"))

			m, err := p.LanguageModel(t.Context(), "m")
			require.NoError(t, err)
			_, err = m.Generate(t.Context(), fantasy.Call{
				Prompt: fantasy.Prompt{fantasy.NewUserMessage("hi")},
			})
			require.NoError(t, err)
			require.Empty(t, gotAPIKey)
			require.Equal(t, tt.wantAuth, gotAuth)
			require.Equal(t, "sk-real-env-key", os.Getenv("ANTHROPIC_API_KEY"))
		})
	}
}
