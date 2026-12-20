package agent

import (
	"testing"

	fantasyagent "charm.land/fantasy/v2/agent"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/hooks"
	"github.com/stretchr/testify/require"
)

// TestSessionMCPToolsStayInTheirSession checks a session sees the tools of
// MCP servers added for it, alone or with other sessions, and not those
// added only for other sessions, even when a hook wraps them.
func TestSessionMCPToolsStayInTheirSession(t *testing.T) {
	t.Parallel()

	cfg := config.NewTestStore(&config.Config{})
	cfg.AddSessionMCP("mine", "session-1", config.MCPConfig{Type: config.MCPStdio, Command: "a"})
	cfg.AddSessionMCP("theirs", "session-2", config.MCPConfig{Type: config.MCPStdio, Command: "b"})
	cfg.AddSessionMCP("ours", "session-1", config.MCPConfig{Type: config.MCPStdio, Command: "c"})
	cfg.AddSessionMCP("ours", "session-2", config.MCPConfig{Type: config.MCPStdio, Command: "c"})
	a := &sessionAgent{cfg: cfg}
	dir := t.TempDir()

	toolList := []fantasyagent.Tool{
		textTool("view", "ok"),
		channelTestTool("mine_tool", "mine"),
		channelTestTool("theirs_tool", "theirs"),
		wrapToolsWithHooks([]fantasyagent.Tool{channelTestTool("theirs_hooked", "theirs")}, hooks.NewRunner(hooks.Static(nil), dir, dir))[0],
		channelTestTool("ours_tool", "ours"),
		channelTestTool("shared_tool", "shared"),
	}
	var names []string
	for _, tool := range withoutMCPServers(toolList, a.foreignMCPServers("session-1")) {
		names = append(names, tool.Name)
	}
	require.Equal(t, []string{"view", "mine_tool", "ours_tool", "shared_tool"}, names)

	require.Equal(t, map[string]bool{"mine": true}, a.foreignMCPServers("session-2"))
	require.Equal(t, map[string]bool{"mine": true, "theirs": true, "ours": true}, a.foreignMCPServers("session-3"))
	require.Nil(t, (&sessionAgent{}).foreignMCPServers("session-1"))
}

// A front end adds to a session's system prompt, or replaces it.
func TestWithSessionPrompt(t *testing.T) {
	t.Parallel()
	require.Equal(t, "base", withSessionPrompt("base", config.SessionContext{}))
	require.Equal(t, "base\n\nmore", withSessionPrompt("base", config.SessionContext{SystemPrompt: "more"}))
	require.Equal(t, "mine", withSessionPrompt("base", config.SessionContext{SystemPrompt: "mine", ReplaceSystemPrompt: true}))
}
