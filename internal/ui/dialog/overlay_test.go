package dialog

import (
	"testing"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/stretchr/testify/require"
)

// stubDialog is a minimal Dialog for testing Overlay behavior.
type stubDialog struct {
	id       string
	received []tea.Msg
}

func (s *stubDialog) ID() string { return s.id }
func (s *stubDialog) HandleMsg(msg tea.Msg) Action {
	s.received = append(s.received, msg)
	return nil
}

func (s *stubDialog) Draw(uv.Screen, uv.Rectangle) *tea.Cursor { return nil }

func keyMsg(r rune) tea.KeyPressMsg {
	return tea.KeyPressMsg{Code: r, Text: string(r)}
}

// TestOverlay_CloseReleasesDialog verifies a closed dialog is not kept
// reachable through the stack's spare capacity.
func TestOverlay_CloseReleasesDialog(t *testing.T) {
	t.Parallel()

	o := NewOverlay()
	o.OpenDialog(&stubDialog{id: "first"})
	o.OpenDialog(&stubDialog{id: "second"})
	o.OpenDialog(&stubDialog{id: "third"})

	o.CloseFrontDialog()
	o.CloseDialog("first")
	require.Len(t, o.dialogs, 1)
	require.Equal(t, "second", o.dialogs[0].ID())
	for i, d := range o.dialogs[len(o.dialogs):cap(o.dialogs)] {
		require.Nilf(t, d, "spare slot %d still holds a closed dialog", i)
	}
}
