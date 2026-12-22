package mcp

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/oauth"
	"github.com/stretchr/testify/require"
)

// TestOAuthTokenOfServerWithDotsInName covers saving and forgetting the login
// of a server that is named after its host. Its name must not be read as
// nested config keys, or the login is not found again.
func TestOAuthTokenOfServerWithDotsInName(t *testing.T) {
	const name = "mcp.example.com"
	dir := t.TempDir()
	t.Setenv("CRUSH_GLOBAL_CONFIG", dir)
	t.Setenv("CRUSH_GLOBAL_DATA", dir)
	t.Setenv("CRUSH_DISABLE_PROVIDER_AUTO_UPDATE", "1")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "crush.json"),
		[]byte(`{"mcp": {"`+name+`": {"type": "http", "url": "http://127.0.0.1:1", "oauth": true}}}`), 0o600))
	cfg, err := config.Load(t.Context(), t.TempDir(), t.TempDir(), false)
	require.NoError(t, err)
	// Every write reloads the config from disk.
	token := func() *oauth.Token {
		require.Len(t, cfg.Config().MCP, 1)
		return cfg.Config().MCP[name].OAuthToken
	}

	store := configTokenStore{cfg, name}
	store.Save(&oauth.Token{AccessToken: "token"})
	require.Equal(t, &oauth.Token{AccessToken: "token"}, token())
	store.Remove(errors.New("rejected"))
	require.Nil(t, token())

	store.Save(&oauth.Token{AccessToken: "token"})
	clearOAuthToken(cfg, name)
	require.Nil(t, token())
}
