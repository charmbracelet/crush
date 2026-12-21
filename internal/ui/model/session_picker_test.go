package model

import (
	"context"
	"errors"
	"fmt"
	"image"
	"testing"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/stretchr/testify/require"

	"github.com/charmbracelet/crush/internal/config"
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

// Config is empty: the picker needs none, but the UI reads it as it
// updates.
func (w *pickerWorkspace) Config() *config.Config { return &config.Config{} }

func (w *pickerWorkspace) ListSessions(context.Context) ([]session.Session, error) {
	w.listCalls++
	return w.sessions, w.err
}

func (w *pickerWorkspace) AgentIsReady() bool { return false }

func newPickerTestUI(ws *pickerWorkspace) *UI {
	u := newTestUI()
	u.com.Workspace = ws
	u.dialog = dialog.NewOverlay()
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

	// Keys typed while loading filter the list once it arrives.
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

// drawDialogs draws the open dialogs and returns the screen's text.
func drawDialogs(u *UI) string {
	scr := uv.NewScreenBuffer(100, 40)
	u.dialog.Draw(scr, image.Rect(0, 0, 100, 40))
	return scr.String()
}

func numberedSessions(n int) []session.Session {
	sessions := make([]session.Session, n)
	for i := range sessions {
		sessions[i] = session.Session{
			ID:    fmt.Sprintf("s%02d", i),
			Title: fmt.Sprintf("Session %02d", i),
		}
	}
	return sessions
}

func TestSessionsPickerShowsCurrentSessionOnceLoaded(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		sessions []session.Session
		current  string
		want     string
	}{
		{"current near the top", numberedSessions(40), "s01", "Session 01"},
		{"current deep in the list", numberedSessions(40), "s30", "Session 30"},
		{"no sessions", nil, "", "No sessions yet."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			u := newPickerTestUI(&pickerWorkspace{sessions: tt.sessions})
			if tt.current != "" {
				u.session = &session.Session{ID: tt.current}
			}
			cmd := u.openSessionsDialog()
			require.Contains(t, drawDialogs(u), "Loading sessions…")

			u.Update(cmd())
			screen := drawDialogs(u)
			require.Contains(t, screen, tt.want)
			require.NotContains(t, screen, "Loading sessions…")
		})
	}
}

func TestSessionsLoadErrorClosesPicker(t *testing.T) {
	t.Parallel()

	u := newPickerTestUI(&pickerWorkspace{err: errors.New("database is locked")})
	u.Update(u.openSessionsDialog()())
	require.False(t, u.dialog.ContainsDialog(dialog.SessionsID))
}

func TestSessionsLoadOnlyFillsItsPicker(t *testing.T) {
	t.Parallel()

	t.Run("closed", func(t *testing.T) {
		t.Parallel()

		u := newPickerTestUI(&pickerWorkspace{sessions: numberedSessions(1)})
		late := u.openSessionsDialog()
		u.handleKeyPressMsg(tea.KeyPressMsg{Code: tea.KeyEscape})
		u.openQuitDialog()
		u.Update(late())
		require.False(t, u.dialog.ContainsDialog(dialog.SessionsID), "a late list must not reopen the picker")
		require.Equal(t, dialog.QuitID, u.dialog.DialogLast().ID())
	})

	for _, tt := range []struct {
		name string
		err  error
	}{
		{"reopened, earlier list", nil},
		{"reopened, earlier error", errors.New("context deadline exceeded")},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ws := &pickerWorkspace{}
			u := newPickerTestUI(ws)
			first := u.openSessionsDialog()
			u.handleKeyPressMsg(tea.KeyPressMsg{Code: tea.KeyEscape})
			second := u.openSessionsDialog()

			ws.sessions = []session.Session{{ID: "stale", Title: "Stale"}}
			ws.err = tt.err
			u.Update(first())
			require.Contains(t, drawDialogs(u), "Loading sessions…", "the reopened picker waits for its own list")

			ws.sessions = []session.Session{{ID: "a", Title: "Alpha"}}
			ws.err = nil
			u.Update(second())
			screen := drawDialogs(u)
			require.Contains(t, screen, "Alpha")
			require.NotContains(t, screen, "Stale")
		})
	}
}
