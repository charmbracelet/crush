package model

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

func TestArchivedNoticeSurvivesTypingUntilRestored(t *testing.T) {
	t.Parallel()
	u := newFrameTestUI(t)
	u.header = newHeader(u.com)
	u.width, u.height = 100, 28
	u.isCompact = true
	u.session = &session.Session{ID: "archived", Archived: true}
	u.focus = uiFocusEditor
	u.textarea.SetVirtualCursor(false)
	u.textarea.Focus()
	u.updateLayoutAndSize()
	require.Contains(t, ansi.Strip(u.View().Content), "ARCHIVED")
	u.Update(tea.KeyPressMsg(tea.Key{Code: 'x', Text: "x"}))
	require.Equal(t, "x", u.textarea.Value())
	require.Contains(t, ansi.Strip(u.View().Content), "ARCHIVED")
	u.Update(pubsub.Event[session.Session]{Type: pubsub.UpdatedEvent, Payload: session.Session{ID: "archived"}})
	require.NotContains(t, ansi.Strip(u.View().Content), "ARCHIVED")
	require.Equal(t, "x", u.textarea.Value(), "restoring preserves the draft")
}

func TestArchivedNoticeAlignsPillHitboxesAndHeight(t *testing.T) {
	t.Parallel()
	u := newFrameTestUI(t)
	u.header = newHeader(u.com)
	u.width, u.height = 100, 28
	u.isCompact = true

	u.session = &session.Session{ID: "archived-empty", Archived: true}
	u.updateLayoutAndSize()
	require.Equal(t, u.pillsAreaHeight(), strings.Count(u.pillsView, "\n")+1)

	u.session = &session.Session{
		ID:       "archived-todos",
		Archived: true,
		Todos:    []session.Todo{{Content: "Review follow-ups", Status: session.TodoStatusPending}},
	}
	u.pillsExpanded = false
	u.updateLayoutAndSize()
	require.Equal(t, u.pillsAreaHeight(), strings.Count(u.pillsView, "\n")+1)

	lines := strings.Split(ansi.Strip(u.View().Content), "\n")
	archivedX, archivedY := -1, -1
	hintX, hintY := -1, -1
	for y, line := range lines {
		if idx := strings.Index(line, "ARCHIVED"); idx >= 0 {
			archivedX = ansi.StringWidth(line[:idx])
			archivedY = y
		}
		if idx := strings.Index(line, "ctrl+t"); idx >= 0 {
			hintX = ansi.StringWidth(line[:idx])
			hintY = y
		}
	}
	require.GreaterOrEqual(t, archivedY, 0)
	require.GreaterOrEqual(t, hintY, 0)

	u.Update(tea.MouseClickMsg{X: archivedX, Y: archivedY, Button: tea.MouseLeft})
	require.False(t, u.pillsExpanded, "clicking the ARCHIVED banner must not toggle task pills")

	u.Update(tea.MouseClickMsg{X: hintX, Y: hintY, Button: tea.MouseLeft})
	require.True(t, u.pillsExpanded, "clicking the painted ctrl+t hint must toggle task pills")
}
