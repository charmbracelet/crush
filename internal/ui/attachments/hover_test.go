package attachments

import (
	"testing"

	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

func TestHoverRemoveTransitionsAndActivation(t *testing.T) {
	t.Parallel()
	m := New(newTestRenderer(), Keymap{})
	m.list = []message.Attachment{{FileName: "first.txt"}, {FileName: "second.txt"}}
	idle := m.Render(80)
	bounds := m.renderer.bounds[0]
	require.False(t, m.HandleHover(0), "filenames and icons have no action")
	require.True(t, m.HandleHover(bounds.startX))
	require.False(t, m.HandleHover(bounds.removeEnd-1))
	require.Len(t, m.List(), 2, "hover never deletes")
	hovered := m.Render(80)
	require.NotEqual(t, idle, hovered, "hover must have a visible style")
	require.Equal(t, ansi.Strip(idle), ansi.Strip(hovered), "hover must not shift geometry")
	require.True(t, m.HandleHover(-1))
	require.False(t, m.HandleHover(-1))
	require.True(t, m.HandleClick(bounds.startX))
	require.Equal(t, []message.Attachment{{FileName: "second.txt"}}, m.List())
}
