package server

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/app"
	"github.com/charmbracelet/crush/internal/backend"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/oauth"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// TestWorkspaceEndpointsRedactSecrets asserts every endpoint serving a workspace's config redacts its secrets, variable references included.
func TestWorkspaceEndpointsRedactSecrets(t *testing.T) {
	t.Parallel()

	secrets := []string{
		"sk-live-provider-key",
		"live-access-token",
		"live-refresh-token",
		"live-header-secret",
		"live-mcp-env",
		"live-mcp-header",
		"live-mcp-client-secret",
		"live-mcp-access",
	}
	cfg := &config.Config{
		Providers: csync.NewMapFrom(map[string]config.ProviderConfig{
			"openai": {
				ID:     "openai",
				APIKey: "sk-live-provider-key",
				OAuthToken: &oauth.Token{
					AccessToken:  "live-access-token",
					RefreshToken: "live-refresh-token",
				},
				ExtraHeaders: map[string]string{"X-Secret": "live-header-secret"},
			},
			"anthropic": {ID: "anthropic", APIKey: "$ANTHROPIC_API_KEY"},
		}),
		MCP: config.MCPs{
			"remote": {
				Type:              config.MCPHttp,
				Env:               map[string]string{"TOKEN": "live-mcp-env", "REF": "${MCP_TOKEN}"},
				Headers:           map[string]string{"Authorization": "live-mcp-header"},
				OAuthClientSecret: "live-mcp-client-secret",
				OAuthToken:        &oauth.Token{AccessToken: "live-mcp-access"},
			},
		},
		Options: &config.Options{DataDirectory: ".crush"},
	}

	hs, ws := newConfigServer(t, cfg)

	for _, path := range []string{
		"/v1/workspaces/" + ws.ID + "/config",
		"/v1/workspaces/" + ws.ID,
		"/v1/workspaces",
	} {
		t.Run(path, func(t *testing.T) {
			t.Parallel()
			status, body := getBody(t, hs, path)
			require.Equal(t, http.StatusOK, status)
			for _, secret := range secrets {
				require.NotContains(t, body, secret)
			}
			require.Contains(t, body, oauth.RedactedValue)
			require.NotContains(t, body, "$ANTHROPIC_API_KEY")
			require.NotContains(t, body, "${MCP_TOKEN}")

			// The server keeps working with the real credentials.
			live, ok := ws.Cfg.Config().Providers.Get("openai")
			require.True(t, ok)
			require.Equal(t, "sk-live-provider-key", live.APIKey)
			require.Equal(t, "live-access-token", live.OAuthToken.AccessToken)
			require.Equal(t, "live-mcp-env", ws.Cfg.Config().MCP["remote"].Env["TOKEN"])
		})
	}
}

// newConfigServer serves a synthetic workspace whose config store holds cfg.
func newConfigServer(t *testing.T, cfg *config.Config) (*httptest.Server, *backend.Workspace) {
	t.Helper()
	return newStoreServer(t, config.NewTestStore(cfg))
}

// newStoreServer serves a synthetic workspace backed by store.
func newStoreServer(t *testing.T, store *config.ConfigStore) (*httptest.Server, *backend.Workspace) {
	t.Helper()

	appCtx, cancel := context.WithCancel(context.Background())
	a := app.NewForTest(appCtx)
	a.MCPManager = mcp.NewManager(store)
	t.Cleanup(func() {
		cancel()
		a.ShutdownForTest()
	})

	srv := &Server{}
	srv.backend = backend.New(context.Background(), nil, "", func() {})
	srv.installHandler()
	hs := httptest.NewServer(srv.Handler())
	t.Cleanup(hs.Close)

	ws := &backend.Workspace{
		ID:   uuid.New().String(),
		Path: t.TempDir(),
		App:  a,
		Cfg:  store,
	}
	backend.SetWorkspaceShutdownFnForTest(ws, func() {})
	backend.InsertWorkspaceForTest(srv.backend, ws)
	return hs, ws
}

// getBody issues a GET against hs and returns the status and body.
func getBody(t *testing.T, hs *httptest.Server, path string) (int, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, hs.URL+path, nil)
	require.NoError(t, err)
	rsp, err := hs.Client().Do(req)
	require.NoError(t, err)
	defer rsp.Body.Close()
	body, err := io.ReadAll(rsp.Body)
	require.NoError(t, err)
	return rsp.StatusCode, string(body)
}
