package dialog

import (
	"image"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/question"
	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/stretchr/testify/require"
)

func newTestSingleChoice(t *testing.T) *SingleChoice {
	t.Helper()
	s := styles.CharmtonePantera()
	req := question.Question{
		ID:   "q1",
		Type: question.TypeSingleChoice,
		Text: "Pick one",
		Choices: []question.Choice{
			{ID: "a", Label: "Alpha"},
			{ID: "b", Label: "Beta"},
			{ID: "c", Label: "Gamma"},
		},
	}
	return NewSingleChoice(&s, req)
}

func newTestMultiChoice(t *testing.T) *MultiChoice {
	t.Helper()
	s := styles.CharmtonePantera()
	req := question.Question{
		ID:   "q1",
		Type: question.TypeMultiChoice,
		Text: "Pick some",
		Choices: []question.Choice{
			{ID: "a", Label: "Alpha"},
			{ID: "b", Label: "Beta"},
			{ID: "c", Label: "Gamma"},
		},
	}
	return NewMultiChoice(&s, req)
}

// enterKey is the key press used to trigger selection in tests.
var (
	enterKey = tea.KeyPressMsg{Code: tea.KeyEnter}
	spaceKey = tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}
)

// placeholderItem is a choiceItemRenderer stub for buildLines tests
// where only layout (not label content) matters.
func placeholderItem(int, question.Choice, bool, int) string { return "x" }

// fillInRowText builds the choice list and returns the first fill-in
// row's rendered text.
func fillInRowText(t *testing.T, d *SingleChoice, prefix string) string {
	t.Helper()
	lines := d.buildLines(40, prefix, placeholderItem)
	require.GreaterOrEqual(t, d.fillInTop, 0)
	require.Less(t, d.fillInTop, len(lines))
	return lines[d.fillInTop].text
}

// TestFillInPrefixIsThreadedThrough verifies the prompt string a
// component supplies actually reaches the fill-in row. Previously
// buildLines ignored it and recomputed its own, so single-select's
// pink prompt never rendered.
func TestFillInPrefixIsThreadedThrough(t *testing.T) {
	t.Parallel()

	d := newTestSingleChoice(t)
	d.cursorIdx = len(d.Request.Choices) // on the fill-in
	got := fillInRowText(t, d, "MARKER> ")
	require.Contains(t, got, "MARKER>", "buildLines must use the supplied fill-in prompt")
}

// TestFillInBarFollowsSelection verifies the fill-in gutter bar
// tracks the cursor like a choice row, rather than staying lit
// whenever the fill-in holds text.
func TestFillInBarFollowsSelection(t *testing.T) {
	t.Parallel()

	const bar = "┃"
	fillInIdx := 3 // len(choices)

	t.Run("lit when selected via keyboard", func(t *testing.T) {
		t.Parallel()
		d := newTestSingleChoice(t)
		d.cursorIdx = fillInIdx
		require.Contains(t, fillInRowText(t, d, "> "), bar)
	})

	t.Run("dark when it holds text but is not selected", func(t *testing.T) {
		t.Parallel()
		d := newTestSingleChoice(t)
		d.fillIn.SetValue("custom answer")
		d.cursorIdx = 0 // a choice, not the fill-in
		require.NotContains(t, fillInRowText(t, d, "> "), bar,
			"the bar should not stay lit just because the fill-in has text")
	})
}

// TestSuppressedScrollStillClampsBounds verifies that a click that skips the
// snap to the cursor still keeps the offset inside the content, since the
// click can shrink it (a blurred fill-in collapses to one row).
func TestSuppressedScrollStillClampsBounds(t *testing.T) {
	t.Parallel()

	d := newTestMultiChoice(t)
	d.scrollOffset = 6
	d.suppressScroll = true
	d.clampScroll(make([]contentLine, 12), 8)

	require.Equal(t, 4, d.scrollOffset)
	require.False(t, d.suppressScroll)
}

