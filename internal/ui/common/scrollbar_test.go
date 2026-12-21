package common

import (
	"image"
	"image/color"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

func TestScrollThumb(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ total, height int }{{40, 20}, {21, 20}, {22, 20}, {200, 20}, {1000, 20}, {100000, 37}, {12, 10}, {3, 2}} {
		maxTop := c.total - c.height
		pos, size := ScrollThumb(0, c.total, c.height)
		require.Equal(t, 0, pos, "%+v: the thumb starts at the top", c)
		require.Equal(t, max((c.height*c.height+c.total/2)/c.total, 1), size, "%+v", c)
		space := c.height - size
		end, _ := ScrollThumb(maxTop, c.total, c.height)
		require.Equal(t, space, end, "%+v: at the end the thumb ends the track", c)
		for top := 1; top < maxTop && space > 1; top++ {
			pos, _ := ScrollThumb(top, c.total, c.height)
			require.True(t, pos != 0 && pos != space, "%+v: row %d of the content puts the thumb at an end", c, top)
		}
		b := ScrollBar{total: c.total, height: c.height, size: size}
		for p := 0; p <= space && maxTop >= space; p++ {
			got, _ := ScrollThumb(b.topAt(p), c.total, c.height)
			require.Equal(t, p, got, "%+v: the thumb dragged to row %d", c, p)
		}
	}
}

func TestScrollBarDrag(t *testing.T) {
	t.Parallel()
	var b ScrollBar
	pos, _ := ScrollThumb(0, 100, 10)
	require.Equal(t, 0, b.Press(pos, 0, 100, 10), "a press on the thumb keeps the top")
	require.True(t, b.Dragging())
	require.Equal(t, 90, b.Drag(9), "a drag to the end of the track shows the end")
	require.Equal(t, 0, b.Drag(-3), "a drag past the top shows the start")
	require.True(t, b.Release(tea.MouseLeft, false))
	require.False(t, b.Dragging())
	require.False(t, b.Release(tea.MouseLeft, false), "no drag is left to end")
	require.NotZero(t, b.Press(9, 0, 100, 10), "a press on the track below the thumb scrolls down")
}

func TestScrollBarDragFollowsGrowingContent(t *testing.T) {
	t.Parallel()
	var b ScrollBar
	b.Press(0, 0, 100, 10)
	b.Place(0, 300, 10)
	require.Equal(t, 290, b.Drag(9), "the end of the track is the end of the content as it is now")
}

func TestScrollBarDragIsRelative(t *testing.T) {
	t.Parallel()
	const total, height = 10000, 50
	var b ScrollBar
	y, _ := ScrollThumb(3737, total, height)
	require.Equal(t, 3737, b.Press(y, 3737, total, height), "grabbing the thumb keeps the top")
	require.Equal(t, 3737, b.Drag(y), "moving along the row the drag began on keeps the top")
	require.Equal(t, 3737+9950/49, b.Drag(y+1), "a row down moves as much as the thumb")
	require.Equal(t, 3737, b.Drag(y), "back to the row the drag began on")
}

func TestScrollBarPressOnTrackCentersThumb(t *testing.T) {
	t.Parallel()
	var b ScrollBar
	top := b.Press(5, 180, 200, 20)
	require.Equal(t, 40, top)
	pos, size := ScrollThumb(top, 200, 20)
	require.Equal(t, 4, pos, "the thumb's middle comes to the press")
	require.Equal(t, 2, size)
}

func TestScrollBarHoverEndsLostDrag(t *testing.T) {
	t.Parallel()
	var b ScrollBar
	require.True(t, b.Hover(true), "the pointer coming onto the bar lights it")
	require.False(t, b.Hover(true), "staying on the bar changes nothing")
	b.Press(0, 0, 100, 10)
	require.True(t, b.Hover(false), "moving with no button ends a drag whose release went elsewhere")
	require.False(t, b.Dragging())
	require.False(t, b.Hovered())
}

