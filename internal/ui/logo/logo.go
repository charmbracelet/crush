// Package logo renders a Crush wordmark in a stylized way.
package logo

import (
	"fmt"
	"image/color"
	"math/rand/v2"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/x/ansi"
)

// letterform represents a letterform. It can be stretched horizontally by
// a given amount via the boolean argument.
type letterform func(bool) string

const diag = `╱`

// Opts are the options for rendering the Crush wordmark.
type Opts struct {
	// WordmarkColor is the single color the wordmark is painted in. The
	// wordmark is shape, not a gradient: one accent, solid.
	WordmarkColor color.Color
	Width         int  // width of the rendered wordmark, used for truncation
	Hyper         bool // whether it is Crush or Hypercrush

	// When true, stretch a random letterform on each render. Has no effect in
	// compact mode. Mainly for testing. In production you will want to cache
	// the stretched letterform to keep the logo from jittering on resize.
	Unstable bool
}

// Render renders the Crush wordmark. Set the argument to true to render
// the narrow version, intended for use in a sidebar.
//
// The compact argument determines whether it renders compact for the sidebar
// or wider for the main pane.
//
// The wordmark is painted in one solid accent color: the gradient ramp,
// the Charm™ and version meta row and the diagonal hatch fields are gone,
// because a working-view brand mark earns its cells through shape alone.
func Render(compact bool, o Opts) string {
	fg := func(c color.Color, s string) string {
		return lipgloss.NewStyle().Foreground(c).Render(s)
	}

	// Title.
	const spacing = 1
	var hyperLetterforms []letterform
	if o.Hyper {
		hyperLetterforms = []letterform{
			LetterH,
			LetterYAlt,
			LetterP,
			LetterE,
			LetterR,
		}
	}
	crushLetterforms := []letterform{
		LetterC,
		LetterR,
		LetterU,
		LetterSAlt,
		LetterH,
	}
	if o.Hyper && !compact {
		crushLetterforms = append(hyperLetterforms, crushLetterforms...)
	}

	stretchIndex := -1 // -1 means no stretching.
	if !compact && !o.Unstable {
		// Always stretch the same letterform, which is picked once at random.
		stretchIndex = cachedRandN(len(crushLetterforms))
	} else if !compact && o.Unstable {
		// Stretch a random letterform on every render.
		stretchIndex = rand.IntN(len(crushLetterforms))
	}
	crush := renderWord(spacing, stretchIndex, crushLetterforms...)
	if o.Hyper && compact {
		crush = renderWord(spacing, stretchIndex, hyperLetterforms...) + "\n" + crush
	}

	b := new(strings.Builder)
	for r := range strings.SplitSeq(crush, "\n") {
		fmt.Fprintln(b, fg(o.WordmarkColor, r))
	}
	crush = strings.TrimSpace(b.String())

	if o.Width > 0 {
		// Truncate the wordmark to the specified width.
		lines := strings.Split(crush, "\n")
		for i, line := range lines {
			lines[i] = ansi.Truncate(line, o.Width, "")
		}
		crush = strings.Join(lines, "\n")
	}
	return crush
}

// SmallRender renders the wordmark for the sidebar: the solid accent
// pixel mark, with no hatch and no brand meta row.
func SmallRender(t *styles.Styles, o Opts) string {
	name := "Crush"
	if o.Hyper {
		name = "HYPERCRUSH"
	}
	return lipgloss.NewStyle().
		Foreground(o.WordmarkColor).
		Bold(true).
		Render(name)
}
