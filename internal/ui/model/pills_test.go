package model

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

// newTrayUI returns a chat UI with a to-do in progress and two queued
// prompts.
func newTrayUI(t *testing.T) *UI {
	t.Helper()
	u := newFrameTestUI(t)
	u.com.Workspace = &testWorkspace{cfg: &config.Config{Options: &config.Options{}}}
	u.session = &session.Session{ID: "s1", Todos: []session.Todo{
		{Content: "Read the code", Status: session.TodoStatusCompleted},
		{Content: "Build the dock", Status: session.TodoStatusInProgress},
		{Content: "Take screenshots", Status: session.TodoStatusPending},
	}}
	u.promptQueue.SetFetched([]string{"first", "second"})
	u.updateLayoutAndSize()
	return u
}

// The queued prompts are pinned right under the chat, above the to-do pill,
// which sits right above the editor; the list it opens goes under it.
func TestQueuedPromptsArePinnedAboveTheTodoPill(t *testing.T) {
	t.Parallel()
	for _, expanded := range []bool{false, true} {
		u := newTrayUI(t)
		u.pillsExpanded = expanded
		u.updateLayoutAndSize()

		lines := strippedLines(strings.Split(u.pillsView, "\n"))
		require.Len(t, lines, u.layout.pills.Dy())
		require.Equal(t, u.pillsAreaHeight(), u.layout.pills.Dy())
		require.Contains(t, lines[0], "Queued")
		require.Equal(t, "╎ first", lines[1])
		pill := len(u.queuedLines(u.layout.pills.Dx())) + 1
		require.Empty(t, lines[pill-1], "a blank row parts the prompts from the pill")
		require.Contains(t, lines[pill+1], "To-Do 1/3")
		require.Equal(t, u.layout.pills.Min.Y+pill, u.todoPillArea.Min.Y)
		if expanded {
			require.Contains(t, lines[len(lines)-1], "Take screenshots", "the list opens under the pill")
		} else {
			require.Equal(t, pill+pillHeightWithBorder, len(lines))
		}
	}
}

// The pill and its key hint open and close the to-do list; clicking a
// queued prompt does nothing, and the editor keeps the focus.
func TestClickingTheTodoPillTogglesItsList(t *testing.T) {
	t.Parallel()
	u := newTrayUI(t)
	u.focus = uiFocusEditor
	frame := u.View().Content

	queued := findPainted(t, frame, "first")
	u.Update(tea.MouseClickMsg{X: queued.X, Y: queued.Y, Button: tea.MouseLeft})
	require.False(t, u.pillsExpanded, "a queued prompt is not a button")

	hint := findPainted(t, frame, "ctrl+t open")
	u.Update(tea.MouseClickMsg{X: hint.X, Y: hint.Y, Button: tea.MouseLeft})
	require.True(t, u.pillsExpanded)
	require.Equal(t, uiFocusEditor, u.focus)

	label := findPainted(t, u.View().Content, "To-Do")
	u.Update(tea.MouseClickMsg{X: label.X, Y: label.Y, Button: tea.MouseLeft})
	require.False(t, u.pillsExpanded)
}

// The pointer lights up the pill's frame. Hovering asks for a redraw only
// when that changes, and never scrolls the chat, which only follows a
// pointer that drags.
func TestHoveringTheTodoPillLightsItsFrame(t *testing.T) {
	t.Parallel()
	u := newTrayUI(t)
	u.chat.ScrollToTop()
	offset := u.chat.RenderState()
	unlit := u.pillsView
	label := findPainted(t, u.View().Content, "To-Do")

	u.Update(tea.MouseMotionMsg{X: label.X, Y: label.Y})
	require.True(t, u.todoPillHovered)
	require.NotEqual(t, unlit, u.pillsView, "the frame lights up")
	u.View()

	hits := u.frames.hits
	u.Update(tea.MouseMotionMsg{X: label.X + 1, Y: label.Y})
	u.View()
	require.Equal(t, hits+1, u.frames.hits, "the pill stays lit without a redraw")

	u.Update(tea.MouseMotionMsg{X: 2, Y: 2})
	require.False(t, u.todoPillHovered)
	require.Equal(t, unlit, u.pillsView)
	require.Equal(t, offset, u.chat.RenderState(), "hovering does not scroll the chat")
}

// Hovering needs motion reports without a button held, which the UI asks
// for only while the pill shows and no dialog takes the pointer.
func TestTodoPillAsksForMotionReports(t *testing.T) {
	t.Parallel()
	u := newTrayUI(t)
	u.mouseEnabled = true
	require.Equal(t, tea.MouseModeAllMotion, u.View().MouseMode)

	u.dialog.OpenDialog(dialog.NewPermissions(u.com, permission.PermissionRequest{ToolName: "custom"}))
	require.Equal(t, tea.MouseModeCellMotion, u.View().MouseMode)
	u.dialog.CloseFrontDialog()

	u.session.Todos = nil
	u.updateLayoutAndSize()
	require.Equal(t, tea.MouseModeCellMotion, u.View().MouseMode, "queued prompts alone need no hover")
	require.True(t, u.todoPillArea.Empty(), "nothing is left to click")
}

// The pill's top edge fills in with the to-dos done, then the share of the
// one in progress, and keeps the pill's width.
func TestProgressEdgeFillsWithTheTodosDone(t *testing.T) {
	t.Parallel()
	sty := newTestUI().com.Styles
	todos := []session.Todo{
		{Status: session.TodoStatusCompleted},
		{Status: session.TodoStatusInProgress},
		{Status: session.TodoStatusPending},
		{Status: session.TodoStatusPending},
	}
	for _, glow := range []int{-1, 0, 7} {
		edge := ansi.Strip(progressEdge(todos, 42, glow, sty.Pills.Focused, sty))
		require.Equal(t, 42, ansi.StringWidth(edge))
		require.Equal(t, "╭"+strings.Repeat(progressFill, 20)+strings.Repeat("─", 20)+"╮", edge)
	}
	require.NotEqual(t,
		progressEdge(todos, 42, 0, sty.Pills.Focused, sty),
		progressEdge(todos, 42, 1, sty.Pills.Focused, sty),
		"the light moves along the to-do in progress")

	none := []session.Todo{{Status: session.TodoStatusPending}}
	require.Equal(t, "╭"+strings.Repeat("─", 8)+"╮", ansi.Strip(progressEdge(none, 10, 0, sty.Pills.Focused, sty)))
}
