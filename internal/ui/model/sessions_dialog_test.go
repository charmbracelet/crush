package model

import (
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/stretchr/testify/require"

	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/dialog"
)

func TestSessionPickerNewSessionClosesPicker(t *testing.T) {
	t.Parallel()

	m := newTestUI()
	m.dialog = dialog.NewOverlay()
	m.dialog.OpenDialog(dialog.NewSessionsFromList(m.com, []session.Session{{ID: "a", Title: "Alpha"}}, "", false))

	m.handleDialogMsg(tea.KeyPressMsg{Code: 'n', Mod: tea.ModCtrl})
	require.False(t, m.dialog.ContainsDialog(dialog.SessionsID), "ctrl+n starts a new session and leaves the picker")
}
