package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/charmbracelet/crush/internal/oauth"
	"github.com/stretchr/testify/require"
)

func TestSetMCPServerDisabledConfigRequiresConfiguredServer(t *testing.T) {
	t.Parallel()

	store := NewTestStore(&Config{MCP: map[string]MCPConfig{"docker": {}}})
	err := store.SetMCPServerDisabledConfig(ScopeGlobal, "nope", true)
	require.ErrorContains(t, err, "not configured", "unknown servers must not create empty config entries")
}

func TestSetMCPServerDisabledConfigHandlesDottedName(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "crush.json")
	store := NewTestStore(&Config{MCP: map[string]MCPConfig{"my.server": {}}})
	store.globalDataPath = path
	require.NoError(t, store.SetMCPServerDisabledConfig(ScopeGlobal, "my.server", true))

	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.JSONEq(t, `{"mcp":{"my.server":{"disabled":true}}}`, string(data))
}

func TestRemoveRejectedMCPToken(t *testing.T) {
	t.Parallel()

	rejected := &oauth.Token{AccessToken: "old", RefreshToken: "r1"}
	for name, tt := range map[string]struct {
		disk, want string
		newer      string
	}{
		"still rejected":       {`{"mcp":{"my.server":{"type":"http","oauth_token":{"access_token":"old","refresh_token":"r1","server_url":"https://mcp.example.com"}}}}`, `{"mcp":{"my.server":{"type":"http"}}}`, ""},
		"replaced by a peer":   {`{"mcp":{"my.server":{"oauth_token":{"access_token":"new","refresh_token":"r2","server_url":"https://mcp.example.com"}}}}`, `{"mcp":{"my.server":{"oauth_token":{"access_token":"new","refresh_token":"r2","server_url":"https://mcp.example.com"}}}}`, "new"},
		"already removed":      {`{"mcp":{"my.server":{}}}`, `{"mcp":{"my.server":{}}}`, ""},
		"only access replaced": {`{"mcp":{"my.server":{"oauth_token":{"access_token":"new","refresh_token":"r1","server_url":"https://mcp.example.com"}}}}`, `{"mcp":{"my.server":{"oauth_token":{"access_token":"new","refresh_token":"r1","server_url":"https://mcp.example.com"}}}}`, "new"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "crush.json")
			require.NoError(t, os.WriteFile(path, []byte(tt.disk), 0o600))
			store := NewTestStore(&Config{})
			store.globalDataPath = path

			saved, err := store.RemoveRejectedMCPToken("my.server", "https://mcp.example.com", rejected)
			require.NoError(t, err)
			if tt.newer == "" {
				require.Nil(t, saved)
			} else {
				require.Equal(t, tt.newer, saved.AccessToken)
			}
			data, err := os.ReadFile(path)
			require.NoError(t, err)
			require.JSONEq(t, tt.want, string(data))
		})
	}
}

// TestMCPTokensOfTheSameName covers the tokens of servers that share a name.
func TestMCPTokensOfTheSameName(t *testing.T) {
	const (
		name = "my.server"
		a    = "https://a.example.com/mcp"
		b    = "https://b.example.com/mcp"
		c    = "https://c.example.com/mcp"
	)
	workDir, dataDir := isolateLoadEnv(t)
	require.NoError(t, os.WriteFile(filepath.Join(workDir, "crush.json"), []byte(`{"options":{"disable_default_providers":true},"providers":{"p":{"type":"openai-compat","base_url":"http://localhost","api_key":"k","models":[{"id":"m"}]}},"mcp":{"my.server":{"type":"http"}}}`), 0o600))
	store, err := Load(t.Context(), workDir, dataDir, false)
	require.NoError(t, err)
	save := func(token, address string) {
		require.NoError(t, store.SaveMCPToken(name, &oauth.Token{AccessToken: token, ServerURL: address}))
	}
	requireTokens := func(want ...string) {
		t.Helper()
		var got []string
		for _, address := range []string{a, b, c} {
			token := ""
			if tok := store.MCPToken(name, address); tok != nil {
				token = tok.AccessToken
			}
			got = append(got, token)
		}
		require.Equal(t, want, got)
	}

	requireTokens("", "", "")
	save("a1", a)
	save("b1", b)
	requireTokens("a1", "b1", "")
	save("b2", b)
	save("a2", a)
	requireTokens("a2", "b2", "")

	_, err = store.RemoveRejectedMCPToken(name, a, &oauth.Token{AccessToken: "a2"})
	require.NoError(t, err)
	requireTokens("", "b2", "")
	save("b3", b)
	save("a3", a)
	requireTokens("a3", "b3", "")

	// One that an older version of Crush saved could be for any address: it is
	// not used, and stays there for that version.
	old := oauth.Token{AccessToken: "old"}
	require.NoError(t, store.SetConfigField(ScopeGlobal, MCPPath(name, "oauth_token"), old))
	requireTokens("", "b3", "")
	save("a4", a)
	requireTokens("a4", "b3", "")
	require.Equal(t, old, *store.Config().MCP[name].OAuthToken)
	_, err = store.RemoveRejectedMCPToken(name, c, &old)
	require.NoError(t, err)
	require.Equal(t, old, *store.Config().MCP[name].OAuthToken)
}
