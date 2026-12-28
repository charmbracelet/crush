package dialog

import (
	"testing"

	"github.com/charmbracelet/crush/internal/session"

	tea "charm.land/bubbletea/v2"
	"github.com/stretchr/testify/require"
)

func TestSessionRenamePaste(t *testing.T) {
	t.Parallel()

	sessions := []session.Session{
		{ID: "s00", Title: "Session 00"},
	}
	dialog := newSessionMouseDialog(t, sessions, "s00")

	dialog.HandleMsg(tea.KeyPressMsg{Code: 'r', Mod: tea.ModCtrl})
	require.Equal(t, sessionsModeUpdating, dialog.sessionsMode)

	item := dialog.selectedSessionItem()
	require.NotNil(t, item)
	require.Equal(t, "Session 00", item.InputValue())

	dialog.HandleMsg(tea.KeyPressMsg{Code: 'a', Text: "a"})
	require.Equal(t, "Session 00a", item.InputValue())

	dialog.HandleMsg(tea.PasteMsg{Content: "pasted"})
	require.Equal(t, "Session 00apasted", item.InputValue())
}
