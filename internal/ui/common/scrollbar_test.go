package common

import (
	"image"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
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

// TestScrollbarGrip checks that a hovered thumb widens by one cell on each
// side, both where the pointer can hold it and where it is drawn.
func TestScrollbarGrip(t *testing.T) {
	t.Parallel()
	g := NewScrollbarGeometry(8, 32, 8, 12) // The thumb covers rows 3 and 4.
	const column, top = 5, 2
	var s ScrollbarInteraction
	motion := func(x, y int) ScrollbarPart {
		s.HandleMouse(tea.MouseMotionMsg{X: x, Y: y}, g, column, top)
		return s.Hovered()
	}
	require.Equal(t, ScrollbarNone, motion(column-1, top+3), "an idle thumb is one cell wide")
	require.Equal(t, ScrollbarTrack, motion(column, top+6))
	require.Equal(t, ScrollbarThumb, motion(column+1, top+3), "hovering the track grips the thumb too")
	require.Equal(t, ScrollbarThumb, motion(column-1, top+4), "the grip holds a wobbling pointer")
	require.Equal(t, ScrollbarNone, motion(column+1, top+5), "the grip does not widen the track")
	require.Equal(t, ScrollbarNone, motion(column+1, top+3), "the grip appears only from the bar itself")
	require.Equal(t, ScrollbarThumb, motion(column, top+4))
	_, scroll, handled := s.HandleMouse(tea.MouseClickMsg{X: column + 1, Y: top + 4, Button: tea.MouseLeft}, g, column, top)
	require.True(t, handled)
	require.False(t, scroll, "grabbing the grip must not jump like a track click")
	require.True(t, s.Dragging())

	sty := styles.CharmtonePantera()
	row := func(scr uv.ScreenBuffer, y int) string {
		var b strings.Builder
		for x := column - 1; x <= column+1; x++ {
			b.WriteString(scr.CellAt(x, y).Content)
		}
		return b.String()
	}
	scr := uv.NewScreenBuffer(10, 12)
	g.DrawGrip(&sty, scr, scr.Bounds(), column, top)
	require.Equal(t, "▕█▏", row(scr, top+3))
	require.Equal(t, "   ", row(scr, top+5), "rows beyond the thumb stay as they were")
	scr = uv.NewScreenBuffer(10, 12)
	uv.NewStyledString(strings.Repeat("│\n", 12)).Draw(scr, image.Rect(column+1, 0, column+2, 12))
	g.DrawGrip(&sty, scr, image.Rect(0, 0, column+1, 12), column, top)
	require.Equal(t, "▕█│", row(scr, top+4), "a border beside the scrollbar survives the grip")

	// When LeftGripOnly is set (e.g. a dialog scrollbar flush against a border),
	// column+1 must not hold the grip, reach it, or start a drag.
	leftOnly := ScrollbarInteraction{LeftGripOnly: true}
	leftOnly.Reset()
	require.True(t, leftOnly.LeftGripOnly, "Reset preserves LeftGripOnly")
	leftOnly.HandleMouse(tea.MouseMotionMsg{X: column, Y: top + 3}, g, column, top)
	require.Equal(t, ScrollbarThumb, leftOnly.Hovered())
	require.True(t, leftOnly.Reaches(column-1, column))
	require.False(t, leftOnly.Reaches(column+1, column))
	leftOnly.HandleMouse(tea.MouseMotionMsg{X: column - 1, Y: top + 4}, g, column, top)
	require.Equal(t, ScrollbarThumb, leftOnly.Hovered(), "left grip cell still holds the thumb")
	_, _, handled = leftOnly.HandleMouse(tea.MouseClickMsg{X: column + 1, Y: top + 4, Button: tea.MouseLeft}, g, column, top)
	require.False(t, handled, "column+1 must not grab a left-only grip")
	require.False(t, leftOnly.Dragging())
	leftOnly.HandleMouse(tea.MouseMotionMsg{X: column + 1, Y: top + 4}, g, column, top)
	require.Equal(t, ScrollbarNone, leftOnly.Hovered(), "moving onto column+1 drops a left-only grip")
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
