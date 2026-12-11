package model

import (
	"strings"
	"testing"

	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/chat"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

// newVerbosityTestChat returns a chat holding one finished turn: the user
// asks, the agent thinks, says what it will do, views a file, edits it, and
// answers.
func newVerbosityTestChat(t *testing.T) *Chat {
	t.Helper()
	com := common.DefaultCommon(nil)
	ch := NewChat(com, config.ScrollbarNever)
	ch.SetSize(100, 80)

	user := &message.Message{ID: "u1", Role: message.User, Parts: []message.ContentPart{
		message.TextContent{Text: "fix the bug"},
	}}
	step := &message.Message{ID: "a1", Role: message.Assistant, Parts: []message.ContentPart{
		message.ReasoningContent{Thinking: "let me look around"},
		message.TextContent{Text: "Looking at the file."},
		message.ToolCall{ID: "t1", Name: tools.ViewToolName, Input: `{"file_path":"/a.go"}`, Finished: true},
		message.ToolCall{ID: "t2", Name: tools.EditToolName, Input: `{"file_path":"/a.go","old_string":"a","new_string":"b"}`, Finished: true},
		message.Finish{Reason: message.FinishReasonToolUse},
	}}
	results := []*message.Message{{ID: "r1", Role: message.Tool, Parts: []message.ContentPart{
		message.ToolResult{ToolCallID: "t1", Name: tools.ViewToolName, Content: "package a"},
		message.ToolResult{ToolCallID: "t2", Name: tools.EditToolName, Content: "edited"},
	}}}
	answer := &message.Message{ID: "a2", Role: message.Assistant, Parts: []message.ContentPart{
		message.ReasoningContent{Thinking: "that should do it"},
		message.TextContent{Text: "Fixed it."},
		message.Finish{Reason: message.FinishReasonEndTurn},
	}}

	resultMap := chat.BuildToolResultMap(results)
	var items []chat.MessageItem
	for _, msg := range []*message.Message{user, step, answer} {
		items = append(items, chat.ExtractMessageItems(com.Styles, msg, resultMap, "/")...)
	}
	ch.SetMessages(items...)
	for _, it := range items {
		if tool, ok := it.(chat.ToolMessageItem); ok {
			tool.SetStatus(chat.ToolStatusSuccess)
		}
	}
	return ch
}

func renderChat(ch *Chat) string {
	ch.SyncVerbosity()
	return ansi.Strip(ch.list.Render())
}

func summaries(ch *Chat) []*chat.SummaryItem {
	var out []*chat.SummaryItem
	for i := range ch.list.Len() {
		if s, ok := ch.list.ItemAt(i).(*chat.SummaryItem); ok {
			out = append(out, s)
		}
	}
	return out
}

func TestVerbosity_MaxShowsEverything(t *testing.T) {
	t.Parallel()

	ch := newVerbosityTestChat(t)
	out := renderChat(ch)
	require.Empty(t, summaries(ch))
	require.Contains(t, out, "let me look around")
	require.Contains(t, out, "View")
	require.Contains(t, out, "Edit")
	require.Contains(t, out, "Fixed it.")
}

func TestVerbosity_LowFoldsTheWorkButKeepsWhatTheAgentWrites(t *testing.T) {
	t.Parallel()

	ch := newVerbosityTestChat(t)
	ch.SetVerbosity(config.VerbosityLow)
	out := renderChat(ch)

	sums := summaries(ch)
	require.Len(t, sums, 2)
	require.Equal(t, chat.Summary{Thinking: true}, sums[0].Summary())
	require.Equal(t, chat.Summary{Thinking: true, Tools: 2, Files: 1}, sums[1].Summary())
	require.Contains(t, out, "Thinking, 2 tools used, 1 file edited")
	require.Contains(t, out, "fix the bug")
	require.Contains(t, out, "Looking at the file.", "text the agent writes between tool calls stays")
	require.Contains(t, out, "Fixed it.")
	require.NotContains(t, out, "let me look around")
	require.NotContains(t, out, "that should do it")
	require.NotContains(t, out, "/a.go")

	// Every id still resolves to its item, so live updates keep landing.
	for _, id := range []string{"u1", "a1", "t1", "t2", "a2"} {
		require.NotNil(t, ch.MessageItem(id), id)
	}

	// Expanding the summaries shows the full log.
	ch.toggleExpanded(sums[0])
	ch.toggleExpanded(sums[1])
	out = renderChat(ch)
	require.Contains(t, out, "let me look around")
	require.Equal(t, 1, strings.Count(out, "Looking at the file."))
	require.Contains(t, out, "that should do it")
	require.Contains(t, out, "/a.go")
	require.Contains(t, out, "Fixed it.")

	ch.toggleExpanded(sums[0])
	require.NotContains(t, renderChat(ch), "let me look around")
}

func TestVerbosity_MediumKeepsFileEdits(t *testing.T) {
	t.Parallel()

	ch := newVerbosityTestChat(t)
	ch.SetVerbosity(config.VerbosityMedium)
	out := renderChat(ch)

	sums := summaries(ch)
	require.Len(t, sums, 3, "the narration and the edit split the work")
	require.Equal(t, chat.Summary{Thinking: true}, sums[0].Summary())
	require.Equal(t, chat.Summary{Tools: 1}, sums[1].Summary())
	require.Equal(t, chat.Summary{Thinking: true}, sums[2].Summary())
	require.Contains(t, out, "Looking at the file.")
	require.Contains(t, out, "Edit")
	require.Contains(t, out, "Fixed it.")
	require.NotContains(t, out, "let me look around")
	require.Equal(t, 1, strings.Count(out, "/a.go"), "only the edit shows its file")

	// The thinking of a message whose text stays in view opens in the box.
	ch.toggleExpanded(sums[0])
	out = renderChat(ch)
	require.Contains(t, out, "let me look around")
	require.Equal(t, 1, strings.Count(out, "Looking at the file."))
}

func TestVerbosity_BackToMaxUnfolds(t *testing.T) {
	t.Parallel()

	ch := newVerbosityTestChat(t)
	before := renderChat(ch)
	ch.SetVerbosity(config.VerbosityLow)
	renderChat(ch)
	ch.SetVerbosity(config.VerbosityMax)
	require.Empty(t, summaries(ch))
	require.Equal(t, before, renderChat(ch))
}

func TestVerbosity_HiddenItemsAreNotSelectable(t *testing.T) {
	t.Parallel()

	ch := newVerbosityTestChat(t)
	ch.SetVerbosity(config.VerbosityLow)
	renderChat(ch)
	for i := range ch.list.Len() {
		if ch.isHidden(i) {
			require.False(t, ch.isSelectable(i))
		}
	}
	ch.SelectFirst()
	ch.SelectNext()
	_, ok := ch.list.SelectedItem().(*chat.SummaryItem)
	require.True(t, ok, "the summary follows the prompt")
}

func TestVerbosity_RunGrowsWhileStreaming(t *testing.T) {
	t.Parallel()

	ch := newVerbosityTestChat(t)
	ch.SetVerbosity(config.VerbosityLow)
	renderChat(ch)

	// A new tool call joins the turn's work after the answer: it opens a
	// run of its own, which grows as calls arrive.
	sty := ch.com.Styles
	tc := message.ToolCall{ID: "t3", Name: tools.GrepToolName, Input: `{"pattern":"x"}`}
	ch.AppendMessages(chat.NewToolMessageItem(sty, "a3", tc, nil, false, "/"))
	renderChat(ch)
	sums := summaries(ch)
	require.Len(t, sums, 3)
	require.Equal(t, chat.Summary{Tools: 1, Running: 1}, sums[2].Summary())

	tc4 := message.ToolCall{ID: "t4", Name: tools.LSToolName, Input: `{}`}
	ch.AppendMessages(chat.NewToolMessageItem(sty, "a3", tc4, nil, false, "/"))
	renderChat(ch)
	sums = summaries(ch)
	require.Len(t, sums, 3)
	require.Equal(t, chat.Summary{Tools: 2, Running: 2}, sums[2].Summary())
	require.NotNil(t, ch.MessageItem("t4"))
}

func TestVerbosity_ExpandedSummaryScrollsInHalfTheChat(t *testing.T) {
	t.Parallel()

	ch := newVerbosityTestChat(t)
	ch.SetSize(100, 12)
	ch.SetVerbosity(config.VerbosityLow)
	renderChat(ch)
	s := summaries(ch)[1]
	require.False(t, ch.ScrollSummaryAt(0, 0, 1), "a collapsed summary has nothing to scroll")

	ch.toggleExpanded(s)
	out := renderChat(ch)
	require.Equal(t, 1+ch.summaryBoxHeight(), len(strings.Split(s.Render(ch.list.Width()), "\n")),
		"the box is half the chat tall")
	require.Contains(t, out, "View ")

	for i := range ch.list.Len() {
		if ch.list.ItemAt(i) == s {
			ch.list.SetSelected(i)
			ch.list.ScrollToIndex(i)
		}
	}
	require.Contains(t, renderChat(ch), "Fixed it.", "the answer stays in view under the box")
	require.False(t, ch.ScrollSelectedSummary(-1), "the box is already at the top")
	moved := 0
	for ch.ScrollSelectedSummary(1) {
		moved++
		renderChat(ch)
	}
	require.Positive(t, moved, "the box scrolls down")
	out = renderChat(ch)
	require.NotContains(t, out, "View ", "the top scrolled out of the box")
	require.True(t, ch.ScrollSelectedSummary(-1), "and back up")

	// g and G jump to the ends of the box, and stay in it when repeated.
	require.True(t, ch.ScrollSelectedSummaryToEdge(false))
	require.Contains(t, renderChat(ch), "View ")
	require.True(t, ch.ScrollSelectedSummaryToEdge(false), "gg stays in the box")
	require.True(t, ch.ScrollSelectedSummaryToEdge(true))
	require.NotContains(t, renderChat(ch), "View ")
	require.False(t, ch.ScrollSelectedSummary(1), "G reached the bottom")

	require.False(t, s.HandleMouseClick(ansi.MouseLeft, 5, 3), "clicks in the box do not collapse it")
	require.True(t, s.HandleMouseClick(ansi.MouseLeft, 5, 0))
}

// expandedSummary returns ch at verbosity v with its summary number which
// expanded and selected, and the summary's rendered lines.
func expandedSummary(t *testing.T, v config.Verbosity, which int) (*Chat, *chat.SummaryItem, int, []string) {
	t.Helper()
	ch := newVerbosityTestChat(t)
	ch.SetVerbosity(v)
	renderChat(ch)
	s := summaries(ch)[which]
	ch.toggleExpanded(s)
	renderChat(ch)
	idx := -1
	for i := range ch.list.Len() {
		if ch.list.ItemAt(i) == s {
			idx = i
		}
	}
	ch.list.SetSelected(idx)
	return ch, s, idx, strings.Split(ansi.Strip(s.Render(ch.list.Width())), "\n")
}

func lineWith(t *testing.T, lines []string, text string) int {
	t.Helper()
	for i, l := range lines {
		if strings.Contains(l, text) {
			return i
		}
	}
	t.Fatalf("no line with %q", text)
	return -1
}

func TestVerbosity_TextInTheBoxCanBeCopied(t *testing.T) {
	t.Parallel()

	ch, _, idx, lines := expandedSummary(t, config.VerbosityLow, 0)
	y := lineWith(t, lines, "let me look around")
	ch.mouseDownItem, ch.mouseDownX, ch.mouseDownY = idx, 0, y
	ch.mouseDragItem, ch.mouseDragX, ch.mouseDragY = idx, ch.list.Width(), y+2
	out := renderChat(ch)
	require.Contains(t, out, "let me look around")

	text := ch.HighlightContent()
	require.Contains(t, text, "let me look around")
	require.NotContains(t, text, "│", "the box's rule is not copied")
	require.True(t, strings.HasPrefix(text, "let me look around"), "the box's indent is not copied: %q", text)
}

func TestVerbosity_ClicksInTheBoxReachItsItems(t *testing.T) {
	t.Parallel()

	ch, s, _, lines := expandedSummary(t, config.VerbosityLow, 1)
	tool := ch.MessageItem("t1")
	before := tool.Version()
	require.False(t, s.HandleMouseClick(ansi.MouseLeft, 5, lineWith(t, lines, "View")),
		"the summary stays open")
	require.True(t, s.Expanded())
	require.NotEqual(t, before, tool.Version(), "the click expanded the tool")

	ch, s, _, lines = expandedSummary(t, config.VerbosityMedium, 0)
	step := ch.MessageItem("a1")
	before = step.Version()
	require.False(t, s.HandleMouseClick(ansi.MouseLeft, 5, lineWith(t, lines, "let me look around")))
	require.NotEqual(t, before, step.Version(), "the click expanded the thinking")
}

func TestVerbosity_SummaryKeepsTheSpinnerOfAFoldedCall(t *testing.T) {
	t.Parallel()

	ch := newVerbosityTestChat(t)
	ch.SetVerbosity(config.VerbosityLow)
	renderChat(ch)

	tc := message.ToolCall{ID: "t3", Name: tools.GrepToolName, Input: `{"pattern":"x"}`}
	tool := chat.NewToolMessageItem(ch.com.Styles, "a3", tc, nil, false, "/")
	ch.AppendMessages(tool)
	before := renderChat(ch)
	s := summaries(ch)[2]
	require.True(t, s.Spinning(), "the folded call is running")
	lines := func() int { return len(strings.Split(s.Render(ch.list.Width()), "\n")) }
	require.Equal(t, 3, lines(), "the spinner sits under the summary line")

	// Expanded, the call shows its own spinner in the box.
	ch.toggleExpanded(s)
	renderChat(ch)
	require.Equal(t, 1+len(strings.Split(ansi.Strip(tool.Render(ch.list.Width()-5)), "\n")), lines(),
		"no second spinner while the call is in view")
	ch.toggleExpanded(s)

	tool.SetResult(&message.ToolResult{ToolCallID: "t3", Name: tools.GrepToolName, Content: "none"})
	after := renderChat(ch)
	require.False(t, s.Spinning())
	require.Equal(t, 1, lines(), "the spinner goes once the call is done")
	require.Less(t, strings.Count(after, "\n"), strings.Count(before, "\n"), "the chat drops the spinner too")
}
