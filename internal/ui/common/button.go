package common

import (
	"fmt"
	"strings"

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
	// Dangerous paints the selected button in the negative palette, for
	// approvals whose consequences the user should not accept by reflex.
	Dangerous bool
	// Inactive marks a button inside a prompt that is not in the active
	// pane. It renders lighter than the plain blurred style so the
	// choices stay legible while the chat has focus.
	Inactive bool
	// Padding inner horizontal padding defaults to 2 if this is 0
	Padding int
}

// Button creates a button with an underlined character and selection state
func Button(t *styles.Styles, opts ButtonOpts) string {
	// Select style based on selection/hover state.
	style := t.Button.Blurred
	focused := t.Button.Focused
	if opts.Dangerous {
		focused = t.Button.Negative
	}
	if opts.Selected && opts.Hovered {
		style = focused.Bold(true)
	} else if opts.Hovered {
		style = t.Button.Hovered.Bold(true)
	} else if opts.Selected {
		style = focused
	} else if opts.Inactive {
		style = t.Button.Inactive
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
