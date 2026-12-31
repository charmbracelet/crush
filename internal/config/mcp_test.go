package config

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/charmbracelet/crush/internal/oauth"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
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
		"only a client left":   {`{"mcp":{"my.server":{"oauth_token":{"client":{"client_id":"c"}}}}}`, `{"mcp":{"my.server":{"oauth_token":{"client":{"client_id":"c"}}}}}`, ""},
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

func TestLoadPrunesLeftoverMCPs(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("CRUSH_GLOBAL_CONFIG", filepath.Join(root, "config"))
	t.Setenv("CRUSH_GLOBAL_DATA", filepath.Join(root, "data"))
	workingDir := filepath.Join(root, "work")
	workspacePath := filepath.Join(workingDir, ".crush", "crush.json")
	for path, content := range map[string]string{
		GlobalConfigData(): `{"mcp":{
			"empty":{},
			"orphaned-token":{"oauth_token":{"access_token":"stale"}},
			"orphaned-toggle":{"disabled":true},
			"missing-type":{"command":"npx"},
			"only-args":{"args":["server"]},
			"signed-in":{"oauth_token":{"access_token":"live"}},
			"turned-off":{"disabled":true}
		}}`,
		workspacePath: `{"mcp":{
			"signed-in":{"type":"http","url":"https://a.example/mcp","oauth":true},
			"turned-off":{"type":"http","url":"https://b.example/mcp"}
		}}`,
	} {
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	}

	check := func(cfg *Config) {
		t.Helper()
		// Broken entries survive so their errors reach the user.
		require.ElementsMatch(t, []string{"missing-type", "only-args", "signed-in", "turned-off"}, slices.Collect(maps.Keys(cfg.MCP)))
		require.NotNil(t, cfg.MCP["signed-in"].OAuthToken)
		require.Equal(t, "live", cfg.MCP["signed-in"].OAuthToken.AccessToken)
		require.True(t, cfg.MCP["turned-off"].Disabled)
	}

	store, err := Load(t.Context(), workingDir, "", false)
	require.NoError(t, err)
	check(store.Config())

	require.NoError(t, store.ReloadFromDisk(t.Context()))
	check(store.Config())
}

// Which server a configured client belongs to outlives a rejected login.
func TestRemoveRejectedMCPTokenKeepsConfiguredClientIssuer(t *testing.T) {
	t.Parallel()

	const disk = `{"mcp":{"my.server":{"oauth_token":{"access_token":"old","refresh_token":"r","client":{"client_id":"c","client_secret":"s","token_url":"https://as.example/token","issuer":"https://as.example"}}}}}`
	for name, tt := range map[string]struct{ configured, want string }{
		"configured": {"c", `{"mcp":{"my.server":{"oauth_token":{"client":{"client_id":"c","issuer":"https://as.example"}}}}}`},
		"registered": {"", `{"mcp":{"my.server":{}}}`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "crush.json")
			require.NoError(t, os.WriteFile(path, []byte(disk), 0o600))
			store := NewTestStore(&Config{MCP: MCPs{"my.server": {OAuthClientID: tt.configured}}})
			store.globalDataPath = path

			saved, err := store.RemoveRejectedMCPToken("my.server", &oauth.Token{AccessToken: "old", RefreshToken: "r"})
			require.NoError(t, err)
			require.Nil(t, saved)
			data, err := os.ReadFile(path)
			require.NoError(t, err)
			require.JSONEq(t, tt.want, string(data))
		})
	}
}

// What is left of a rejected login must not pass for a newer one.
func TestSaveRefreshedMCPTokenAfterRejection(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "crush.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"mcp":{"srv":{"oauth_token":{"access_token":"old","refresh_token":"r","client":{"client_id":"c","issuer":"https://as.example"}}}}}`), 0o600))
	store := NewTestStore(&Config{MCP: MCPs{"srv": {OAuthClientID: "c"}}})
	store.globalDataPath = path

	old := &oauth.Token{AccessToken: "old", RefreshToken: "r"}
	_, err := store.RemoveRejectedMCPToken("srv", old)
	require.NoError(t, err)
	require.NoError(t, store.SaveRefreshedMCPToken("srv", old, &oauth.Token{AccessToken: "new"}))
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, "new", gjson.GetBytes(data, "mcp.srv.oauth_token.access_token").String())
}
