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
		"still rejected":       {`{"mcp":{"my.server":{"type":"http","oauth_token":{"access_token":"old","refresh_token":"r1"}}}}`, `{"mcp":{"my.server":{"type":"http"}}}`, ""},
		"replaced by a peer":   {`{"mcp":{"my.server":{"oauth_token":{"access_token":"new","refresh_token":"r2"}}}}`, `{"mcp":{"my.server":{"oauth_token":{"access_token":"new","refresh_token":"r2"}}}}`, "new"},
		"already removed":      {`{"mcp":{"my.server":{}}}`, `{"mcp":{"my.server":{}}}`, ""},
		"only access replaced": {`{"mcp":{"my.server":{"oauth_token":{"access_token":"new","refresh_token":"r1"}}}}`, `{"mcp":{"my.server":{"oauth_token":{"access_token":"new","refresh_token":"r1"}}}}`, "new"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "crush.json")
			require.NoError(t, os.WriteFile(path, []byte(tt.disk), 0o600))
			store := NewTestStore(&Config{})
			store.globalDataPath = path

			saved, err := store.RemoveRejectedMCPToken("my.server", rejected)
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
