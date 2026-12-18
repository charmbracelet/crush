package model

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/stretchr/testify/require"
)

// chatBarX is the column of the chat's scrollbar on screen.
func chatBarX(u *UI) int {
	return u.layout.main.Min.X + u.chat.list.Width()
}

func TestChatScrollbar_HoverLightsThumb(t *testing.T) {
	t.Parallel()
	u := newFrameTestUI(t)
	require.NotContains(t, u.View().Content, styles.ScrollbarLit)

	u.Update(tea.MouseMotionMsg{X: chatBarX(u), Y: u.layout.main.Min.Y + 1})
	require.Contains(t, u.View().Content, styles.ScrollbarLit, "the pointer on the bar lights the thumb")

	u.Update(tea.MouseMotionMsg{X: chatBarX(u) - 1, Y: u.layout.main.Min.Y + 1})
	require.NotContains(t, u.View().Content, styles.ScrollbarLit, "leaving the bar puts it out")
}

func TestChatScrollbar_DragScrolls(t *testing.T) {
	t.Parallel()
	u := newFrameTestUI(t)
	u.View()
	bottom := u.chat.list.Offset()
	require.Positive(t, bottom, "the chat starts at the end of its content")

	// A press on the track at the top brings the thumb there.
	top := u.layout.main.Min.Y
	u.Update(tea.MouseClickMsg{X: chatBarX(u), Y: top, Button: tea.MouseLeft})
	require.Zero(t, u.chat.list.Offset())
	require.False(t, u.chat.mouseDown, "a press on the bar selects no text")
	require.True(t, u.chat.bar.Dragging())

	u.Update(tea.MouseMotionMsg{X: chatBarX(u), Y: top + 5, Button: tea.MouseLeft})
	mid := u.chat.list.Offset()
	require.Positive(t, mid)
	require.Less(t, mid, bottom)

	// The drag goes on wherever the pointer goes.
	u.Update(tea.MouseMotionMsg{X: 0, Y: u.height, Button: tea.MouseLeft})
	require.Equal(t, bottom, u.chat.list.Offset(), "the end of the track is the end of the content")

	u.Update(tea.MouseReleaseMsg{X: 0, Y: u.height, Button: tea.MouseLeft})
	require.False(t, u.chat.bar.Dragging())
	require.False(t, u.chat.bar.Hovered(), "let go off the bar, it is no longer lit")
}

func TestChatScrollbar_HoverKeepsAutoHiddenBarShown(t *testing.T) {
	t.Parallel()
	u := newFrameTestUI(t)
	u.chat.scrollbarMode = config.ScrollbarDefault
	u.View()
	require.False(t, u.chat.scrollbarVisible)

	u.Update(tea.MouseMotionMsg{X: chatBarX(u), Y: u.layout.main.Min.Y + 1})
	require.True(t, u.chat.scrollbarVisible, "the pointer on the bar shows it")

	u.Update(scrollbarHideMsg{seq: u.chat.scrollbarHideSeq})
	require.True(t, u.chat.scrollbarVisible, "the bar stays while the pointer is on it")

	u.Update(tea.MouseMotionMsg{X: chatBarX(u) - 1, Y: u.layout.main.Min.Y + 1})
	require.Equal(t, u.chat.scrollbarHideSeq, u.chat.scrollbarHideArmed, "leaving the bar arms its timeout")
	u.Update(scrollbarHideMsg{seq: u.chat.scrollbarHideSeq})
	require.False(t, u.chat.scrollbarVisible)
}

// TestPointerMotion_OverNothingServesLastFrame checks that the pointer
// moving over nothing that reacts to it costs no render, so that the
// terminal reporting every motion does not slow the UI down.
func TestPointerMotion_OverNothingServesLastFrame(t *testing.T) {
	t.Parallel()
	u := newFrameTestUI(t)
	first := u.View()
	hits, misses := u.frames.hits, u.frames.misses

	u.Update(tea.MouseMotionMsg{X: 5, Y: 3})
	require.Equal(t, first.Content, u.View().Content)
	require.Equal(t, hits, u.frames.hits, "the frame cache is not even asked")
	require.Equal(t, misses, u.frames.misses)

	// A change of the screen in between is drawn, not served stale.
	u.Update(tea.MouseMotionMsg{X: chatBarX(u), Y: u.layout.main.Min.Y})
	lit := u.View().Content
	require.NotEqual(t, first.Content, lit)
	u.Update(tea.MouseMotionMsg{X: chatBarX(u), Y: u.layout.main.Min.Y + 1})
	require.Equal(t, lit, u.View().Content)
	require.True(t, strings.Contains(lit, styles.ScrollbarLit))
}