func TestScrollBarView(t *testing.T) {
	t.Parallel()
	s := styles.CharmtonePantera()
	column := func(b *ScrollBar) string {
		return strings.ReplaceAll(ansi.Strip(b.View(&s, 20, 200, 40)), "\n", "")
	}
	track := func(n int) string { return strings.Repeat(styles.ScrollbarTrack, n) }
	var b ScrollBar
	require.Empty(t, b.View(&s, 20, 20, 0), "no bar when the content fits")
	require.Equal(t, track(4)+"┃┃"+track(14), column(&b))
	thumb := func(b *ScrollBar) uv.Cell {
		scr := uv.NewScreenBuffer(1, 20)
		uv.NewStyledString(b.View(&s, 20, 200, 40)).Draw(scr, scr.Bounds())
		return *scr.CellAt(0, 4)
	}
	b.Hover(true)
	require.Equal(t, track(4)+"██"+track(14), column(&b), "the thumb widens under the pointer")
	require.Contains(t, b.View(&s, 20, 200, 40), s.Dialog.ScrollbarHover.Render(styles.ScrollbarLit))
	hovered := thumb(&b)
	require.Equal(t, color.RGBAModel.Convert(s.Dialog.ScrollbarHover.GetForeground()), hovered.Style.Fg)
	b.Press(4, 40, 200, 20)
	require.Equal(t, track(4)+"██"+track(14), column(&b))
	dragged := thumb(&b)
	require.NotEqual(t, hovered.Style.Fg, dragged.Style.Fg, "a dragged thumb is drawn apart from one under the pointer")
	require.NotEqual(t, color.RGBAModel.Convert(s.Dialog.ScrollbarThumb.GetForeground()), dragged.Style.Fg, "nor in the accent")
	b.Release(tea.MouseLeft, false)
	require.Equal(t, track(4)+"┃┃"+track(14), column(&b), "let go off the bar")
}

// TestScrollBarGrip checks that a lit thumb widens into a grip one column
// to its left, and to its right when the bar asks for it, drawn in the
// thumb's colour over what is there, and that the pointer reaches the bar
// on its grip and nowhere else beside it.
func TestScrollBarGrip(t *testing.T) {
	t.Parallel()
	s := styles.CharmtonePantera()
	// A bar 20 rows tall showing 200 rows from row 40 draws its thumb on
	// rows 4 and 5, as TestScrollBarView shows.
	thumb := func(y int) bool { return y == 4 || y == 5 }
	bg := color.RGBA{R: 0x12, G: 0x34, B: 0x56, A: 0xff}
	rgba := func(c color.Color) color.Color { return color.RGBAModel.Convert(c) }
	for _, right := range []bool{false, true} {
		for _, state := range []string{"unlit", "hovered", "dragged"} {
			b := ScrollBar{GripsRight: right}
			switch state {
			case "hovered":
				b.Hover(true)
			case "dragged":
				b.Press(4, 40, 200, 20)
			}
			lit := state != "unlit"
			scr := uv.NewScreenBuffer(5, 20)
			for y := range 20 {
				for x := range 5 {
					scr.SetCell(x, y, &uv.Cell{Content: " ", Width: 1, Style: uv.Style{Bg: bg}})
				}
			}
			uv.NewStyledString(b.View(&s, 20, 200, 40)).Draw(scr, image.Rect(2, 0, 3, 20))
			b.PaintGrip(scr, &s, image.Pt(2, 0))
			for y := range 20 {
				for dx := -2; dx <= 2; dx++ {
					want := dx == 0 || lit && thumb(y) && (dx == -1 || dx == 1 && right)
					require.Equal(t, want, b.Reaches(dx, y), "grips right %v, %s, %d columns right, row %d", right, state, dx, y)
				}
				gripped := lit && thumb(y)
				for x, glyph := range map[int]string{1: styles.ScrollbarGripLeft, 3: styles.ScrollbarGripRight} {
					cell := scr.CellAt(x, y)
					if !gripped || x == 3 && !right {
						require.Equal(t, " ", cell.Content, "grips right %v, %s, column %d, row %d", right, state, x, y)
						continue
					}
					require.Equal(t, glyph, cell.Content, "grips right %v, %s, column %d, row %d", right, state, x, y)
					require.Equal(t, rgba(scr.CellAt(2, y).Style.Fg), rgba(cell.Style.Fg), "the grip takes the thumb's colour")
					require.Equal(t, bg, cell.Style.Bg, "over what was drawn there")
				}
				require.Equal(t, " ", scr.CellAt(0, y).Content)
				require.Equal(t, " ", scr.CellAt(4, y).Content)
			}
		}
	}
}
