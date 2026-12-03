package model

import (
	"context"
	"errors"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/stretchr/testify/require"

	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/charmbracelet/crush/internal/workspace"
)

// pickerWorkspace records the session calls the Sessions picker makes.
type pickerWorkspace struct {
	workspace.Workspace

	sessions  []session.Session
	err       error
	listCalls int
}

func (w *pickerWorkspace) ListSessions(context.Context) ([]session.Session, error) {
	w.listCalls++
	return w.sessions, w.err
}

func (w *pickerWorkspace) AgentIsReady() bool { return false }

func newPickerTestUI(ws *pickerWorkspace) *UI {
	u := newTestUI()
	u.com.Workspace = ws
	u.dialog = dialog.NewOverlay()
	// Too narrow for the session sidebar, so ctrl+s opens the picker.
	u.width, u.height = 80, 24
	return u
}

func TestOpenSessionsDialogListsSessionsOutsideUpdate(t *testing.T) {
	t.Parallel()

	ws := &pickerWorkspace{sessions: []session.Session{
		{ID: "a", Title: "Alpha"},
		{ID: "b", Title: "Beta"},
	}}
	u := newPickerTestUI(ws)

	cmd := u.openSessionsDialog()
	require.Zero(t, ws.listCalls, "opening the picker must not list sessions inside Update")
	require.True(t, u.dialog.ContainsDialog(dialog.SessionsID), "the picker opens at once")
	require.NotNil(t, cmd)
	require.Nil(t, u.openSessionsDialog(), "a second request brings the open picker forward")

	// Keys typed while the list loads filter it, as they would once it
	// arrives.
	u.dialog.Update(tea.KeyPressMsg{Code: 'b', Text: "b"})
	u.dialog.Update(tea.KeyPressMsg{Code: 'e', Text: "e"})
	msg := cmd()
	require.Equal(t, 1, ws.listCalls)
	u.Update(msg)
	action := u.dialog.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	selected, ok := action.(dialog.ActionSelectSession)
	require.True(t, ok, "Enter picks the session the typed filter matches, got %T", action)
	require.Equal(t, "b", selected.Session.ID)
}

// A failed load closes the picker, and a load that finishes after the
// picker closed leaves whatever is open alone.
func TestSessionsLoadOnlyFillsItsPicker(t *testing.T) {
	t.Parallel()

	ws := &pickerWorkspace{err: errors.New("database is locked")}
	u := newPickerTestUI(ws)
	u.Update(u.openSessionsDialog()())
	require.False(t, u.dialog.ContainsDialog(dialog.SessionsID), "a failed load closes the picker")

	ws.err = nil
	ws.sessions = []session.Session{{ID: "a", Title: "Alpha"}}
	late := u.openSessionsDialog()
	u.dialog.CloseFrontDialog()
	u.openQuitDialog()
	u.Update(late())
	require.False(t, u.dialog.ContainsDialog(dialog.SessionsID), "a late list must not reopen the picker")
	require.Equal(t, dialog.QuitID, u.dialog.DialogLast().ID())
}
