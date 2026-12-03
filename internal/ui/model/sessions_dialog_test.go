package model

import (
	"context"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/stretchr/testify/require"

	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/charmbracelet/crush/internal/workspace"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

// loadedSessionsPicker returns a picker on the Current tab whose list has
// loaded.
func loadedSessionsPicker(com *common.Common, sessions []session.Session, selected string) *dialog.Session {
	p := dialog.NewSessionsLoading(com, selected, false)
	p.Load(sessions, selected)
	return p
}

func TestSessionPickerNewSessionClosesPicker(t *testing.T) {
	t.Parallel()

	m := newTestUI()
	m.dialog = dialog.NewOverlay()
	m.dialog.OpenDialog(loadedSessionsPicker(m.com, []session.Session{{ID: "a", Title: "Alpha"}}, ""))

	m.handleDialogMsg(tea.KeyPressMsg{Code: 'n', Mod: tea.ModCtrl})
	require.False(t, m.dialog.ContainsDialog(dialog.SessionsID), "ctrl+n starts a new session and leaves the picker")
}

func TestSessionPickerShowsSessionsCreatedWhileOpen(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name    string
		initial []session.Session
		delete  string
	}{
		{"from existing", []session.Session{{ID: "a", Title: "Alpha", UpdatedAt: 1}}, ""},
		{"from empty", nil, ""},
		{"after last deleted", []session.Session{{ID: "a", Title: "Alpha", UpdatedAt: 1}}, "a"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			m := newTestUI()
			m.dialog = dialog.NewOverlay()
			m.dialog.OpenDialog(loadedSessionsPicker(m.com, test.initial, ""))
			screen := uv.NewScreenBuffer(100, 30)
			m.dialog.Draw(screen, screen.Bounds())
			if test.delete != "" {
				m.Update(pubsub.Event[session.Session]{Type: pubsub.DeletedEvent, Payload: session.Session{ID: test.delete}})
			}

			m.Update(pubsub.Event[session.Session]{Type: pubsub.CreatedEvent, Payload: session.Session{ID: "b", Title: "Brand new", UpdatedAt: 2}})
			screen = uv.NewScreenBuffer(100, 30)
			m.dialog.Draw(screen, screen.Bounds())
			require.Contains(t, ansi.Strip(screen.Render()), "Brand new")
		})
	}
}

type sessionStoreWorkspace struct {
	workspace.Workspace
	stored  map[string]session.Session
	deleted []string
}

func (w *sessionStoreWorkspace) SaveSession(_ context.Context, sess session.Session) (session.Session, error) {
	w.stored[sess.ID] = sess
	return sess, nil
}

func (w *sessionStoreWorkspace) RenameSession(_ context.Context, id, title string) error {
	sess := w.stored[id]
	sess.Title = title
	w.stored[id] = sess
	return nil
}

func (w *sessionStoreWorkspace) DeleteSession(_ context.Context, id string) error {
	w.deleted = append(w.deleted, id)
	return nil
}

func (w *sessionStoreWorkspace) AgentIsReady() bool { return false }

func newSessionStoreUI(ws *sessionStoreWorkspace, opened []session.Session) *UI {
	m := newTestUI()
	m.com.Workspace = ws
	m.dialog = dialog.NewOverlay()
	m.dialog.OpenDialog(loadedSessionsPicker(m.com, opened, ""))
	return m
}

func TestSessionPickerRenameKeepsFieldsChangedSinceItOpened(t *testing.T) {
	t.Parallel()

	// The picker copied the session before the agent added cost and tokens.
	ws := &sessionStoreWorkspace{stored: map[string]session.Session{
		"s1": {ID: "s1", Title: "Old", Cost: 1.25, PromptTokens: 900},
	}}
	m := newSessionStoreUI(ws, []session.Session{{ID: "s1", Title: "Old"}})

	m.handleDialogMsg(tea.KeyPressMsg{Code: 'r', Mod: tea.ModCtrl})
	require.True(t, m.dialog.ContainsDialog(dialog.SessionRenameID))
	m.handleDialogMsg(tea.KeyPressMsg{Code: tea.KeyBackspace})
	m.handleDialogMsg(tea.KeyPressMsg{Code: 'N', Text: "N"})
	runCmd(m.handleDialogMsg(tea.KeyPressMsg{Code: tea.KeyEnter}))

	require.Equal(t, session.Session{ID: "s1", Title: "OlN", Cost: 1.25, PromptTokens: 900}, ws.stored["s1"])
	require.False(t, m.dialog.ContainsDialog(dialog.SessionRenameID))
	require.True(t, m.dialog.ContainsDialog(dialog.SessionsID), "the picker stays open")
}

func TestSessionPickerDeleteConfirmsWithEnter(t *testing.T) {
	t.Parallel()

	ws := &sessionStoreWorkspace{}
	m := newSessionStoreUI(ws, []session.Session{{ID: "s1", Title: "Doomed"}})

	m.handleDialogMsg(tea.KeyPressMsg{Code: 'x', Mod: tea.ModCtrl})
	require.True(t, m.dialog.ContainsDialog(dialog.SessionDeleteID))
	runCmd(m.handleDialogMsg(tea.KeyPressMsg{Code: 'n', Text: "n"}))
	require.False(t, m.dialog.ContainsDialog(dialog.SessionDeleteID))
	require.Empty(t, ws.deleted, "n cancels")

	m.handleDialogMsg(tea.KeyPressMsg{Code: 'x', Mod: tea.ModCtrl})
	runCmd(m.handleDialogMsg(tea.KeyPressMsg{Code: tea.KeyEnter}))
	require.Equal(t, []string{"s1"}, ws.deleted, "enter confirms")
	require.False(t, m.dialog.ContainsDialog(dialog.SessionDeleteID))
	require.True(t, m.dialog.ContainsDialog(dialog.SessionsID), "the picker stays open")
}
