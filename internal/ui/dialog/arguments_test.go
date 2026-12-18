package dialog

import (
	"image"
	"strconv"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/commands"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/stretchr/testify/require"
)

func newTestArguments(t *testing.T, description string) *Arguments {
	t.Helper()
	s := styles.CharmtonePantera()
	com := &common.Common{Styles: &s}
	return NewArguments(com, "Review", description, []commands.Argument{
		{ID: "pr", Title: "pr_number", Description: "Pull request number", Required: true},
		{ID: "focus", Title: "focus"},
	}, nil)
}

func drawArguments(a *Arguments, w, h int) []string {
	scr := uv.NewScreenBuffer(w, h)
	a.Draw(scr, image.Rect(0, 0, w, h))
	var rows []string
	for _, l := range strings.Split(scr.String(), "\n") {
		if strings.Contains(l, "│") {
			rows = append(rows, strings.Trim(strings.TrimSpace(l), "│ "))
		}
	}
	return rows
}

// TestArgumentsHelpShowsEsc verifies the help line keeps the esc hint
// on wide and narrow screens instead of truncating it away.
func TestArgumentsHelpShowsEsc(t *testing.T) {
	t.Parallel()
	a := newTestArguments(t, "")
	esc := a.keyMap.Close.Help()
	require.Equal(t, esc.Desc, escLabel(a.ShortHelp()), "esc must be in the help")
	for _, w := range []int{100, 40} {
		a := newTestArguments(t, "")
		scr := uv.NewScreenBuffer(w, 30)
		a.Draw(scr, image.Rect(0, 0, w, 30))
		require.Containsf(t, scr.String(), esc.Key+" "+esc.Desc, "esc hint missing at %d cols:\n%s", w, scr.String())
	}
}

// TestArgumentsSpacing verifies a long description wraps in full with a
// gap before the first field, a single blank row sits above the help,
// a field without a description does not repeat its label as the
// placeholder, and the loading text reads cleanly.
func TestArgumentsSpacing(t *testing.T) {
	t.Parallel()
	desc := "Review the given pull request and leave comments on anything that looks off. " +
		"This description is intentionally long so that it needs several lines to wrap."
	for _, w := range []int{100, 40} {
		a := newTestArguments(t, desc)
		rows := drawArguments(a, w, 30)
		text := strings.Join(rows, "\n")
		require.Containsf(t, strings.Join(strings.Fields(text), " "), "several lines to wrap.", "description cut at %d:\n%s", w, text)

		first := -1
		for i, r := range rows {
			if strings.HasPrefix(r, "Pr Number") {
				first = i
			}
		}
		require.Positive(t, first)
		require.Emptyf(t, rows[first-1], "no gap before the first field at %d:\n%s", w, text)
		for i := 1; i < len(rows); i++ {
			require.Falsef(t, rows[i] == "" && rows[i-1] == "", "double blank row at %d:\n%s", w, text)
		}
		require.NotContainsf(t, text, "> focus", "label repeated as placeholder:\n%s", text)
	}

	a := newTestArguments(t, "")
	a.loading = true
	text := strings.Join(drawArguments(a, 100, 30), "\n")
	require.Contains(t, text, "Generating prompt...")
	require.NotContains(t, text, "  Generating")
}

// TestArgumentsLongDescriptionFitsShortScreen verifies an overlong
// description gives way on a short screen so the dialog still fits and
// the first field stays visible.
func TestArgumentsLongDescriptionFitsShortScreen(t *testing.T) {
	t.Parallel()
	a := newTestArguments(t, strings.Repeat("word ", 120))
	text := strings.Join(drawFits(t, a, 40, 16), "\n")
	require.Contains(t, text, "…")
	require.Contains(t, text, "Pr Number")
}

