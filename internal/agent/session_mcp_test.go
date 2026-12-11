package agent

import (
	"testing"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/stretchr/testify/require"
)

// TestSessionMCPToolsStayInTheirSession checks a session sees the tools of
// MCP servers added for it, alone or with other sessions, and not those
// added only for other sessions, even when a hook or an escalation note
// wraps them, as the coordinator does.
func TestSessionMCPToolsStayInTheirSession(t *testing.T) {
	t.Parallel()

	cfg := config.NewTestStore(&config.Config{})
	cfg.AddSessionMCP("mine", "session-1", config.MCPConfig{Type: config.MCPStdio, Command: "a"})
	cfg.AddSessionMCP("theirs", "session-2", config.MCPConfig{Type: config.MCPStdio, Command: "b"})
	cfg.AddSessionMCP("ours", "session-1", config.MCPConfig{Type: config.MCPStdio, Command: "c"})
	cfg.AddSessionMCP("ours", "session-2", config.MCPConfig{Type: config.MCPStdio, Command: "c"})
	a := &sessionAgent{cfg: cfg}

	toolList := []fantasy.AgentTool{
		&fakeTool{name: "view"},
		&channelTestTool{name: "mine_tool", mcpName: "mine"},
		&channelTestTool{name: "theirs_tool", mcpName: "theirs"},
		newHookedTool(&channelTestTool{name: "theirs_hooked", mcpName: "theirs"}, nil),
		&notedTool{inner: newHookedTool(&channelTestTool{name: "theirs_noted", mcpName: "theirs"}, nil)},
		&notedTool{inner: newHookedTool(&channelTestTool{name: "mine_noted", mcpName: "mine"}, nil)},
		&channelTestTool{name: "ours_tool", mcpName: "ours"},
		&channelTestTool{name: "shared_tool", mcpName: "shared"},
	}
	var names []string
	for _, tool := range withoutMCPServers(toolList, a.foreignMCPServers("session-1")) {
		names = append(names, tool.Info().Name)
	}
	require.Equal(t, []string{"view", "mine_tool", "mine_noted", "ours_tool", "shared_tool"}, names)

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
