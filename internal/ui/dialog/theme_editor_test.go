package dialog

import (
	"strings"
	"testing"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/stretchr/testify/require"
)

// TestThemeEditorFitsArea verifies the theme editor, help line and border
// included, fits within the screen at common and short sizes.
func TestThemeEditorFitsArea(t *testing.T) {
	t.Parallel()
	for _, sz := range [][2]int{{100, 30}, {40, 30}, {100, 12}} {
		drawFits(t, NewThemeEditor(newPickerTestCommon(), "charmtone-panther"), sz[0], sz[1])
	}
}

// TestThemeEditorScrollbarAgainstBorder verifies the theme editor's
// scrollbar sits against the right border like other pickers.
func TestThemeEditorScrollbarAgainstBorder(t *testing.T) {
	t.Parallel()
	lines := drawFits(t, NewThemeEditor(newPickerTestCommon(), "charmtone-panther"), 100, 30)
	require.Contains(t, strings.Join(lines, "\n"), "┃│")
}

// TestThemeEditorTallerListClampsScroll verifies that growing the slot list
// while the last slot is selected does not leave it scrolled past the end.
func TestThemeEditorTallerListClampsScroll(t *testing.T) {
	t.Parallel()
	ed := &ThemeEditor{slots: newPaletteSlots()}
	ed.index = len(ed.slots) - 1

	ed.keepSelectedVisible(5)
	ed.keepSelectedVisible(18)

	require.Equal(t, len(ed.slots)-18, ed.scroll)
}

// TestThemeEditorNarrowSlotsStayOneLine verifies each slot stays on one
// line on a narrow screen, its name column shrinking instead, and that
// the cursor lands on the selected slot's value inside the screen.
// Previously at 30 columns every slot wrapped onto two lines and the
// cursor sat past the right edge.
func TestThemeEditorNarrowSlotsStayOneLine(t *testing.T) {
	t.Parallel()
	for _, w := range []int{30, 34, 36, 40} {
		ed := NewThemeEditor(newPickerTestCommon(), "charmtone-panther")
		lines := drawFits(t, ed, w, 30)
		text := strings.Join(lines, "\n")
		require.Contains(t, text, "primary", "width %d", w)
		require.Contains(t, text, "secondary", "width %d", w)
		for i, l := range lines {
			if strings.HasPrefix(strings.TrimSpace(l), "│ primary ") {
				require.Contains(t, l, "Charple", "width %d", w)
				require.Contains(t, lines[i+1], "secondary", "width %d: slot wrapped", w)
			}
		}
		scr := uv.NewScreenBuffer(w, 30)
		cur := ed.Draw(scr, scr.Bounds())
		require.NotNil(t, cur)
		require.Less(t, cur.X, w, "width %d", w)
		require.Contains(t, lines[cur.Y], "│ primary ", "width %d", w)
	}
}