// TestArgumentsDescriptionBreaksLongWords verifies a URL or path longer
// than the dialog is broken across lines instead of overflowing it.
func TestArgumentsDescriptionBreaksLongWords(t *testing.T) {
	t.Parallel()
	d := newTestArguments(t, "See https://example.com/"+strings.Repeat("a", 120)+" for details.")
	drawFits(t, d, 60, 30)
}

// TestArgumentsNarrowKeepsRightBorder verifies the fields leave room for
// the prompt and cursor so the right border stays whole on narrow
// screens. Previously at 36 columns and below the input ran into it.
func TestArgumentsNarrowKeepsRightBorder(t *testing.T) {
	t.Parallel()
	for _, w := range []int{30, 33, 36, 40} {
		drawFits(t, newTestArguments(t, ""), w, 30)
		drawFits(t, newTestArguments(t, "Review a pull request."), w, 30)
	}
}

// TestArgumentsShortScreenKeepsFocusedField verifies the focused field's
// input stays on screen, ahead of the description, and that the cursor
// is on its row or nil. Previously at 60x10 only the label showed while
// the cursor sat on the help row, at 60x9 the field was blank beside the
// description, and at 60x7 the border was cut.
func TestArgumentsShortScreenKeepsFocusedField(t *testing.T) {
	t.Parallel()
	for _, desc := range []string{"", "Review a pull request and summarize the important changes."} {
		for _, w := range []int{100, 60, 40, 30} {
			for h := 12; h >= 6; h-- {
				a := newTestArguments(t, desc)
				lines := drawFits(t, a, w, h)
				require.Contains(t, strings.Join(lines, "\n"), "> Pull request number", "%dx%d desc=%q", w, h, desc)
				cur := a.Draw(uv.NewScreenBuffer(w, h), image.Rect(0, 0, w, h))
				if cur != nil {
					require.Contains(t, lines[cur.Y], "> Pull request number", "%dx%d desc=%q", w, h, desc)
				}
			}
		}
	}
}

func compactDialog(t *testing.T) *Arguments {
	t.Helper()
	s := styles.CharmtonePantera()
	return NewArguments(
		&common.Common{Styles: &s},
		"Compact Session",
		"Optional: tell the checkpoint what to emphasize.",
		compactArguments(),
		ActionSummarize{SessionID: "s-1"},
	)
}

// TestCompactDialogSubmitsEmpty is the whole reason the field is optional: a
// user who wants an ordinary compaction presses enter and gets one, instead of
// being told a required argument is missing.
func TestCompactDialogSubmitsEmpty(t *testing.T) {
	action := compactDialog(t).HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter})

	submitted, ok := action.(ActionSummarize)
	require.True(t, ok, "enter must hand the compaction back so the UI can start it")
	require.Equal(t, "s-1", submitted.SessionID)
	require.Empty(t, submitted.Instructions)
}

// TestCompactDialogCarriesInstructions checks the text reaches the compaction
// itself, not only the generic argument map.
func TestCompactDialogCarriesInstructions(t *testing.T) {
	dialog := compactDialog(t)
	dialog.inputs[0].SetValue("focus on the failing tests")

	submitted, ok := dialog.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter}).(ActionSummarize)
	require.True(t, ok)
	require.Equal(t, "focus on the failing tests", submitted.Instructions)
	require.Equal(t, "focus on the failing tests", submitted.Args[CompactInstructionsArg])
}

// TestCompactArgumentIsOptional is the data behind the label and the missing
// warning: both key off Required.
func TestCompactArgumentIsOptional(t *testing.T) {
	arguments := compactArguments()
	require.Len(t, arguments, 1)
	require.False(t, arguments[0].Required)
}

// TestArgumentsInputFillsDialog verifies the input spans the whole dialog
// instead of stopping short of the right edge. Previously a short label left
// the input at its minimum width inside a wider dialog.
func TestArgumentsInputFillsDialog(t *testing.T) {
	t.Parallel()
	for _, w := range []int{40, 100} {
		a := compactDialog(t)
		drawFits(t, a, w, 30)
		in := a.inputs[0]
		require.Equalf(t, a.viewport.Width(), lipgloss.Width(in.Prompt)+in.Width()+1,
			"input does not fill the dialog at %d cols", w)
	}
}

