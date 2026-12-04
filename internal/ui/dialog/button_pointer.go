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
// desktop hover model: hover paints the button under the pointer, a button
// acts when a left click is released over the same button it was pressed
// on, and only keys move the selection that Enter acts on. Sliding off a
// button before letting go cancels it.
type buttonPointer struct {
	hoverPointer
	// hits holds the buttons where they were last drawn.
	hits *lipgloss.Compositor
	// pressed is the button a held left press landed on, while pressing.
	pressed  int
	pressing bool
}

// track follows the pointer like [hoverPointer.track]. Keys, pastes, blur
// and resize also drop a held press, so its release acts on nothing.
func (b *buttonPointer) track(msg tea.Msg) (click bool) {
	switch msg.(type) {
	case tea.KeyPressMsg, tea.PasteMsg, tea.BlurMsg, tea.WindowSizeMsg:
		b.pressing = false
	}
	return b.hoverPointer.track(msg)
}

// press starts a left press at x, y and reports whether it landed on a
// button, which acts once [buttonPointer.release] ends the press over it.
func (b *buttonPointer) press(x, y int) bool {
	b.pressed = b.buttonAt(x, y)
	b.pressing = b.pressed >= 0
	return b.pressing
}

// release ends a press at x, y and returns the button it acts on: the one
// pressed, when the release lands on it too, or -1.
func (b *buttonPointer) release(x, y int) int {
	if !b.pressing {
		return -1
	}
	b.pressing = false
	if b.buttonAt(x, y) != b.pressed {
		return -1
	}
	return b.pressed
}

// handle follows the pointer and returns the button a left release acts
// on, or -1.
func (b *buttonPointer) handle(msg tea.Msg) int {
	click := b.track(msg)
	switch msg := msg.(type) {
	case tea.MouseClickMsg:
		if click {
			b.press(msg.X, msg.Y)
		}
	case tea.MouseReleaseMsg:
		b.at = image.Pt(msg.X, msg.Y)
		return b.release(msg.X, msg.Y)
	}
	return -1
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
