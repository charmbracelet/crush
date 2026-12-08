package list

import (
	"strconv"
	"strings"
	"testing"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

// drawItem is a test item with deterministic, optionally styled, multi-line
// content and a controllable version.
type drawItem struct {
	*Versioned
	id      string
	lines   []string
	version uint64
}

func (d *drawItem) Render(width int) string { return strings.Join(d.lines, "\n") }
func (d *drawItem) Version() uint64         { return d.version }

func newDrawItem(id string, lines ...string) *drawItem {
	return &drawItem{Versioned: NewVersioned(), id: id, lines: lines}
}

// referenceRender draws rendered into a fresh buffer exactly like the old
// Chat.Draw path did.
func referenceRender(rendered string, w, h int) string {
	scr := uv.NewScreenBuffer(w, h)
	scr.Method = ansi.WcWidth
	uv.NewStyledString(rendered).Draw(scr, scr.Bounds())
	return scr.Render()
}

// TestListDraw_MatchesRender asserts that the decoded-cell draw path produces
// byte-identical output to the string Render path across a full scroll sweep,
// including partially visible first items, gaps, and styled multi-line items.
func TestListDraw_MatchesRender(t *testing.T) {
	t.Parallel()

	items := []Item{
		newDrawItem("a", "\x1b[31mred first\x1b[0m"),
		newDrawItem("b", "short", "two", "three"),
		newDrawItem("c", "\x1b[1;32mbold green\x1b[0m", "second"),
		newDrawItem("d", strings.Repeat("wrapped words here ", 5)),
		newDrawItem("e", "tail"),
	}
	for i := range 8 {
		items = append(items, newDrawItem("x"+strconv.Itoa(i), "line "+strconv.Itoa(i)))
	}

	l := NewList(items...)
	l.SetGap(1)
	const w, h = 40, 12
	l.SetSize(w, h)

	for i := range 60 {
		scr := uv.NewScreenBuffer(w, h)
		scr.Method = ansi.WcWidth
		require.True(t, l.Draw(scr, scr.Bounds()), "Draw should support a normal list")
		require.Equal(t, referenceRender(l.Render(), w, h), scr.Render(), "scroll step %d", i)
		l.ScrollBy(1)
	}
}

// TestListDraw_ReusesDecodedLines asserts the decoded cells of items that stay
// in the viewport are reused across a one-line scroll, while the item that
// scrolled out has its decoded cells dropped.
func TestListDraw_ReusesDecodedLines(t *testing.T) {
	t.Parallel()

	items := make([]Item, 20)
	for i := range items {
		items[i] = newDrawItem(strconv.Itoa(i), "line "+strconv.Itoa(i))
	}

	l := NewList(items...)
	l.SetSize(40, 8)

	scr := uv.NewScreenBuffer(40, 8)
	scr.Method = ansi.WcWidth
	require.True(t, l.Draw(scr, scr.Bounds()))

	staying := l.cache[items[1]]
	require.NotNil(t, staying)
	require.True(t, staying.decodedValid)
	before := &staying.decoded[0]

	l.ScrollBy(1)
	require.True(t, l.Draw(scr, scr.Bounds()))

	require.True(t, staying.decodedValid, "visible item must keep its decoded cells")
	require.Same(t, before, &staying.decoded[0], "visible item must reuse its decoded cells")

	leaving := l.cache[items[0]]
	require.NotNil(t, leaving)
	require.False(t, leaving.decodedValid, "scrolled-out item must drop its decoded cells")
}

// TestListDraw_InvalidatesOnWidthAndVersion asserts that a width change or an
// item mutation re-decodes and still matches the string render.
func TestListDraw_InvalidatesOnWidthAndVersion(t *testing.T) {
	t.Parallel()

	a := newDrawItem("a", "\x1b[35mmagenta\x1b[0m")
	b := newDrawItem("b", "bee")
	l := NewList(a, b)
	l.SetSize(40, 6)

	scr := uv.NewScreenBuffer(40, 6)
	scr.Method = ansi.WcWidth
	require.True(t, l.Draw(scr, scr.Bounds()))

	l.SetSize(20, 6)
	scr = uv.NewScreenBuffer(20, 6)
	scr.Method = ansi.WcWidth
	require.True(t, l.Draw(scr, scr.Bounds()))
	require.Equal(t, referenceRender(l.Render(), 20, 6), scr.Render())

	a.lines = []string{"changed \x1b[36mcyan\x1b[0m"}
	a.version++
	scr = uv.NewScreenBuffer(20, 6)
	scr.Method = ansi.WcWidth
	require.True(t, l.Draw(scr, scr.Bounds()))
	require.Equal(t, referenceRender(l.Render(), 20, 6), scr.Render())
}

// TestListDraw_ReverseFallsBack asserts Draw refuses reverse lists so the
// caller can use the string path.
func TestListDraw_ReverseFallsBack(t *testing.T) {
	t.Parallel()

	l := NewList(newDrawItem("a", "alpha"))
	l.SetSize(20, 4)
	l.SetReverse(true)

	scr := uv.NewScreenBuffer(20, 4)
	scr.Method = ansi.WcWidth
	require.False(t, l.Draw(scr, scr.Bounds()))
}
