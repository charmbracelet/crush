package common

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

func TestScrollbarGeometry(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name                              string
		height, content, viewport, offset int
		want                              string
	}{
		{"top", 8, 32, 8, 0, "┃┃││││││"},
		{"middle", 8, 32, 8, 12, "│││┃┃│││"},
		{"bottom", 8, 32, 8, 24, "││││││┃┃"},
		{"minimum thumb", 8, 200, 8, 100, "│││┃││││"},
		{"fits", 8, 8, 8, 0, ""},
		{"empty", 0, 32, 8, 0, ""},
		{"single row", 1, 32, 8, 0, "┃"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			g := NewScrollbarGeometry(tc.height, tc.content, tc.viewport, tc.offset)
			require.Equal(t, tc.want, strings.ReplaceAll(ansi.Strip(Scrollbar(new(styles.Styles), tc.height, tc.content, tc.viewport, tc.offset)), "\n", ""))
			for row, glyph := range []rune(tc.want) {
				part := ScrollbarTrack
				if glyph == '┃' {
					part = ScrollbarThumb
				}
				require.Equal(t, part, g.Hit(row))
			}
			require.Equal(t, ScrollbarNone, g.Hit(-1))
			require.Equal(t, ScrollbarNone, g.Hit(g.Height))
		})
	}

	g := NewScrollbarGeometry(8, 32, 8, 12)
	require.Equal(t, 0, g.OffsetAt(-5))
	require.Equal(t, 8, g.OffsetAt(2))
	require.Equal(t, 24, g.OffsetAt(20))
}

func TestScrollbarDragEndsWithoutLeftButton(t *testing.T) {
	t.Parallel()
	g := NewScrollbarGeometry(8, 32, 8, 0)
	const column, top = 5, 2
	var s ScrollbarInteraction

	_, _, handled := s.HandleMouse(tea.MouseClickMsg{X: column, Y: top, Button: tea.MouseLeft}, g, column, top)
	require.True(t, handled)
	require.True(t, s.Dragging())

	// Non-left clicks outside the bar do not leak underneath while dragging.
	_, scroll, handled := s.HandleMouse(tea.MouseClickMsg{X: column - 3, Y: top + 2, Button: tea.MouseRight}, g, column, top)
	require.True(t, handled)
	require.False(t, scroll)
	require.True(t, s.Dragging())

	// Motion without the left button held (e.g. released outside the terminal)
	// ends the drag instead of scrolling on hover.
	_, scroll, handled = s.HandleMouse(tea.MouseMotionMsg{X: column - 3, Y: top + 6, Button: tea.MouseNone}, g, column, top)
	require.False(t, s.Dragging())
	require.False(t, scroll)
	require.False(t, handled)
	require.Equal(t, ScrollbarNone, s.Hovered())
}

func FuzzScrollbarRowMapping(f *testing.F) {
	f.Add(uint16(9), uint16(22), uint16(2))
	f.Add(uint16(1), uint16(200), uint16(0))
	f.Fuzz(func(t *testing.T, heightInput, extraInput, rowInput uint16) {
		height := 1 + int(heightInput)%200
		content := height + 1 + int(extraInput)%10000
		g := NewScrollbarGeometry(height, content, height, 0)
		row := int(rowInput) % (height - g.ThumbSize + 1)
		offset := g.OffsetAt(row)
		require.GreaterOrEqual(t, offset, 0)
		require.LessOrEqual(t, offset, content-height)
		mapped := NewScrollbarGeometry(height, content, height, offset)
		require.Equal(t, row, mapped.ThumbStart, "mapping a row to an offset and back must preserve it")
	})
}
