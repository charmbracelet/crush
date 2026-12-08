package model

import (
	"image/color"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

// newTrayUI returns a chat UI with a to-do in progress and two queued
// prompts, scrolled to the end of the transcript.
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
	u.syncQueuedItems()
	u.updateLayoutAndSize()
	u.chat.ScrollToBottom()
	return u
}

// The queued prompts end the chat, right above the to-do pill, which sits
// right above the editor; the list it opens goes under it.
func TestQueuedPromptsEndTheChatAboveTheTodoPill(t *testing.T) {
	t.Parallel()
	for _, expanded := range []bool{false, true} {
		u := newTrayUI(t)
		u.pillsExpanded = expanded
		u.updateLayoutAndSize()
		u.chat.ScrollToBottom()

		frame := u.View().Content
		second := findPainted(t, frame, "second")
		require.Less(t, findPainted(t, frame, "first").Y, second.Y)
		require.Less(t, second.Y, u.layout.pills.Min.Y, "the queued prompts sit in the chat")

		lines := strippedLines(strings.Split(u.pillsView, "\n"))
		require.Len(t, lines, u.layout.pills.Dy())
		require.Equal(t, u.pillsAreaHeight(), u.layout.pills.Dy())
		require.Contains(t, lines[1], "To-Do 1/3")
		require.Equal(t, u.layout.pills.Min.Y, u.todoPillArea.Min.Y)
		if expanded {
			require.Contains(t, lines[len(lines)-1], "Take screenshots", "the list opens under the pill")
		} else {
			require.Len(t, lines, pillHeightWithBorder)
		}
	}
}

// The pill and its key hint open and close the to-do list, and the editor
// keeps the focus. A queued prompt is part of the transcript, not a button.
func TestClickingTheTodoPillTogglesItsList(t *testing.T) {
	t.Parallel()
	u := newTrayUI(t)
	frame := u.View().Content

	queued := findPainted(t, frame, "first")
	u.Update(tea.MouseClickMsg{X: queued.X, Y: queued.Y, Button: tea.MouseLeft})
	require.False(t, u.pillsExpanded, "a queued prompt is not a button")

	u.focus = uiFocusEditor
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
// for only while the pill or a queued message's cancel button shows and no
// dialog takes the pointer.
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
	require.True(t, u.todoPillArea.Empty(), "nothing is left to click")
	require.Equal(t, tea.MouseModeAllMotion, u.View().MouseMode, "the queued messages' cancel buttons light up")

	u.promptQueue.Reset()
	u.syncQueuedItems()
	require.Equal(t, tea.MouseModeCellMotion, u.View().MouseMode, "nothing is left to light up")
}

// The pill's top edge is one line in the frame's own glyph, and the
// progress shows only in its colors: the to-dos done in a gradient, then
// the share of the one in progress with its light, then the frame's color.
func TestProgressEdgeColorsTheFrame(t *testing.T) {
	t.Parallel()
	sty := newTestUI().com.Styles
	frame := sty.Pills.Focused
	todos := []session.Todo{
		{Status: session.TodoStatusCompleted},
		{Status: session.TodoStatusInProgress},
		{Status: session.TodoStatusPending},
		{Status: session.TodoStatusPending},
	}
	for _, glow := range []int{-1, 0, 7} {
		edge := progressEdge(todos, 42, glow, frame, sty)
		require.Equal(t, "╭"+strings.Repeat("─", 40)+"╮", ansi.Strip(edge))

		fg := edgeColors(edge, 42)
		require.Equal(t, rgb8(sty.Pills.ProgressFromColor), fg[1], "the done share starts the gradient")
		require.Equal(t, rgb8(sty.Pills.ProgressToColor), fg[10], "and ends it")
		for x := 11; x <= 20; x++ {
			want := sty.Pills.ProgressActive.GetForeground()
			if glow >= 0 && x-11 == glow%10 {
				want = sty.Pills.ProgressGlow.GetForeground()
			}
			require.Equal(t, rgb8(want), fg[x], "col %d is the to-do in progress", x)
		}
		for _, x := range []int{0, 21, 40, 41} {
			require.Equal(t, rgb8(frame.GetBorderTopForeground()), fg[x], "col %d keeps the frame's color", x)
		}
	}
	require.NotEqual(t,
		progressEdge(todos, 42, 0, frame, sty),
		progressEdge(todos, 42, 1, frame, sty),
		"the light moves along the to-do in progress")

	lit := sty.Pills.Hovered
	for x, fg := range edgeColors(progressEdge(todos, 42, -1, lit, sty), 42)[11:] {
		require.Equal(t, rgb8(lit.GetBorderTopForeground()), fg, "col %d blends into the lit frame", x+11)
	}

	none := progressEdge([]session.Todo{{Status: session.TodoStatusPending}}, 10, 0, frame, sty)
	require.Equal(t, "╭"+strings.Repeat("─", 8)+"╮", ansi.Strip(none))
	for x, fg := range edgeColors(none, 10) {
		require.Equal(t, rgb8(frame.GetBorderTopForeground()), fg, "col %d keeps the frame's color", x)
	}
}

// edgeColors returns the foreground of each of the width cells of edge.
func edgeColors(edge string, width int) []color.RGBA {
	buf := uv.NewScreenBuffer(width, 1)
	uv.NewStyledString(edge).Draw(buf, buf.Bounds())
	fg := make([]color.RGBA, width)
	for x := range width {
		fg[x] = rgb8(buf.Line(0).At(x).Style.Fg)
	}
	return fg
}

// rgb8 returns c with the 8 bits per channel a terminal gets.
func rgb8(c color.Color) color.RGBA {
	return color.RGBAModel.Convert(c).(color.RGBA)
}
