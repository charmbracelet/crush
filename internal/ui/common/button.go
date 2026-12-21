package common

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/ui/styles"
)

// ButtonOpts defines the configuration for a single button
type ButtonOpts struct {
	// Text is the button label
	Text string
	// UnderlineIndex is the 0-based index of the character to underline (-1 for none)
	UnderlineIndex int
	// Selected indicates whether this button is currently selected
	Selected bool
	// Hovered indicates whether the mouse is hovering over the button
	Hovered bool
	// Pressed marks the button a held press began on while the pointer is
	// still over it, drawn one hover step past its hover look.
	Pressed bool
	// Inactive marks a button inside a prompt that is not in the active
	// pane. It renders lighter than the plain blurred style so the
	// choices stay legible while the chat has focus.
	Inactive bool
	// Padding inner horizontal padding defaults to 2 if this is 0
	Padding int
}

// Button creates a button with an underlined character and selection state
func Button(t *styles.Styles, opts ButtonOpts) string {
	// Select style based on selection/hover state. A pressed button starts
	// from its hover look.
	hovered := opts.Hovered || opts.Pressed
	style := t.Button.Blurred
	if opts.Selected && hovered {
		style = t.Button.Focused.Bold(true)
	} else if hovered {
		style = t.Button.Hovered.Bold(true)
	} else if opts.Selected {
		style = t.Button.Focused
	} else if opts.Inactive {
		style = t.Button.Inactive
	}
	if opts.Pressed {
		style = style.Background(t.HoverColor(style.GetBackground()))
	}

	text := opts.Text
	if opts.Padding == 0 {
		opts.Padding = 2
	}

	// the index is out of bound
	if opts.UnderlineIndex > -1 && opts.UnderlineIndex > len(text)-1 {
		opts.UnderlineIndex = -1
	}

	text = style.Padding(0, opts.Padding).Render(text)

	if opts.UnderlineIndex != -1 {
		text = lipgloss.StyleRanges(text, lipgloss.NewRange(opts.Padding+opts.UnderlineIndex, opts.Padding+opts.UnderlineIndex+1, style.Underline(true)))
	}

	return text
}

// ButtonGroup creates a row of selectable buttons
// Spacing is the separator between buttons
// Use "  " or similar for horizontal layout
// Use "\n"  for vertical layout
// Defaults to "  " (horizontal)
func ButtonGroup(t *styles.Styles, buttons []ButtonOpts, spacing string) string {
	if len(buttons) == 0 {
		return ""
	}

	if spacing == "" {
		spacing = "  "
	}

	parts := make([]string, len(buttons))
	for i, button := range buttons {
		parts[i] = Button(t, button)
	}

	return strings.Join(parts, spacing)
}

// ButtonHitCompositor builds a lipgloss Compositor with one hit layer per
// button. A spacing value containing a newline positions buttons vertically;
// otherwise they are positioned horizontally. Layer IDs are "btn_0",
// "btn_1", etc. The spacing must match what ButtonGroup uses for rendering.
func ButtonHitCompositor(sty *styles.Styles, opts []ButtonOpts, spacing string, x, y int) *lipgloss.Compositor {
	if len(opts) == 0 {
		return nil
	}
	if spacing == "" {
		spacing = "  "
	}
	vertical := strings.Contains(spacing, "\n")
	spacingWidth := lipgloss.Width(spacing)
	spacingHeight := strings.Count(spacing, "\n")
	var layers []*lipgloss.Layer
	bx, by := x, y
	for i, o := range opts {
		b := Button(sty, o)
		w := lipgloss.Width(b)
		hitStr := strings.Repeat(" ", w)
		layers = append(layers, lipgloss.NewLayer(hitStr).X(bx).Y(by).ID(fmt.Sprintf("btn_%d", i)))
		if vertical {
			bx = x
			by += lipgloss.Height(b) + max(0, spacingHeight-1)
		} else {
			bx += w + spacingWidth
		}
	}
	return lipgloss.NewCompositor(layers...)
}

// ButtonPress is a left press held on one of a group of buttons. A button
// acts only when the press that began on it is released over it too, so
// sliding off before letting go cancels it.
type ButtonPress struct {
	held int  // The button pressed, counted from 1; 0 for none.
	off  bool // Whether the pointer has slid off the button pressed.
}

// Press starts a press on button i, or on none when i is negative, and
// reports whether it landed on a button.
func (p *ButtonPress) Press(i int) bool {
	p.held, p.off = max(i, -1)+1, false
	return p.held > 0
}

// Held reports whether a press is held on a button.
func (p *ButtonPress) Held() bool { return p.held > 0 }

// Point follows the pointer moving over button i, or over none when i is
// negative, while the press is held, and reports whether that changes the
// button drawn pressed.
func (p *ButtonPress) Point(i int) bool {
	if p.held == 0 {
		return false
	}
	off := i != p.held-1
	changed := off != p.off
	p.off = off
	return changed
}

// Lit returns the button drawn pressed: the one a held press began on while
// the pointer is over it, since only there does letting go act. It returns
// -1 for none.
func (p *ButtonPress) Lit() int {
	if p.held == 0 || p.off {
		return -1
	}
	return p.held - 1
}

// Release ends the press on a release of button over button i, or over
// none when i is negative, and returns the button that acts: the one
// pressed when i is that one, or -1. Only a left press is held, so the
// release of another button leaves it held; one that names no button, as
// older mouse encodings send for every button, ends it.
func (p *ButtonPress) Release(button tea.MouseButton, i int) int {
	if button != tea.MouseLeft && button != tea.MouseNone {
		return -1
	}
	held := p.held - 1
	p.held, p.off = 0, false
	if i < 0 || i != held {
		return -1
	}
	return i
}

// HitButtonIndex checks a compositor for a button hit and returns
// the button index, or -1 if no button was hit.
func HitButtonIndex(c *lipgloss.Compositor, x, y int) int {
	if c == nil {
		return -1
	}
	hit := c.Hit(x, y)
	if hit.Empty() {
		return -1
	}
	var idx int
	if _, err := fmt.Sscanf(hit.ID(), "btn_%d", &idx); err != nil {
		return -1
	}
	return idx
}
