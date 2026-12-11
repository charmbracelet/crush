package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// TestSessionMCPLivesInMemoryOnly checks an MCP server a front end adds for
// one session joins the config, survives a reload, is never written to
// disk, and goes away when removed.
func TestSessionMCPLivesInMemoryOnly(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "crush.json")
	t.Setenv("CRUSH_GLOBAL_CONFIG", dir)
	t.Setenv("CRUSH_GLOBAL_DATA", dir)
	resetProviderState()
	t.Cleanup(resetProviderState)

	require.NoError(t, os.WriteFile(configPath, []byte(`{"mcp": {"docker": {"type": "stdio", "command": "docker"}}}`), 0o600))
	store, err := Load(t.Context(), dir, dir, false)
	require.NoError(t, err)
	store.globalDataPath = configPath

	server := MCPConfig{Type: MCPStdio, Command: "editor-mcp"}
	store.AddSessionMCP("editor", "session-1", server)
	require.Equal(t, server, store.Config().MCP["editor"])
	require.Equal(t, SessionMCP{SessionID: "session-1", Config: server}, store.Overrides().SessionMCP["editor"])

	require.NoError(t, store.ReloadFromDisk(t.Context()))
	require.Equal(t, server, store.Config().MCP["editor"])
	require.Contains(t, store.Config().MCP, "docker")

	// A write that rewrites the whole MCP map leaves the session's server
	// out of the file.
	require.NoError(t, store.DisableDockerMCP())
	data, err := os.ReadFile(configPath)
	require.NoError(t, err)
	require.False(t, gjson.GetBytes(data, "mcp.editor").Exists(), string(data))
	require.Contains(t, store.Config().MCP, "editor")

	store.RemoveSessionMCP("editor")
	require.NotContains(t, store.Config().MCP, "editor")
	require.Empty(t, store.Overrides().SessionMCP)
	require.NoError(t, store.ReloadFromDisk(t.Context()))
	require.NotContains(t, store.Config().MCP, "editor")
}
