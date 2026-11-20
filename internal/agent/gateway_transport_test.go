package agent

import (
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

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

func TestBuildAnthropicProviderWithTokenPreservesEnvAPIKey(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "sk-real-env-key")

	var gotAPIKey, gotAuth string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAPIKey = r.Header.Get("X-Api-Key")
		gotAuth = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	store := config.NewTestStore(&config.Config{Options: &config.Options{}})
	c := &coordinator{cfg: store}

	headers := map[string]string{}
	p, err := c.buildAnthropicProvider(server.URL, "", headers, "custom-sub", false, false, false, &oauth.Token{AccessToken: "oauth-tok"}, nil)
	require.NoError(t, err)
	require.NotNil(t, p)
	require.Equal(t, "sk-real-env-key", os.Getenv("ANTHROPIC_API_KEY"))

	// Verify the stripping transport removes X-Api-Key without mutating the caller's request.
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL, nil)
	require.NoError(t, err)
	req.Header.Set("X-Api-Key", "sk-real-env-key")
	req.Header.Set("Authorization", "Bearer oauth-tok")
	resp, err := (stripAPIKeyTransport{}).RoundTrip(req)
	require.NoError(t, err)
	resp.Body.Close()
	require.Empty(t, gotAPIKey)
	require.Equal(t, "Bearer oauth-tok", gotAuth)
	require.Equal(t, "sk-real-env-key", req.Header.Get("X-Api-Key"))
}
