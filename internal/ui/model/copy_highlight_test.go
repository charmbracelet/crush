package model

import (
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/chat"
	"github.com/stretchr/testify/require"
)

func TestCopyChatHighlight(t *testing.T) {
	t.Parallel()
	selection := func(from, to int) *UI {
		u := newTestUI()
		msg := message.Message{ID: "m1", Role: message.User, Parts: []message.ContentPart{message.TextContent{Text: "alpha"}}}
		item := chat.ExtractMessageItems(u.com.Styles, &msg, nil, "")[0]
		u.chat.SetSize(60, 10)
		u.chat.SetMessages(item)
		u.chat.HandleMouseDown(from, 0)
		u.chat.HandleMouseDrag(to, 0)
		u.chat.applyHighlightRange(0, 0, item)
		u.chat.HandleMouseUp(to, 0)
		require.True(t, u.chat.HasHighlight())
		return u
	}

	u := selection(20, 30)
	require.Nil(t, u.copyChatHighlight(), "copying nothing would empty the clipboard")
	require.False(t, u.chat.HasHighlight())

	u = selection(2, 7)
	require.Equal(t, "alpha", u.chat.HighlightContent())
	require.NotNil(t, u.copyChatHighlight())
	require.True(t, u.chat.HasHighlight(), "the selection stays until the copy worked")
	u.chat.mouseDown = true
	u.Update(chatHighlightCopiedMsg{})
	require.True(t, u.chat.HasHighlight(), "a selection started since is kept")
	u.chat.mouseDown = false
	u.Update(chatHighlightCopiedMsg{})
	require.False(t, u.chat.HasHighlight())

	// A click after the release means the selection is still changing.
	u = selection(20, 30)
	u.lastClickTime = time.Now()
	u.Update(copyChatHighlightMsg{})
	require.True(t, u.chat.HasHighlight())
}
