package chat

import (
	"strings"
	"testing"

	"github.com/charmbracelet/crush/internal/mcpname"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/stretchr/testify/require"
)

// The arrow belongs between the server and the tool. Parsing the old
// single-underscore spelling left the server half empty, so it rendered as a
// leading arrow with the whole name, server included, as the tool.
func TestMCPToolHeaderPutsArrowBetweenServerAndTool(t *testing.T) {
	t.Parallel()

	sty := styles.CharmtonePantera()
	item := NewMCPToolMessageItem(&sty, message.ToolCall{
		ID:    "c1",
		Name:  "mcp__prickly__javascript_eval",
		Input: `{"text":"1+1"}`,
	}, nil, false)

	out := stripStyle(item.Render(120))
	require.Contains(t, out, "Prickly "+styles.ArrowRightIcon+" Javascript Eval")
	require.NotContains(t, out, styles.ArrowRightIcon+" Prickly Javascript Eval",
		"the server must not be swallowed into the tool name")
}

// Docker MCP calls get their own renderer whether they were saved under the
// legacy single-underscore name or the current one.
func TestDockerMCPToolRendersBothSpellings(t *testing.T) {
	t.Parallel()

	sty := styles.CharmtonePantera()
	for _, name := range []string{"mcp_docker_mcp-add", "mcp__docker__mcp-add"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			require.True(t, IsDockerMCPTool(name))
			item := NewToolMessageItem(&sty, "m1", message.ToolCall{
				ID:    "c1",
				Name:  name,
				Input: `{"name":"github"}`,
			}, nil, false, t.TempDir())

			out := stripStyle(item.Render(120))
			require.Contains(t, out, "Docker MCP "+styles.ArrowRightIcon+" Add")
		})
	}

	require.False(t, IsDockerMCPTool("mcp__dockerx__mcp-add"))
	// "docker." cleans to "docker", so its name is hashed and must not pass
	// for the Docker server.
	require.False(t, IsDockerMCPTool(mcpname.Tool("docker.", "mcp-add")))
	require.False(t, IsDockerMCPTool("bash"))
}

// A call canceled before its input was written has only a name to show.
func TestMCPToolWithoutInputKeepsItsName(t *testing.T) {
	t.Parallel()

	sty := styles.CharmtonePantera()
	result := &message.ToolResult{ToolCallID: "c1", IsError: true, Outcome: message.ToolResultOutcomeCancelled}
	for name, want := range map[string]string{
		"mcp__prickly__tabs_context": "Prickly " + styles.ArrowRightIcon + " Tabs Context",
		"mcp_github_get_me":          "Github " + styles.ArrowRightIcon + " Get me",
		"some_tool":                  "Some tool",
	} {
		for _, compact := range []bool{false, true} {
			item := NewToolMessageItem(&sty, "m1", message.ToolCall{ID: "c1", Name: name, Finished: true}, result, false, t.TempDir())
			item.(Compactable).SetCompact(compact)
			out := stripStyle(item.Render(120))
			require.Contains(t, strings.ToLower(out), strings.ToLower(want))
			require.NotContains(t, out, "Mcp")
		}
		require.Equal(t, strings.ToLower(want), strings.ToLower(prettifyToolName(name)))
	}
}
