package agent

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"charm.land/fantasy"
	"github.com/stretchr/testify/require"
)

func TestCapToolResultsBoundsOversizedResult(t *testing.T) {
	t.Parallel()

	full := strings.Repeat("a", maxToolResultBytes) + strings.Repeat("b", 1<<20)
	inner := &fakeTool{name: "sourcegraph", resp: fantasy.NewTextResponse(full)}
	tool := capToolResults([]fantasy.AgentTool{inner}, t.TempDir())[0]

	resp, err := tool.Run(t.Context(), fantasy.ToolCall{ID: "call-1", Name: "sourcegraph"})
	require.NoError(t, err)
	require.Less(t, len(resp.Content), maxToolResultBytes+1024)
	require.True(t, strings.HasPrefix(resp.Content, strings.Repeat("a", maxToolResultBytes)))
	require.False(t, strings.Contains(resp.Content, "bb"))

	match := regexp.MustCompile(`Full output: (\S+)\]$`).FindStringSubmatch(resp.Content)
	require.Len(t, match, 2)
	spilled, err := os.ReadFile(match[1])
	require.NoError(t, err)
	require.Equal(t, full, string(spilled))
}

func TestCapToolResultsKeepsSmallResult(t *testing.T) {
	t.Parallel()

	inner := &fakeTool{name: "view", resp: fantasy.NewTextResponse("ok")}
	tool := capToolResults([]fantasy.AgentTool{inner}, t.TempDir())[0]

	resp, err := tool.Run(t.Context(), fantasy.ToolCall{ID: "call-1", Name: "view"})
	require.NoError(t, err)
	require.Equal(t, "ok", resp.Content)
	require.Equal(t, "view", tool.Info().Name)
}
