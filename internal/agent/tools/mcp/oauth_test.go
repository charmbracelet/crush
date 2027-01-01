package mcp

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"
)

// TestInitClient_RejectedToken covers a saved token the server refuses, with
// and without another Crush process having replaced it on disk since.
func TestInitClient_RejectedToken(t *testing.T) {
	const name = "my.server"
	savedConfig := func(token string) []byte {
		return fmt.Appendf(nil, `{"mcp":{%q:{"type":"http","url":"https://mcp.example","oauth":true,"oauth_token":{"access_token":%q,"refresh_token":"r"}}}}`, name, token)
	}

	for _, tt := range []struct {
		desc      string
		disk      string
		rejectAll bool
		wantState State
		wantToken string
		wantTries []string
	}{
		{"still on disk", "old", false, StateNeedsAuth, "", []string{"old"}},
		{"replaced by a peer", "new", false, StateConnected, "new", []string{"old", "new"}},
		{"replacement rejected too", "new", true, StateNeedsAuth, "", []string{"old", "new"}},
	} {
		t.Run(tt.desc, func(t *testing.T) {
			root := t.TempDir()
			for _, env := range []string{"HOME", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "CRUSH_GLOBAL_CONFIG", "CRUSH_GLOBAL_DATA"} {
				t.Setenv(env, filepath.Join(root, env))
			}
			work := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(work, "crush.json"), []byte(`{"options":{"disable_default_providers":true},"providers":{"p":{"type":"openai-compat","base_url":"http://localhost","api_key":"k","models":[{"id":"m"}]}}}`), 0o600))
			path := config.GlobalConfigData()
			require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
			require.NoError(t, os.WriteFile(path, savedConfig("old"), 0o600))
			cfg, err := config.Load(t.Context(), work, t.TempDir(), false)
			require.NoError(t, err)

			stale := cfg.Config().MCP[name]
			require.NoError(t, os.WriteFile(path, savedConfig(tt.disk), 0o600))

			var tries []string
			mgr := NewManager(cfg)
			t.Cleanup(func() { _ = mgr.Close(context.Background()) })
			mgr.newSession = func(_ context.Context, _ string, m config.MCPConfig, _ config.VariableResolver, _ bool) (*ClientSession, error) {
				tries = append(tries, m.OAuthToken.AccessToken)
				if tt.rejectAll || m.OAuthToken.AccessToken == "old" {
					return nil, &oauth2.RetrieveError{ErrorCode: "invalid_grant"}
				}
				sess, _ := liveSession(t, "a_tool")
				return sess, nil
			}

			require.NoError(t, mgr.initClient(t.Context(), name, stale, mgr.currentGen(name)))
			info, _ := mgr.GetState(name)
			require.Equal(t, tt.wantState, info.State)
			require.Equal(t, tt.wantTries, tries)

			require.NoError(t, cfg.ReloadFromDisk(t.Context()))
			saved := cfg.Config().MCP[name].OAuthToken
			if tt.wantToken == "" {
				require.Nil(t, saved)
			} else {
				require.Equal(t, tt.wantToken, saved.AccessToken)
			}
		})
	}
}
