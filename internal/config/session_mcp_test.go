package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// TestSessionMCPLivesInMemoryOnly checks an MCP server a front end adds for
// its sessions joins the config, survives a reload, is never written to
// disk, and goes away once the last session using it is done with it.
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
	require.True(t, store.AddSessionMCP("editor", "session-1", server))
	require.False(t, store.AddSessionMCP("editor", "session-2", server), "the second session got a server of its own")
	require.False(t, store.AddSessionMCP("editor", "session-2", server))
	require.Equal(t, server, store.Config().MCP["editor"])
	require.Equal(t, SessionMCP{Sessions: []string{"session-1", "session-2"}, Config: server}, store.Overrides().SessionMCP["editor"])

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

	require.False(t, store.RemoveSessionMCP("editor", "session-1"), "the server went while a session still used it")
	require.Contains(t, store.Config().MCP, "editor")
	require.False(t, store.RemoveSessionMCP("editor", "session-1"))
	require.Equal(t, []string{"session-2"}, store.Overrides().SessionMCP["editor"].Sessions)

	require.True(t, store.RemoveSessionMCP("editor", "session-2"))
	require.NotContains(t, store.Config().MCP, "editor")
	require.Empty(t, store.Overrides().SessionMCP)
	require.NoError(t, store.ReloadFromDisk(t.Context()))
	require.NotContains(t, store.Config().MCP, "editor")
}