// TestChoiceDrawZeroWidthNoPanic verifies that drawing choice
// questions into a zero-width area doesn't panic. Reserving the
// scrollbar column used to take the content width negative, which
// made strings.Repeat panic while building hit layers.
func TestChoiceDrawZeroWidthNoPanic(t *testing.T) {
	t.Parallel()

	s := styles.CharmtonePantera()
	choices := []question.Choice{
		{ID: "a", Label: "Alpha"},
		{ID: "b", Label: "Beta"},
		{ID: "c", Label: "Gamma"},
	}
	form := NewQuestionForm(&s, question.Request{Questions: []question.Question{
		{ID: "q1", Type: question.TypeSingleChoice, Text: "Pick one", Choices: choices},
		{ID: "q2", Type: question.TypeMultiChoice, Text: "Pick some", Choices: choices},
	}})

	drawers := map[string]interface {
		Draw(uv.Screen, uv.Rectangle) *tea.Cursor
	}{
		"single": newTestSingleChoice(t),
		"multi":  newTestMultiChoice(t),
		"form":   form,
	}
	for name, d := range drawers {
		for _, h := range []int{1, 2, 5} {
			scr := uv.NewScreenBuffer(1, h)
			require.NotPanics(t, func() {
				d.Draw(scr, image.Rect(0, 0, 0, h))
			}, "%s at 0x%d", name, h)
		}
	}
}

// TestChoiceHeightCountsWrappedLabels verifies that a label wrapping
// onto two rows is counted as two, so drawing at the reported height
// shows the whole list with no scrollbar and the question on top.
func TestChoiceHeightCountsWrappedLabels(t *testing.T) {
	t.Parallel()
	s := styles.CharmtonePantera()
	req := question.Question{
		ID: "q", Text: "Which database should we use?",
		Choices: []question.Choice{
			{ID: "a", Label: "PostgreSQL with the pgvector extension enabled"},
			{ID: "b", Label: "SQLite"},
		},
	}
	single := req
	single.Type = question.TypeSingleChoice
	multi := req
	multi.Type = question.TypeMultiChoice
	for name, d := range map[string]questionResponder{
		"single": NewSingleChoice(&s, single),
		"multi":  NewMultiChoice(&s, multi),
	} {
		d.SetFocused(true)
		h := d.Height(40)
		scr := uv.NewScreenBuffer(40, h)
		d.Draw(scr, image.Rect(0, 0, 40, h))
		out := scr.String()
		lines := strings.Split(out, "\n")
		require.Containsf(t, lines[0], "Which database", "%s: question scrolled off:\n%s", name, out)
		require.NotContainsf(t, out, "│", "%s: spurious scrollbar:\n%s", name, out)
		require.Containsf(t, out, "Something else?", "%s:\n%s", name, out)
	}
}

// Scrolling to a low choice on a short viewport keeps the whole
// question visible above the list instead of leaving a fragment.
func TestChoiceListPinsQuestionWhileScrolling(t *testing.T) {
	t.Parallel()
	s := styles.CharmtonePantera()
	d := NewSingleChoice(&s, question.Question{
		ID: "q1", Type: question.TypeSingleChoice,
		Text:        "Which database should we migrate the analytics store to?",
		Description: "This affects the nightly jobs and dashboards.",
		Choices:     []question.Choice{{ID: "a", Label: "Postgres"}, {ID: "b", Label: "MySQL"}, {ID: "c", Label: "SQLite"}},
	})
	d.SetFocused(true)
	d.moveDown()
	d.moveDown()
	for h := 3; h <= 8; h++ {
		scr := uv.NewScreenBuffer(58, h)
		d.Draw(scr, image.Rect(0, 0, 58, h))
		lines := strings.Split(scr.String(), "\n")
		require.Containsf(t, lines[0], "Which database", "h=%d: question scrolled away:\n%s", h, scr.String())
		require.Containsf(t, scr.String(), "SQLite", "h=%d: cursor choice hidden:\n%s", h, scr.String())
	}
}
