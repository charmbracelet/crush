package chat

import (
	"os"
	"testing"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

func aliasTestConfig(raw map[string]string) *config.Config {
	providers := csync.NewMap[string, config.ProviderConfig]()
	providers.Set("opencode", config.ProviderConfig{ID: "opencode", ToolAliases: raw})
	return &config.Config{Providers: providers}
}

func TestToolAliasesForProviderResolvesDirection(t *testing.T) {
	t.Parallel()

	cfg := aliasTestConfig(map[string]string{
		"read":     "view",
		"shell":    "bash",
		"subagent": "agent_dispatch",
	})

	require.Equal(t, map[string]string{
		"view": "read",
		"bash": "shell",
	}, ToolAliasesForProvider(cfg, "opencode"),
		"real tools define the direction; pairs where both names are real are ambiguous")
}

func TestExtractMessageItemsCanonicalizesAliasTool(t *testing.T) {
	t.Parallel()

	cfg := aliasTestConfig(map[string]string{"read": "view"})
	sty := styles.CharmtonePantera()
	call := message.ToolCall{
		ID:       "c1",
		Name:     "view",
		Input:    `{"path":"/tmp/main.go","limit":250}`,
		Finished: true,
	}
	result := message.ToolResult{
		ToolCallID: "c1",
		Name:       "view",
		Content:    "<file>\n     1|package main\n     2|\n     3|func main() {}\n</file>\n",
	}
	msg := &message.Message{
		Role:     message.Assistant,
		Provider: "opencode",
		Parts:    []message.ContentPart{call},
	}

	items := ExtractMessageItems(
		&sty,
		msg,
		map[string]message.ToolResult{"c1": result},
		os.TempDir(),
		WithToolAliasesForProvider(cfg, msg.Provider),
	)
	require.Len(t, items, 1)

	tool, ok := items[0].(ToolMessageItem)
	require.True(t, ok)
	require.Equal(t, "read", tool.ToolCall().Name)

	out := ansi.Strip(tool.RawRender(120))
	require.Contains(t, out, "Read")
	require.Contains(t, out, "package main")
	require.NotContains(t, out, "View")
	require.NotContains(t, out, "<file>")

	copyText := tool.(*baseToolMessageItem).formatToolForCopy()
	require.Contains(t, copyText, "## Read Tool Call")
	require.Contains(t, copyText, "**File:**")
	require.Contains(t, copyText, "```go")
	require.NotContains(t, copyText, "## View Tool Call")
	require.NotContains(t, copyText, "**Path:**")
	require.NotContains(t, copyText, "<file>")
}
