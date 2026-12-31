package dialog

import (
	"image"
	"image/color"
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
	return NewCompactArguments(&common.Common{Styles: &s}, ActionSummarize{SessionID: "s-1"}, true)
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

// TestCompactDialogSuggestion verifies a suggestion is only a hint until tab
// accepts it, never replaces typed text, and does not resize the dialog.
func TestCompactDialogSuggestion(t *testing.T) {
	t.Parallel()
	enter, tab := tea.KeyPressMsg{Code: tea.KeyEnter}, tea.KeyPressMsg{Code: tea.KeyTab}
	const suggestion = "keep the login redirect bug and its failing test"

	d := compactDialog(t)
	before := drawFits(t, d, 100, 30)
	require.Contains(t, strings.Join(before, "\n"), "> e.g. focus on the failing tests")
	require.NotContains(t, strings.Join(before, "\n"), "Instructions")
	require.NotContains(t, strings.Join(before, "\n"), "tab")

	d.SetSuggestion("")
	require.Equal(t, before, drawFits(t, d, 100, 30))

	d.SetSuggestion(suggestion)
	after := drawFits(t, d, 100, 30)
	require.Contains(t, strings.Join(after, "\n"), "> "+suggestion)
	require.Contains(t, strings.Join(after, "\n"), "enter compact • esc exit • ctrl+r preview • tab use suggestion", "every hint fits")
	require.Equal(t, lipgloss.Width(strings.TrimSpace(before[len(before)/2])), lipgloss.Width(strings.TrimSpace(after[len(after)/2])))
	cur := d.Draw(uv.NewScreenBuffer(100, 30), image.Rect(0, 0, 100, 30))
	require.NotNil(t, cur)
	require.Contains(t, after[cur.Y], suggestion, "the cursor is on the input row")

	require.Empty(t, d.HandleMsg(enter).(ActionSummarize).Instructions, "enter alone does not accept it")
	d.HandleMsg(tab)
	require.Equal(t, suggestion, d.HandleMsg(enter).(ActionSummarize).Instructions)

	d = compactDialog(t)
	d.inputs[0].SetValue("mine")
	d.SetSuggestion(suggestion)
	d.HandleMsg(tab)
	require.Equal(t, "mine", d.HandleMsg(enter).(ActionSummarize).Instructions)
}

// TestCompactDialogAwaitsSuggestion verifies the dialog shows that a suggestion
// is on its way without changing size or getting in the way of typing, and
// goes back to the example when none comes.
func TestCompactDialogAwaitsSuggestion(t *testing.T) {
	t.Parallel()
	d := compactDialog(t)
	idle := drawFits(t, d, 100, 30)
	draw := func() string { return strings.Join(drawFits(t, d, 100, 30), "\n") }

	tick := d.AwaitSuggestion()
	require.NotNil(t, tick)
	require.Contains(t, draw(), awaitingSuggestion)
	require.NotContains(t, draw(), "> ")
	require.Len(t, drawFits(t, d, 100, 30), len(idle))
	first := draw()
	next, ok := d.HandleMsg(tick()).(ActionCmd)
	require.True(t, ok)
	require.NotNil(t, next.Cmd, "the spinner keeps going")
	require.NotEqual(t, first, draw())

	d.HandleMsg(tea.KeyPressMsg{Code: 'x', Text: "x"})
	require.Contains(t, draw(), "> x")
	d.inputs[0].SetValue("")

	d.SetSuggestion("")
	require.Equal(t, idle, drawFits(t, d, 100, 30))
	require.Nil(t, d.HandleMsg(tick()), "the spinner stops")
}

// TestCompactDialogPreview verifies ctrl+r previews with the typed text, and
// does nothing in a compact dialog that cannot preview or in other dialogs.
func TestCompactDialogPreview(t *testing.T) {
	t.Parallel()
	preview := tea.KeyPressMsg{Code: 'r', Mod: tea.ModCtrl}

	d := compactDialog(t)
	d.inputs[0].SetValue("the plan")
	require.Equal(t, ActionPreviewSummarize{SessionID: "s-1", Instructions: "the plan"}, d.HandleMsg(preview))

	d = NewCompactArguments(d.com, ActionSummarize{SessionID: "s-1"}, false)
	require.NotContains(t, strings.Join(drawFits(t, d, 100, 30), "\n"), "preview")
	for _, other := range []*Arguments{d, newTestArguments(t, "")} {
		_, ok := other.HandleMsg(preview).(ActionPreviewSummarize)
		require.False(t, ok)
	}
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

// TestCompactDialogInstructionColor verifies the instruction is drawn like the
// one in the other prompts, not like the label of an unfocused field.
func TestCompactDialogInstructionColor(t *testing.T) {
	t.Parallel()
	d := compactDialog(t)
	scr := uv.NewScreenBuffer(100, 30)
	d.Draw(scr, image.Rect(0, 0, 100, 30))
	for y, row := range strings.Split(scr.String(), "\n") {
		before, _, found := strings.Cut(row, "Optional:")
		if !found {
			continue
		}
		cell := scr.CellAt(lipgloss.Width(before), y)
		require.Equal(t, "O", cell.Content)
		want := color.RGBAModel.Convert(d.com.Styles.Dialog.PromptMessage.GetForeground())
		require.Equal(t, want, color.RGBAModel.Convert(cell.Style.Fg))
		return
	}
	require.Fail(t, "instruction not drawn")
}
