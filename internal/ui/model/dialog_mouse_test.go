package model

import (
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/stretchr/testify/require"
)

type dialogMouseActionMsg struct{}

// mouseActionDialog counts the clicks it gets, each of which acts, or only
// highlights a row when highlight is set.
type mouseActionDialog struct {
	highlight bool
	clicks    int
}

func (*mouseActionDialog) ID() string {
	return "mouse-action"
}

func (d *mouseActionDialog) HandleMsg(msg tea.Msg) dialog.Action {
	if _, ok := msg.(tea.MouseClickMsg); !ok {
		return nil
	}
	d.clicks++
	cmd := func() tea.Msg { return dialogMouseActionMsg{} }
	if d.highlight {
		return dialog.ActionHighlight{Cmd: cmd}
	}
	return dialog.ActionCmd{Cmd: cmd}
}

func (*mouseActionDialog) Draw(uv.Screen, uv.Rectangle) *tea.Cursor {
	return nil
}

func TestMouseClickExecutesDialogActionCommand(t *testing.T) {
	t.Parallel()

	m := newTestUI()
	m.dialog = dialog.NewOverlay()
	m.dialog.OpenDialog(new(mouseActionDialog))

	_, cmd := m.Update(tea.MouseClickMsg(tea.Mouse{Button: tea.MouseLeft}))
	require.NotNil(t, cmd)
	require.IsType(t, dialogMouseActionMsg{}, cmd())
}

// A click that only highlights a row runs its command and leaves the second
// click of a double click to the dialog, which opens the row on it.
func TestMouseHighlightLeavesDoubleClickToDialog(t *testing.T) {
	t.Parallel()

	m := newTestUI()
	m.dialog = dialog.NewOverlay()
	d := &mouseActionDialog{highlight: true}
	m.dialog.OpenDialog(d)

	click := tea.MouseClickMsg(tea.Mouse{X: 3, Y: 4, Button: tea.MouseLeft})
	_, cmd := m.Update(click)
	require.NotNil(t, cmd)
	require.IsType(t, dialogMouseActionMsg{}, cmd())
	m.Update(click)
	require.Equal(t, 2, d.clicks)
}

var _ dialog.Dialog = (*mouseActionDialog)(nil)
