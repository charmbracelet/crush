package chat

import (
	"fmt"
	"path/filepath"
	"testing"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/stretchr/testify/require"
)

// A plugin tool renders with its own title and summary instead of its name
// and raw JSON input. Not parallel: it swaps the package-level lookup.
func TestCustomToolRendersTitleAndSummary(t *testing.T) {
	original := CustomToolLookup
	t.Cleanup(func() { CustomToolLookup = original })
	CustomToolLookup = func(name string) (config.CustomToolConfig, bool) {
		return config.CustomToolConfig{
			Description: "GitHub",
			Actions: map[string]config.CustomToolAction{"pr_list": {
				Description: "List",
				Params:      map[string]string{"limit": "Max"},
				Title:       "List PRs",
				Summary:     `Latest {{plural .limit 20 "pull request"}}`,
			}},
		}, name == "GitHub"
	}

	sty := styles.CharmtonePantera()
	call := message.ToolCall{ID: "c1", Name: "GitHub", Input: `{"action":"pr_list","limit":"1"}`, Finished: true}
	out := stripStyle(NewGenericToolMessageItem(&sty, call, &message.ToolResult{ToolCallID: "c1", Content: "4048 fix"}, false).Render(120))
	require.Contains(t, out, "List PRs")
	require.Contains(t, out, "Latest 1 pull request")
	require.NotContains(t, out, `"action"`)

	call.Name = "other"
	out = stripStyle(NewGenericToolMessageItem(&sty, call, nil, false).Render(120))
	require.Contains(t, out, `"action"`, "tools without templates keep the plain rendering")
}

func TestGenericToolShowsWhatItPutsOutWhileRunning(t *testing.T) {
	t.Parallel()

	sty := styles.CharmtonePantera()
	call := message.ToolCall{ID: "c1", Name: "weather", Input: `{}`, Finished: true}
	item := NewGenericToolMessageItem(&sty, call, nil, false)
	require.True(t, item.(LiveOutputItem).SetLiveOutput("asking station 3"))
	require.Contains(t, stripStyle(item.Render(80)), "asking station 3")

	item.SetResult(&message.ToolResult{ToolCallID: "c1", Content: "sunny"})
	out := stripStyle(item.Render(80))
	require.Contains(t, out, "sunny")
	require.NotContains(t, out, "asking")
}

// A plugin that takes the place of a tool may have its own words for the
// calls. Without them they are drawn as ever. Not parallel: it swaps the
// package-level lookup.
func TestReplacedToolRendersWithItsOwnWords(t *testing.T) {
	original := CustomToolLookup
	t.Cleanup(func() { CustomToolLookup = original })
	CustomToolLookup = func(name string) (config.CustomToolConfig, bool) {
		return config.CustomToolConfig{Title: "SSH", Summary: "{{.command}} on prod"}, name != "view"
	}

	sty := styles.CharmtonePantera()
	dir := t.TempDir()
	render := func(name, input string) string {
		call := message.ToolCall{ID: "c1", Name: name, Input: input, Finished: true}
		return stripStyle(NewToolMessageItem(&sty, "m1", call, &message.ToolResult{ToolCallID: "c1", Content: "ok"}, false, dir).Render(80))
	}
	require.Contains(t, render("bash", `{"command":"ls"}`), "SSH ls on prod")
	require.Contains(t, render("mcp__db__query", `{"command":"ls"}`), "SSH ls on prod")
	require.Contains(t, render("view", fmt.Sprintf(`{"file_path":%q}`, filepath.Join(dir, "a.go"))), "View a.go")
}
