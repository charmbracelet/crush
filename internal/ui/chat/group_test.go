package chat

import (
	"testing"

	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

func explorationRead(sty *styles.Styles, messageID, id string, result *message.ToolResult) ToolMessageItem {
	return NewToolMessageItem(sty, messageID, message.ToolCall{
		ID:       id,
		Name:     tools.ReadToolName,
		Input:    `{"path":"file.go"}`,
		Finished: true,
	}, result, false, "")
}

func explorationGlob(sty *styles.Styles, messageID, id string, result *message.ToolResult) ToolMessageItem {
	return NewToolMessageItem(sty, messageID, message.ToolCall{
		ID:       id,
		Name:     tools.GlobToolName,
		Input:    `{"pattern":"*.go"}`,
		Finished: true,
	}, result, false, "")
}

func TestExplorationGroupItemRunningAndCompletedLabels(t *testing.T) {
	t.Parallel()
	sty := styles.CharmtonePantera()

	running := NewExplorationGroupItem(&sty, explorationRead(&sty, "m1", "r1", nil))
	out := ansi.Strip(running.RawRender(120))
	require.Contains(t, out, "Exploring:")
	require.Contains(t, out, "1 read")

	completedRead := explorationRead(&sty, "m1", "r2", &message.ToolResult{
		ToolCallID: "r2",
		Name:       tools.ReadToolName,
		Content:    "done",
	})
	completed := NewExplorationGroupItem(&sty, completedRead)
	out = ansi.Strip(completed.RawRender(120))
	require.Contains(t, out, "Explored:")
	require.Contains(t, out, "1 read")
	require.NotContains(t, out, "Exploring:")
}

func TestExplorationGroupItemCountsArePluralized(t *testing.T) {
	t.Parallel()
	sty := styles.CharmtonePantera()

	group := NewExplorationGroupItem(&sty, explorationRead(&sty, "m1", "r1", nil))
	group.AddNestedTool(explorationRead(&sty, "m1", "r2", nil))
	group.AddNestedTool(explorationRead(&sty, "m1", "r3", nil))
	group.AddNestedTool(explorationGlob(&sty, "m1", "g1", nil))
	group.AddNestedTool(NewToolMessageItem(&sty, "m1", message.ToolCall{
		ID:       "g2",
		Name:     tools.GrepToolName,
		Input:    `{"pattern":"foo"}`,
		Finished: true,
	}, nil, false, ""))

	out := ansi.Strip(group.RawRender(120))
	require.Contains(t, out, "3 reads")
	require.Contains(t, out, "2 searches")
	require.NotContains(t, out, "1 read")
	require.NotContains(t, out, "1 search")
}

func TestExplorationGroupItemExpandedShowsCompactChildren(t *testing.T) {
	t.Parallel()
	sty := styles.CharmtonePantera()

	read := explorationRead(&sty, "m1", "r1", &message.ToolResult{
		ToolCallID: "r1",
		Name:       tools.ReadToolName,
		Content:    "unique-read-body.go",
	})
	glob := explorationGlob(&sty, "m1", "g1", &message.ToolResult{
		ToolCallID: "g1",
		Name:       tools.GlobToolName,
		Content:    "unique-glob-body.go",
	})
	group := NewExplorationGroupItem(&sty, read)
	group.AddNestedTool(glob)

	collapsed := ansi.Strip(group.RawRender(120))
	require.NotContains(t, collapsed, "unique-read-body.go")
	require.NotContains(t, collapsed, "unique-glob-body.go")

	group.ToggleExpanded()
	expanded := ansi.Strip(group.RawRender(120))
	require.Contains(t, expanded, "Read")
	require.Contains(t, expanded, "Glob")
	require.Contains(t, expanded, `"*.go"`)
	require.NotContains(t, expanded, "unique-read-body.go")
	require.NotContains(t, expanded, "unique-glob-body.go")
}

func TestExplorationGroupItemExpandedFailedChildShowsOnlyError(t *testing.T) {
	t.Parallel()
	sty := styles.CharmtonePantera()

	read := explorationRead(&sty, "m1", "r1", &message.ToolResult{
		ToolCallID: "r1",
		Name:       tools.ReadToolName,
		Content:    "permission denied: unique-error",
		IsError:    true,
	})
	group := NewExplorationGroupItem(&sty, read)
	group.ToggleExpanded()

	expanded := ansi.Strip(group.RawRender(120))
	require.Contains(t, expanded, "unique-error")
	require.Contains(t, expanded, "Read")
}

func TestExplorationGroupItemExpandedCountsReadsAndSearches(t *testing.T) {
	t.Parallel()
	sty := styles.CharmtonePantera()

	ok := func(id, name string) *message.ToolResult {
		return &message.ToolResult{ToolCallID: id, Name: name, Content: "done"}
	}
	group := NewExplorationGroupItem(&sty, explorationRead(&sty, "m1", "r1", ok("r1", tools.ReadToolName)))
	group.AddNestedTool(explorationRead(&sty, "m1", "r2", ok("r2", tools.ReadToolName)))
	group.AddNestedTool(NewToolMessageItem(&sty, "m1", message.ToolCall{
		ID:       "s1",
		Name:     tools.GrepToolName,
		Input:    `{"pattern":"foo"}`,
		Finished: true,
	}, ok("s1", tools.GrepToolName), false, ""))

	out := ansi.Strip(group.RawRender(120))
	require.Contains(t, out, "Explored: 2 reads, 1 search")
}

func TestGroupMessageItemsLeavesLoneExplorationCallAlone(t *testing.T) {
	t.Parallel()
	sty := styles.CharmtonePantera()

	items := GroupMessageItems(&sty, []MessageItem{
		explorationRead(&sty, "m1", "r1", nil),
		NewToolMessageItem(&sty, "m1", message.ToolCall{
			ID: "e1", Name: tools.EditToolName, Input: `{"file_path":"f","old_string":"a","new_string":"b"}`, Finished: true,
		}, nil, false, ""),
		explorationGlob(&sty, "m1", "g1", nil),
	})
	require.Len(t, items, 3)
	for i, item := range items {
		_, isGroup := item.(*ExplorationGroupItem)
		require.False(t, isGroup, "item %d should stay individual", i)
	}
	require.Equal(t, tools.ReadToolName, items[0].(ToolMessageItem).ToolCall().Name)
	require.Equal(t, tools.EditToolName, items[1].(ToolMessageItem).ToolCall().Name)
	require.Equal(t, tools.GlobToolName, items[2].(ToolMessageItem).ToolCall().Name)

	grouped := GroupMessageItems(&sty, []MessageItem{
		explorationRead(&sty, "m1", "r1", nil),
		explorationRead(&sty, "m1", "r2", nil),
	})
	require.Len(t, grouped, 1)
	require.IsType(t, &ExplorationGroupItem{}, grouped[0])
}

func TestExplorationGroupItemNarrowWidthDoesNotPanic(t *testing.T) {
	t.Parallel()
	sty := styles.CharmtonePantera()

	group := NewExplorationGroupItem(&sty, explorationRead(&sty, "m1", "r1", nil))
	group.AddNestedTool(explorationGlob(&sty, "m1", "g1", nil))
	group.ToggleExpanded()

	for _, width := range []int{0, 1, 3, 8} {
		require.NotPanics(t, func() {
			_ = group.Render(width)
		}, "width %d", width)
	}
}
