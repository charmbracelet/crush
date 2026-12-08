package model

import (
	"testing"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/ui/chat"
	"github.com/charmbracelet/crush/internal/ui/list"
	"github.com/stretchr/testify/require"
)

type hoverMessageItem struct {
	*list.Versioned
	id      string
	text    string
	hovered bool
}

func (m *hoverMessageItem) ID() string           { return m.id }
func (m *hoverMessageItem) Render(int) string    { return m.text }
func (m *hoverMessageItem) RawRender(int) string { return m.text }
func (m *hoverMessageItem) SetHovered(h bool)    { m.hovered = h }

var (
	_ chat.MessageItem = (*hoverMessageItem)(nil)
	_ list.Hoverable   = (*hoverMessageItem)(nil)
)

func TestChatHandleMouseMotionTracksHover(t *testing.T) {
	t.Parallel()

	c := NewChat(newTestUI().com, config.ScrollbarDefault)
	first := &hoverMessageItem{Versioned: list.NewVersioned(), id: "a", text: "alpha"}
	second := &hoverMessageItem{Versioned: list.NewVersioned(), id: "b", text: "beta"}
	c.SetMessages(first, second)
	c.SetSize(40, 10)

	require.True(t, c.HandleMouseMotion(0, 0))
	require.True(t, first.hovered)
	require.False(t, second.hovered)

	require.False(t, c.HandleMouseMotion(0, 0), "same item must not report a change")

	// The first item is one line tall and the list gap is one line.
	require.True(t, c.HandleMouseMotion(0, 2))
	require.False(t, first.hovered)
	require.True(t, second.hovered)

	// Below the last item clears the hover.
	require.True(t, c.HandleMouseMotion(0, 9))
	require.False(t, second.hovered)
	require.False(t, c.ClearHover(), "already clear")
}
