package model

import (
	"errors"
	"testing"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/crush/internal/update"
	"github.com/charmbracelet/crush/internal/workspace"
	"github.com/stretchr/testify/require"
)

func TestReleaseNotesDue(t *testing.T) {
	t.Parallel()

	off := false
	for _, tc := range []struct {
		name    string
		tui     *config.TUIOptions
		current string
		due     bool
	}{
		{"never offered", nil, "v1.2.3", true},
		{"offered for an older version", &config.TUIOptions{ReleaseNotesSeen: "1.2.2"}, "v1.2.3", true},
		{"already offered", &config.TUIOptions{ReleaseNotesSeen: "1.2.3"}, "v1.2.3", false},
		{"turned off", &config.TUIOptions{ReleaseNotes: &off}, "v1.2.3", false},
		{"pre-release", nil, "v1.3.0-beta.1", false},
		{"development build", nil, "devel", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			v, due := releaseNotesDue(tc.tui, tc.current)
			require.Equal(t, tc.due, due)
			if due {
				require.Equal(t, "1.2.3", v)
			}
		})
	}
}

// releaseNotesWorkspace records the config fields the UI writes.
type releaseNotesWorkspace struct {
	workspace.Workspace
	fields map[string]any
}

func (w *releaseNotesWorkspace) SetConfigField(_ config.Scope, key string, value any) error {
	w.fields[key] = value
	return nil
}

func newReleaseNotesUI() (*UI, *releaseNotesWorkspace) {
	sty := styles.CharmtonePantera()
	ws := &releaseNotesWorkspace{fields: map[string]any{}}
	return &UI{
		com:    &common.Common{Workspace: ws, Styles: &sty},
		dialog: dialog.NewOverlay(),
		state:  uiLanding,
	}, ws
}

func TestHandleReleaseNotesOffersAndMarksSeen(t *testing.T) {
	t.Parallel()

	m, ws := newReleaseNotesUI()
	cmd := m.handleReleaseNotes(releaseNotesMsg{version: "1.2.3", release: &update.Release{Body: "notes"}})
	require.True(t, m.dialog.ContainsDialog(dialog.ReleaseNotesID))
	require.NotNil(t, cmd)
	cmd()
	require.Equal(t, "1.2.3", ws.fields["options.tui.release_notes_seen"])
}

func TestHandleReleaseNotesFailureStaysQuiet(t *testing.T) {
	t.Parallel()

	m, ws := newReleaseNotesUI()
	require.Nil(t, m.handleReleaseNotes(releaseNotesMsg{version: "1.2.3", err: errors.New("offline")}))
	require.False(t, m.dialog.HasDialogs())
	require.Empty(t, ws.fields, "a version whose notes were never shown must be offered again")

	// Asked for by the user, the failure is reported.
	require.NotNil(t, m.handleReleaseNotes(releaseNotesMsg{version: "1.2.3", err: errors.New("offline"), manual: true}))
}

func TestHandleReleaseNotesWaitsForOtherDialogs(t *testing.T) {
	t.Parallel()

	m, ws := newReleaseNotesUI()
	m.dialog.OpenDialog(dialog.NewQuit(m.com, 0))
	require.Nil(t, m.handleReleaseNotes(releaseNotesMsg{version: "1.2.3", release: &update.Release{}}))
	require.False(t, m.dialog.ContainsDialog(dialog.ReleaseNotesID))
	require.Empty(t, ws.fields)
}

func TestHideReleaseNotesTurnsThemOff(t *testing.T) {
	t.Parallel()

	m, ws := newReleaseNotesUI()
	m.handleReleaseNotes(releaseNotesMsg{version: "1.2.3", release: &update.Release{}})
	require.NotNil(t, m.handleDialogAction(dialog.ActionHideReleaseNotes{}))
	require.False(t, m.dialog.ContainsDialog(dialog.ReleaseNotesID))
	hideReleaseNotes(ws)()
	require.Equal(t, false, ws.fields["options.tui.release_notes"])
}

func TestHandleReleaseNotesOnRequest(t *testing.T) {
	t.Parallel()

	m, ws := newReleaseNotesUI()
	m.dialog.OpenDialog(dialog.NewQuit(m.com, 0))
	require.Nil(t, m.handleReleaseNotes(releaseNotesMsg{version: "1.2.3", release: &update.Release{}, manual: true}))
	require.True(t, m.dialog.ContainsDialog(dialog.ReleaseNotesID), "asked-for notes open over other dialogs")
	require.Empty(t, ws.fields, "showing the notes on request does not touch the config")
}
