package dialog

import (
	"image"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
)

// buttonPointer is the pointer state of a group of buttons under the
// desktop hover model: hover paints the button under the pointer, a click
// acts on the button it lands on, and only keys move the selection that
// Enter acts on.
type buttonPointer struct {
	hoverPointer
	// hits holds the buttons where they were last drawn.
	hits *lipgloss.Compositor
}

// handle follows the pointer and returns the button a left click landed
// on, or -1.
func (b *buttonPointer) handle(msg tea.Msg) int {
	if !b.track(msg) {
		return -1
	}
	return b.buttonAt(b.at.X, b.at.Y)
}

// buttonAt returns the button drawn at x, y, or -1.
func (b *buttonPointer) buttonAt(x, y int) int {
	return common.HitButtonIndex(b.hits, x, y)
}

// paint redraws the button under the pointer as hovered. Call it after the
// group is drawn with opts and hits are placed for this frame, so the hover
// follows the layout on screen. clip is the area the group was drawn into.
func (b *buttonPointer) paint(scr uv.Screen, t *styles.Styles, opts []common.ButtonOpts, clip image.Rectangle) {
	if !b.shown || !b.at.In(clip) {
		return
	}
	index := b.buttonAt(b.at.X, b.at.Y)
	if index < 0 || index >= len(opts) {
		return
	}
	bounds := b.hits.Hit(b.at.X, b.at.Y).Bounds()
	if !bounds.Min.In(clip) {
		// Redrawing a button cut off at its start would shift its label.
		return
	}
	hovered := opts[index]
	hovered.Hovered = true
	uv.NewStyledString(common.Button(t, hovered)).Draw(scr, bounds.Intersect(clip))
}
