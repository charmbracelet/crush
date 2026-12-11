package agent

import (
	"testing"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/stretchr/testify/require"
)

// TestSessionMCPToolsStayInTheirSession checks a session sees the tools of
// MCP servers added for it, and not those added for another session, even
// when a hook wraps them.
func TestSessionMCPToolsStayInTheirSession(t *testing.T) {
	t.Parallel()

	cfg := config.NewTestStore(&config.Config{})
	cfg.AddSessionMCP("mine", "session-1", config.MCPConfig{Type: config.MCPStdio, Command: "a"})
	cfg.AddSessionMCP("theirs", "session-2", config.MCPConfig{Type: config.MCPStdio, Command: "b"})
	a := &sessionAgent{cfg: cfg}

	toolList := []fantasy.AgentTool{
		&fakeTool{name: "view"},
		&channelTestTool{name: "mine_tool", mcpName: "mine"},
		&channelTestTool{name: "theirs_tool", mcpName: "theirs"},
		newHookedTool(&channelTestTool{name: "theirs_hooked", mcpName: "theirs"}, nil),
		&channelTestTool{name: "shared_tool", mcpName: "shared"},
	}
	var names []string
	for _, tool := range withoutMCPServers(toolList, a.foreignMCPServers("session-1")) {
		names = append(names, tool.Info().Name)
	}
	require.Equal(t, []string{"view", "mine_tool", "shared_tool"}, names)

	require.Equal(t, map[string]bool{"mine": true, "theirs": true}, a.foreignMCPServers("session-3"))
	require.Nil(t, (&sessionAgent{}).foreignMCPServers("session-1"))
}
