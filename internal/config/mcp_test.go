package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSetMCPServerDisabledConfigRequiresConfiguredServer(t *testing.T) {
	t.Parallel()

	store := NewTestStore(&Config{MCP: map[string]MCPConfig{"docker": {}}})
	err := store.SetMCPServerDisabledConfig(ScopeGlobal, "nope", true)
	require.ErrorContains(t, err, "not configured", "unknown servers must not create empty config entries")
}

// TestSetMCPServerDisabledConfigKeepsNamesWhole covers server names with
// characters that mean something in a config path, above all the dot.
func TestSetMCPServerDisabledConfigKeepsNamesWhole(t *testing.T) {
	for _, name := range []string{"my.server", "@scope/server", `a\b*c`} {
		t.Run(name, func(t *testing.T) {
			workDir, dataDir := isolateLoadEnv(t)
			t.Setenv("CRUSH_DISABLE_PROVIDER_AUTO_UPDATE", "1")
			resetProviderState()
			t.Cleanup(resetProviderState)

			server := MCPConfig{Type: MCPStdio, Command: "server"}
			project, err := json.Marshal(map[string]any{"mcp": MCPs{name: server}})
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(filepath.Join(workDir, "crush.json"), project, 0o600))
			store, err := Load(t.Context(), workDir, dataDir, false)
			require.NoError(t, err)

			for _, disabled := range []bool{true, false} {
				require.NoError(t, store.SetMCPServerDisabledConfig(ScopeGlobal, name, disabled))
				require.NoError(t, store.ReloadFromDisk(t.Context()))
				server.Disabled = disabled
				require.Equal(t, MCPs{name: server}, store.Config().MCP)
			}
		})
	}
}
