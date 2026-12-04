package dialog

import (
	"image"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
)

// dialogButton routes a visible action through the dialog's existing key path.
type dialogButton struct {
	label string
	code  rune
}

type dialogActionButtons struct {
	buttons      []dialogButton
	opts         []common.ButtonOpts
	pointer      buttonPointer
	bounds       uv.Rectangle
	blurred      bool
	footerHeight int
	spacing      string
}

// Credential and authentication actions need motion reports even without
// a scrollbar. These methods opt into the overlay's existing hover routing.
func (*APIKeyInput) HandlesHover() bool { return true }
func (*ThemeNew) HandlesHover() bool    { return true }
func (*Pinentry) HandlesHover() bool    { return true }
func (*SSH) HandlesHover() bool         { return true }
func (*OAuth) HandlesHover() bool       { return true }
func (*MCPAuth) HandlesHover() bool     { return true }
func (*AWSSSO) HandlesHover() bool      { return true }

// clear forgets the drawn targets until the next draw places them again.
func (b *dialogActionButtons) clear() {
	b.pointer.hits = nil
}

// handle never executes a command. Clicks use the same validation as keys.
func (b *dialogActionButtons) handle(msg tea.Msg) (*tea.KeyPressMsg, bool) {
	index := b.pointer.handle(msg)
	switch msg := msg.(type) {
	case spinner.TickMsg:
		return nil, false
	case tea.BlurMsg:
		b.blurred = true
		b.clear()
		return nil, false
	case tea.FocusMsg:
		b.blurred = false
		b.clear()
		return nil, false
	case tea.MouseReleaseMsg:
		if index >= 0 && index < len(b.buttons) && image.Pt(msg.X, msg.Y).In(b.bounds) {
			key := tea.KeyPressMsg{Code: b.buttons[index].code}
			b.clear()
			return &key, true
		}
		return nil, true
	case tea.MouseClickMsg, tea.MouseMotionMsg:
		// Hover only paints. The input keeps Enter, so a pointer passing
		// over Cancel cannot turn a submit into a cancel.
		return nil, true
	default:
		// Any input or state transition invalidates the previous layout.
		// Draw installs fresh targets, including after blur and resize.
		b.clear()
		return nil, false
	}
}

// footer returns km's help line, width cells wide, with buttons above it
// when the dialog still fits height rows whole with them; whole reports
// how tall the dialog draws with a given footer when nothing has to give
// way. On a short screen the buttons give way first, since their keys
// stay in the help line.
func (b *dialogActionButtons) footer(t *styles.Styles, width, height int, whole func(footer string) int, h *help.Model, km help.KeyMap, buttons ...dialogButton) string {
	help := renderDialogHelp(t, h, km, width)
	footer := b.render(t, width, help, buttons...)
	if len(b.buttons) > 0 && whole(footer) > height {
		footer = b.render(t, width, help)
	}
	return footer
}

func (b *dialogActionButtons) render(t *styles.Styles, width int, help string, buttons ...dialogButton) string {
	b.buttons = nil
	b.opts = nil
	b.clear()
	for _, button := range buttons {
		opts := common.ButtonOpts{Text: button.label, UnderlineIndex: -1, Padding: 1}
		if lipgloss.Width(common.Button(t, opts)) <= width {
			b.buttons = append(b.buttons, button)
			b.opts = append(b.opts, opts)
		}
	}
	b.spacing = "  "
	if lipgloss.Width(common.ButtonGroup(t, b.opts, b.spacing)) > width {
		b.spacing = "\n"
	}
	footer := common.ButtonGroup(t, b.opts, b.spacing)
	if footer != "" && help != "" {
		footer += "\n"
	}
	footer += help
	b.footerHeight = lipgloss.Height(footer)
	return footer
}

// place follows DrawCenterCursor/DrawOnboardingCursor, including their
// top-left clipping of oversized content. Only drawn cells accept hits.
// Call it after drawing view, because it paints the hover on top.
func (b *dialogActionButtons) place(t *styles.Styles, scr uv.Screen, area uv.Rectangle, view string, onboarding bool) {
	if b.blurred {
		b.clear()
		return
	}
	w, h := lipgloss.Size(view)
	b.bounds = common.CenterRect(area, min(w, area.Dx()), min(h, area.Dy()))
	x, y := b.bounds.Min.X, b.bounds.Min.Y+h-b.footerHeight
	if onboarding {
		b.bounds = common.BottomLeftRect(area, min(w, area.Dx()), min(h, area.Dy()))
		x, y = b.bounds.Min.X, b.bounds.Min.Y+h-b.footerHeight
	} else {
		s := t.Dialog.View
		x += s.GetMarginLeft() + s.GetBorderLeftSize() + s.GetPaddingLeft()
		y -= s.GetMarginBottom() + s.GetBorderBottomSize() + s.GetPaddingBottom()
	}
	b.bounds = b.bounds.Intersect(area).Intersect(scr.Bounds())
	b.pointer.hits = common.ButtonHitCompositor(t, b.opts, b.spacing, x, y)
	b.pointer.paint(scr, t, b.opts, b.bounds)
}

func submitCancelButtons(submit string, enabled bool) []dialogButton {
	buttons := []dialogButton{}
	if enabled {
		buttons = append(buttons, dialogButton{submit, tea.KeyEnter})
	}
	return append(buttons, dialogButton{"Cancel", tea.KeyEscape})
}
