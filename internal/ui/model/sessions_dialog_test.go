package model

import (
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/stretchr/testify/require"

	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

func TestSessionPickerNewSessionClosesPicker(t *testing.T) {
	t.Parallel()

	m := newTestUI()
	m.dialog = dialog.NewOverlay()
	m.dialog.OpenDialog(dialog.NewSessionsFromList(m.com, []session.Session{{ID: "a", Title: "Alpha"}}, "", false))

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
			m.dialog.OpenDialog(dialog.NewSessionsFromList(m.com, test.initial, "", false))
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
