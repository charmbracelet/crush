package dialog

import (
	"image"
	"slices"

	"charm.land/bubbles/v2/help"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/styles"
)

// dialogButton is a button a dialog shows above its help. It stands for one
// of the dialog's keys, so a click goes through the same checks the key
// does.
type dialogButton struct {
	label string
	code  rune
}

// dialogActionButtons are the buttons above a dialog's help. The pointer
// lights the one under it, and a left press held on one acts once released
// over it, as the button's key.
type dialogActionButtons struct {
	buttons      []dialogButton
	opts         []common.ButtonOpts
	spacing      string
	footerHeight int
	// hits are the buttons where the last draw put them, within bounds,
	// the dialog as drawn.
	hits    *lipgloss.Compositor
	bounds  image.Rectangle
	x, y    int // where the pointer last was
	pressed common.ButtonPress
}

// at returns the button drawn at x, y, or -1.
func (b *dialogActionButtons) at(x, y int) int {
	if !image.Pt(x, y).In(b.bounds) {
		return -1
	}
	return common.HitButtonIndex(b.hits, x, y)
}

// hover follows the pointer to x, y and reports whether that lights another
// button or puts one out.
func (b *dialogActionButtons) hover(x, y int) bool {
	was := b.at(b.x, b.y)
	b.x, b.y = x, y
	return b.at(x, y) != was
}

// handle follows a press, held motion or release of the pointer. It returns
// the key that the release of a press on a button stands for, and reports
// whether the buttons took msg: a press on one, or the motion or release of
// a press held there. Anything else is left to the dialog.
func (b *dialogActionButtons) handle(msg tea.Msg) (*tea.KeyPressMsg, bool) {
	switch msg := msg.(type) {
	case tea.MouseClickMsg:
		if msg.Button != tea.MouseLeft {
			return nil, false
		}
		return nil, b.pressed.Press(b.at(msg.X, msg.Y))
	case tea.MouseMotionMsg:
		b.pressed.Point(b.at(msg.X, msg.Y))
		return nil, b.pressed.Held()
	case tea.MouseReleaseMsg:
		held := b.pressed.Held()
		i := b.pressed.Release(msg.Button, b.at(msg.X, msg.Y))
		if i < 0 {
			return nil, held
		}
		return &tea.KeyPressMsg{Code: b.buttons[i].code}, true
	}
	return nil, false
}

// footer returns km's help line, width cells wide, with buttons above it
// when the dialog still fits height rows whole with them; whole reports how
// tall the dialog draws with a given footer when nothing has to give way.
// A blank row separates the buttons from the help. On a short screen that
// row gives way first, then the buttons, since their keys stay in the help
// line.
func (b *dialogActionButtons) footer(t *styles.Styles, width, height int, whole func(footer string) int, h *help.Model, km help.KeyMap, buttons ...dialogButton) string {
	help := renderDialogHelp(t, h, km, width)
	footer := b.render(t, width, help, true, buttons...)
	if len(b.buttons) > 0 && whole(footer) > height {
		footer = b.render(t, width, help, false, buttons...)
	}
	if len(b.buttons) > 0 && whole(footer) > height {
		footer = b.render(t, width, help, false)
	}
	return footer
}

// render lays out the buttons that fit width above help, a blank row apart
// when gap is set. A press held on a button lets go when the buttons change,
// so its release cannot act as another.
func (b *dialogActionButtons) render(t *styles.Styles, width int, help string, gap bool, buttons ...dialogButton) string {
	hovered, pressed := b.at(b.x, b.y), b.pressed.Lit()
	shown := make([]dialogButton, 0, len(buttons))
	b.opts = b.opts[:0]
	for _, button := range buttons {
		opts := common.ButtonOpts{Text: button.label, UnderlineIndex: -1, Padding: 1}
		if lipgloss.Width(common.Button(t, opts)) > width {
			continue
		}
		opts.Hovered = len(shown) == hovered
		opts.Pressed = len(shown) == pressed
		shown = append(shown, button)
		b.opts = append(b.opts, opts)
	}
	if !slices.Equal(shown, b.buttons) {
		b.pressed = common.ButtonPress{}
		for i := range b.opts {
			b.opts[i].Hovered, b.opts[i].Pressed = false, false
		}
	}
	b.buttons = shown
	b.spacing = "  "
	if lipgloss.Width(common.ButtonGroup(t, b.opts, b.spacing)) > width {
		b.spacing = "\n"
	}
	footer := common.ButtonGroup(t, b.opts, b.spacing)
	if footer != "" && help != "" {
		footer += "\n"
		if gap {
			footer += "\n"
		}
	}
	footer += help
	b.footerHeight = lipgloss.Height(footer)
	return footer
}

// place records where the buttons are in view, drawn into box: at the
// bottom of its content, above the help. While onboarding, view has no
// frame.
func (b *dialogActionButtons) place(t *styles.Styles, box image.Rectangle, view string, onboarding bool) {
	b.bounds = box
	x, y := box.Min.X, box.Min.Y+lipgloss.Height(view)-b.footerHeight
	if !onboarding {
		s := t.Dialog.View
		x += s.GetMarginLeft() + s.GetBorderLeftSize() + s.GetPaddingLeft()
		y -= s.GetMarginBottom() + s.GetBorderBottomSize() + s.GetPaddingBottom()
	}
	b.hits = common.ButtonHitCompositor(t, b.opts, b.spacing, x, y)
}

// submitCancelButtons are a dialog's submit button, when enabled, and its
// cancel button.
func submitCancelButtons(submit string, enabled bool) []dialogButton {
	buttons := []dialogButton{}
	if enabled {
		buttons = append(buttons, dialogButton{submit, tea.KeyEnter})
	}
	return append(buttons, dialogButton{"Cancel", tea.KeyEscape})
}
