package config

import (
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