// TestArgumentsPointer verifies that a click on a field focuses it, and that
// the fields' scrollbar drags them, leaving the focused field out of view
// until a key brings it back.
func TestArgumentsPointer(t *testing.T) {
	t.Parallel()
	s := styles.CharmtonePantera()
	var args []commands.Argument
	for i := range 10 {
		args = append(args, commands.Argument{ID: strconv.Itoa(i), Title: "arg " + strconv.Itoa(i)})
	}
	a := NewArguments(&common.Common{Styles: &s}, "Args", "", args, ActionRunCustomCommand{})
	area := image.Rect(0, 0, 80, 24)
	scr := uv.NewScreenBuffer(80, 24)
	a.Draw(scr, area)

	rows := a.rows
	require.Contains(t, scr.Line(rows.Min.Y).String(), "Arg 0", "the fields start where the pointer looks for them")
	a.HandleMsg(click(rows.Min.X+4, rows.Min.Y+2*argumentsFieldHeight+1, tea.MouseLeft))
	require.Equal(t, 2, a.focused, "a click on an input focuses it")
	a.HandleMsg(click(rows.Min.X+4, rows.Min.Y+argumentsFieldHeight-1, tea.MouseLeft))
	require.Equal(t, 2, a.focused, "a click between fields focuses none")

	bar := a.bar.area
	require.Equal(t, styles.ScrollbarThumb, scr.CellAt(bar.Min.X, bar.Min.Y).Content, "the bar is drawn where the pointer grabs it")
	require.True(t, a.Hover(bar.Min.X, bar.Min.Y), "the bar lights up under the pointer")
	a.HandleMsg(click(bar.Min.X, bar.Max.Y-1, tea.MouseLeft))
	a.HandleMsg(tea.MouseReleaseMsg{X: bar.Min.X, Y: bar.Max.Y - 1, Button: tea.MouseLeft})
	require.True(t, a.viewport.AtBottom(), "a press at the end of the track scrolls to the end")
	require.Nil(t, a.Draw(scr, area), "drawing keeps where the bar scrolled to, with the focused input out of view")
	require.True(t, a.viewport.AtBottom())

	a.HandleMsg(tea.KeyPressMsg{Code: 'x', Text: "x"})
	require.NotNil(t, a.Draw(scr, area), "a key brings the focused input back")
	require.Equal(t, "x", a.inputs[2].Value())
}

// TestArgumentsWheel verifies that the wheel scrolls the fields by as far
// as it turned, and only while the pointer is over them or their
// scrollbar.
func TestArgumentsWheel(t *testing.T) {
	t.Parallel()
	s := styles.CharmtonePantera()
	var args []commands.Argument
	for i := range 10 {
		args = append(args, commands.Argument{ID: strconv.Itoa(i), Title: "arg " + strconv.Itoa(i)})
	}
	a := NewArguments(&common.Common{Styles: &s}, "Args", "", args, ActionRunCustomCommand{})
	drawScreen(a, image.Rect(0, 0, 80, 24))

	a.HandleMsg(wheelAt(0, 0, 0, 6))
	require.Zero(t, a.viewport.YOffset(), "the wheel off the dialog scrolls nothing")
	a.HandleMsg(wheelAt(a.rows.Min.X+4, a.rows.Min.Y, 0, 6))
	require.Equal(t, 6, a.viewport.YOffset(), "over the fields it scrolls as far as it turned")
	a.HandleMsg(wheelAt(a.bar.area.Min.X, a.bar.area.Min.Y, 0, -2))
	require.Equal(t, 4, a.viewport.YOffset(), "and over their scrollbar")
}
