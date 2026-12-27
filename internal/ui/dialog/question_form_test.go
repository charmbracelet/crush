package dialog

import (
	"image"
	"strings"
	"testing"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/question"
	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/stretchr/testify/require"
)

func newTestBatchForm(t *testing.T) (*QuestionForm, *bool) {
	t.Helper()
	s := styles.CharmtonePantera()
	form := NewQuestionForm(&s, question.Request{
		ID: "b1",
		Questions: []question.Question{
			{
				ID:   "q1",
				Type: question.TypeSingleChoice,
				Text: "Pick one",
				Choices: []question.Choice{
					{ID: "a", Label: "Alpha"},
					{ID: "b", Label: "Beta"},
				},
			},
			{ID: "q2", Type: question.TypeYesNo, Text: "Sure?"},
		},
	})
	form.SetFocused(true)
	cancelled := false
	form.OnCancel = func() { cancelled = true }
	return form, &cancelled
}

func helpFor(bindings []key.Binding, k string) string {
	for _, b := range bindings {
		if b.Help().Key == k {
			return b.Help().Desc
		}
	}
	return ""
}

// TestQuestionAlignment verifies every question type wraps its text
// with a hanging indent under the first word and indents descriptions
// to the same gutter as the choices, at the reported height.
func TestQuestionAlignment(t *testing.T) {
	t.Parallel()
	s := styles.CharmtonePantera()
	text := "Should we migrate the analytics store to Postgres this sprint?"
	desc := "This affects the nightly jobs and the dashboards team."
	comps := map[string]questionResponder{
		"single": NewSingleChoice(&s, question.Question{
			ID: "q", Type: question.TypeSingleChoice, Text: text, Description: desc,
			Choices: []question.Choice{{ID: "a", Label: "Yes"}},
		}),
		"yesno":    NewYesNo(&s, question.Question{ID: "q", Type: question.TypeYesNo, Text: text, Description: desc}),
		"freetext": NewFreeText(&s, question.Question{ID: "q", Type: question.TypeFreeText, Text: text, Description: desc}),
		"confirm": NewConfirmComponent(&s, text, desc, []string{"One"},
			[]question.Question{{ID: "q"}}, []*question.Answer{nil}),
	}
	for name, q := range comps {
		q.SetFocused(true)
		h := q.Height(40)
		scr := uv.NewScreenBuffer(40, h)
		q.Draw(scr, image.Rect(0, 0, 40, h))
		lines := strings.Split(scr.String(), "\n")
		textCol := strings.Index(lines[0], "Should")
		require.Positive(t, textCol, name)
		require.Equalf(t, strings.Repeat(" ", textCol), lines[1][:textCol], "%s: wrapped question not hung:\n%s", name, scr.String())
		require.NotEqualf(t, ' ', rune(lines[1][textCol]), "%s: continuation misaligned:\n%s", name, scr.String())
		for _, l := range lines {
			if strings.Contains(l, "nightly jobs") {
				require.Truef(t, strings.HasPrefix(l, questionGutter) && l[len(questionGutter)] != ' ',
					"%s: description not on the gutter: %q", name, l)
			}
		}
	}
}

func TestQuestionFormEscInFillInKeepsBatch(t *testing.T) {
	t.Parallel()
	form, cancelled := newTestBatchForm(t)

	// Move to the fill-in, activate it, and type an answer.
	form.HandleKey(tea.KeyPressMsg{Code: tea.KeyUp})
	form.HandleKey(enterKey)
	sc := form.questions[0].(*SingleChoice)
	require.True(t, sc.fillIn.Focused())
	form.HandleKey(tea.KeyPressMsg{Code: 'x', Text: "x"})
	require.Equal(t, "back", helpFor(form.ShortHelp(), "esc"))

	done, _ := form.HandleKey(tea.KeyPressMsg{Code: tea.KeyEscape})
	require.False(t, done)
	require.False(t, *cancelled, "esc in the fill-in must not cancel the batch")
	require.False(t, sc.fillIn.Focused())
	require.Equal(t, "x", sc.fillIn.Value())
	require.Equal(t, 0, form.activeIdx, "esc must not advance to the next question")

	// A second esc, with nothing focused, cancels.
	done, _ = form.HandleKey(tea.KeyPressMsg{Code: tea.KeyEscape})
	require.True(t, done)
	require.True(t, *cancelled)
}

func TestQuestionFormEscInEmptyFreeTextCancels(t *testing.T) {
	t.Parallel()
	s := styles.CharmtonePantera()
	form := NewQuestionForm(&s, question.Request{
		ID: "b1",
		Questions: []question.Question{
			{ID: "q1", Type: question.TypeFreeText, Text: "Why?"},
		},
	})
	cancelled := false
	form.OnCancel = func() { cancelled = true }
	form.SetFocused(true)

	ft := form.questions[0].(*FreeText)
	require.True(t, ft.editor.Focused())
	require.Equal(t, "cancel", helpFor(form.ShortHelp(), "esc"))

	done, _ := form.HandleKey(tea.KeyPressMsg{Code: tea.KeyEscape})
	require.True(t, done)
	require.True(t, cancelled)
}

func TestQuestionFormEscInFilledFreeTextKeepsBatch(t *testing.T) {
	t.Parallel()
	s := styles.CharmtonePantera()
	form := NewQuestionForm(&s, question.Request{
		ID: "b1",
		Questions: []question.Question{
			{ID: "q1", Type: question.TypeFreeText, Text: "Why?"},
		},
	})
	cancelled := false
	form.OnCancel = func() { cancelled = true }
	form.SetFocused(true)

	ft := form.questions[0].(*FreeText)
	form.HandleKey(tea.KeyPressMsg{Code: 'x', Text: "x"})
	require.Equal(t, "back", helpFor(form.ShortHelp(), "esc"))

	done, _ := form.HandleKey(tea.KeyPressMsg{Code: tea.KeyEscape})
	require.False(t, done)
	require.False(t, cancelled, "esc in a filled free-text field must not cancel the batch")
	require.False(t, ft.editor.Focused())
	require.Equal(t, "x", ft.editor.Value())

	done, _ = form.HandleKey(tea.KeyPressMsg{Code: tea.KeyEscape})
	require.True(t, done)
	require.True(t, cancelled)
}

func TestQuestionFormEscInNoteKeepsBatch(t *testing.T) {
	t.Parallel()
	form, cancelled := newTestBatchForm(t)

	form.switchTab(1)
	form.HandleKey(tea.KeyPressMsg{Code: 'n', Mod: tea.ModAlt})
	yn := form.questions[1].(*YesNo)
	require.True(t, yn.noteEditor.Focused())
	form.HandleKey(tea.KeyPressMsg{Code: 'h', Text: "h"})
	require.Equal(t, "back", helpFor(form.ShortHelp(), "esc"))

	done, _ := form.HandleKey(tea.KeyPressMsg{Code: tea.KeyEscape})
	require.False(t, done)
	require.False(t, *cancelled, "esc in a note must not cancel the batch")
	require.Equal(t, "h", yn.notes[question.QuestionNoteKey])
}

// TestInlineQuestionEscLabels verifies each inline question labels esc
// by what it does: it cancels the batch from a question, goes back from
// the confirm tab, and goes back from the plan feedback editor.
func TestInlineQuestionEscLabels(t *testing.T) {
	t.Parallel()
	form, _ := newTestBatchForm(t)
	require.Equal(t, "cancel", helpFor(form.ShortHelp(), "esc"), "choice question")
	form.switchTab(1)
	require.Equal(t, "cancel", helpFor(form.ShortHelp(), "esc"), "yes/no question")
	form.switchTab(2)
	require.Equal(t, "back", helpFor(form.ShortHelp(), "esc"), "confirm tab")

	p := newTestPlanHandoff()
	p.HandleKey(tea.KeyPressMsg{Code: 'n', Text: "n"})
	require.Equal(t, "back", helpFor(p.ShortHelp(), "esc"), "plan feedback editor")
}

// TestNewlineHintMatchesAcrossEditors verifies free-text answers and
// plan feedback advertise the same newline key.
func TestNewlineHintMatchesAcrossEditors(t *testing.T) {
	t.Parallel()
	s := styles.CharmtonePantera()
	ft := NewFreeText(&s, question.Question{ID: "q", Type: question.TypeFreeText, Text: "Why?"})
	ft.SetFocused(true)
	p := newTestPlanHandoff()
	p.HandleKey(tea.KeyPressMsg{Code: 'n', Text: "n"})
	require.Equal(t, "newline", helpFor(ft.ShortHelp(), "ctrl+j"))
	require.Equal(t, "newline", helpFor(p.ShortHelp(), "ctrl+j"))
}

// TestQuestionLabelsTruncateByWidth verifies auto tab labels are cut by
// width with an ellipsis, and the confirm summary names the full
// question instead of the clipped tab label.
func TestQuestionLabelsTruncateByWidth(t *testing.T) {
	t.Parallel()
	require.Equal(t, "Use Postgres", shortLabel("Use Postgres"))
	long := shortLabel("Use Postgres for the analytics store?")
	require.True(t, strings.HasSuffix(long, "…"), long)
	require.Greater(t, len(long), len("Use Postgres for"))

	s := styles.CharmtonePantera()
	form := NewQuestionForm(&s, question.Request{
		ID: "b",
		Questions: []question.Question{
			{ID: "q1", Type: question.TypeYesNo, Text: "Use Postgres for the analytics store?"},
			{ID: "q2", Type: question.TypeYesNo, Text: "Deploy now?"},
		},
	})
	require.Equal(t, "Use Postgres for the analytics store?", form.confirmComp.QuestionLabels[0])
}

// TestQuestionChildrenLeaveCancelToForm verifies a question lists esc
// only while a text field or note has it, so the form alone supplies
// the cancel hint, and that an unused esc reaches the form unhandled.
func TestQuestionChildrenLeaveCancelToForm(t *testing.T) {
	t.Parallel()
	form, _ := newTestBatchForm(t)
	sc := form.questions[0].(*SingleChoice)
	require.Empty(t, helpFor(sc.ShortHelp(), "esc"))
	_, handled, _ := sc.HandleKey(tea.KeyPressMsg{Code: tea.KeyEscape})
	require.False(t, handled, "esc outside a text field is the form's")

	sc.HandleKey(tea.KeyPressMsg{Code: tea.KeyUp})
	sc.HandleKey(enterKey)
	require.True(t, sc.fillIn.Focused())
	require.Equal(t, "back", helpFor(sc.ShortHelp(), "esc"))
	_, handled, _ = sc.HandleKey(tea.KeyPressMsg{Code: tea.KeyEscape})
	require.True(t, handled, "esc in the fill-in closes it")
}

// A short tabbed form folds its bordered tabs into a one-row label
// rather than drawing part of a border or leaving content no rows.
func TestQuestionFormShortHeightCompactsTabs(t *testing.T) {
	t.Parallel()
	for h := 1; h <= 8; h++ {
		form, _ := newTestBatchForm(t)
		scr := uv.NewScreenBuffer(80, h)
		form.Draw(scr, image.Rect(0, 0, 80, h))
		out := scr.String()
		tops := strings.Count(out, "╭")
		require.Falsef(t, tops > 0 && !strings.ContainsAny(out, "┘┴"), "h=%d: partial tab border:\n%s", h, out)
		if h >= 7 {
			require.Positivef(t, tops, "h=%d: bordered tabs expected:\n%s", h, out)
			continue
		}
		require.Zerof(t, tops, "h=%d: bordered tabs need more rows:\n%s", h, out)
		if h >= 2 {
			require.Containsf(t, out, "· 1/3", "h=%d: compact tab label missing:\n%s", h, out)
			require.Containsf(t, out, "Pick one", "h=%d: question missing:\n%s", h, out)
		}
	}
}

// A form with no room for content shows no cursor, and a cursor it
// does show stays inside its area.
func TestQuestionFormCursorStaysInArea(t *testing.T) {
	t.Parallel()
	s := styles.CharmtonePantera()
	for h := 0; h <= 8; h++ {
		form := NewQuestionForm(&s, question.Request{ID: "b", Questions: []question.Question{
			{ID: "q1", Type: question.TypeYesNo, Text: "Sure?"},
			{ID: "q2", Type: question.TypeFreeText, Text: "Anything else?"},
		}})
		form.SetFocused(true)
		form.HandleKey(tea.KeyPressMsg{Code: ']', Text: "]"})
		scr := uv.NewScreenBuffer(80, max(h, 1))
		cur := form.Draw(scr, image.Rect(0, 0, 80, h))
		if h == 0 {
			require.Nil(t, cur, "no content rows, no cursor")
			continue
		}
		if cur != nil {
			require.Lessf(t, cur.Y, h, "h=%d: cursor below the form", h)
		}
	}
}

// printableKey builds a key press for a printable character.
func printableKey(r rune) tea.KeyPressMsg {
	return tea.KeyPressMsg{Code: r, Text: string(r)}
}

// newTestForm builds a question form from the given questions.
func newTestForm(t *testing.T, questions ...question.Question) *QuestionForm {
	t.Helper()
	s := styles.CharmtonePantera()
	return NewQuestionForm(&s, question.Request{ID: "batch", Questions: questions})
}

func singleChoiceQuestion(id string) question.Question {
	return question.Question{
		ID:   id,
		Type: question.TypeSingleChoice,
		Text: "Pick one",
		Choices: []question.Choice{
			{ID: "a", Label: "Alpha"},
			{ID: "b", Label: "Beta"},
		},
	}
}

func multiChoiceQuestion(id string) question.Question {
	q := singleChoiceQuestion(id)
	q.Type = question.TypeMultiChoice
	return q
}

func freeTextQuestion(id string) question.Question {
	return question.Question{
		ID:   id,
		Type: question.TypeFreeText,
		Text: "Explain",
	}
}

// choiceListOf returns the choice list of the active tab, failing the
// test if the active tab is not a choice question.
func choiceListOf(t *testing.T, f *QuestionForm) *choiceList {
	t.Helper()
	switch c := f.questions[f.activeIdx].(type) {
	case *SingleChoice:
		return &c.choiceList
	case *MultiChoice:
		return &c.choiceList
	default:
		t.Fatalf("active tab is not a choice question: %T", f.questions[f.activeIdx])
		return nil
	}
}

// moveOntoFillIn navigates the active tab's cursor onto the fill-in row.
func moveOntoFillIn(t *testing.T, f *QuestionForm) {
	t.Helper()
	cl := choiceListOf(t, f)
	for !cl.isFillIn() {
		f.HandleKey(tea.KeyPressMsg{Code: tea.KeyDown})
	}
	require.True(t, cl.isFillIn(), "cursor should be on the fill-in row")
}

// TestFormTabKeysSwitchTabsWhenNotEditing verifies that [ and ] keep
// switching tabs while no text input is being edited.
func TestFormTabKeysSwitchTabsWhenNotEditing(t *testing.T) {
	t.Parallel()

	f := newTestForm(t, singleChoiceQuestion("q1"), singleChoiceQuestion("q2"))
	require.Equal(t, 0, f.activeIdx)

	f.HandleKey(printableKey(']'))
	require.Equal(t, 1, f.activeIdx, "']' should move to the next tab")

	f.HandleKey(printableKey('['))
	require.Equal(t, 0, f.activeIdx, "'[' should move to the previous tab")
}

// TestFillInRequiresEnterToActivate verifies that moving onto the
// fill-in row only highlights it, and that enter starts text entry.
func TestFillInRequiresEnterToActivate(t *testing.T) {
	t.Parallel()

	f := newTestForm(t, singleChoiceQuestion("q1"), singleChoiceQuestion("q2"))
	cl := choiceListOf(t, f)

	moveOntoFillIn(t, f)
	require.False(t, cl.fillIn.Focused(), "navigation must not start text entry")
	require.False(t, f.activeEditing())

	done, _ := f.HandleKey(enterKey)
	require.False(t, done, "activating the fill-in should not submit")
	require.True(t, cl.fillIn.Focused(), "enter should activate text entry")
	require.True(t, f.activeEditing())
}

// TestBracketsReachFillInWhileEditing verifies the reported bug: while
// the fill-in is being edited, [ and ] are typed instead of switching
// tabs, and the form stops advertising the tab bindings.
func TestBracketsReachFillInWhileEditing(t *testing.T) {
	t.Parallel()

	f := newTestForm(t, singleChoiceQuestion("q1"), singleChoiceQuestion("q2"))
	cl := choiceListOf(t, f)

	moveOntoFillIn(t, f)
	f.HandleKey(enterKey)
	require.True(t, cl.fillIn.Focused())

	f.HandleKey(printableKey('['))
	f.HandleKey(printableKey(']'))

	require.Equal(t, 0, f.activeIdx, "brackets must not switch tabs while editing")
	require.Equal(t, "[]", cl.fillIn.Value(), "brackets must reach the fill-in")

	for _, b := range f.ShortHelp() {
		require.NotContains(t, b.Keys(), "[", "tab bindings must be unbound while editing")
		require.NotContains(t, b.Keys(), "]", "tab bindings must be unbound while editing")
	}
}

// TestEnterAcceptsFillInAndRestoresTabKeys verifies that enter accepts
// the fill-in input and that tab keys work again afterwards.
func TestEnterAcceptsFillInAndRestoresTabKeys(t *testing.T) {
	t.Parallel()

	f := newTestForm(t, singleChoiceQuestion("q1"), singleChoiceQuestion("q2"))
	cl := choiceListOf(t, f)

	moveOntoFillIn(t, f)
	f.HandleKey(enterKey)
	f.HandleKey(printableKey('x'))

	done, _ := f.HandleKey(enterKey)
	require.False(t, done, "a multi-question batch waits for confirmation")
	require.False(t, cl.fillIn.Focused(), "enter must leave text entry")
	require.Equal(t, 1, f.activeIdx, "the answer should advance to the next tab")

	f.HandleKey(printableKey('['))
	require.Equal(t, 0, f.activeIdx, "'[' should switch tabs once editing stops")
}

// TestEscReturnsToSelectionWithoutSubmitting verifies that escape
// leaves text entry, keeps the typed text, and stays on the same tab.
func TestEscReturnsToSelectionWithoutSubmitting(t *testing.T) {
	t.Parallel()

	f := newTestForm(t, singleChoiceQuestion("q1"), singleChoiceQuestion("q2"))
	cl := choiceListOf(t, f)

	moveOntoFillIn(t, f)
	f.HandleKey(enterKey)
	f.HandleKey(printableKey('x'))

	done, _ := f.HandleKey(tea.KeyPressMsg{Code: tea.KeyEsc})
	require.False(t, done, "esc must not submit")
	require.Equal(t, 0, f.activeIdx, "esc must stay on the same tab")
	require.False(t, cl.fillIn.Focused(), "esc must leave text entry")
	require.Equal(t, "x", cl.fillIn.Value(), "esc must keep the typed text")

	f.HandleKey(printableKey(']'))
	require.Equal(t, 1, f.activeIdx, "']' should switch tabs once editing stops")
}

// TestMultiFillInEnterAcceptsWithoutSubmitting verifies that in a
// multi-choice question, enter accepts the fill-in text but leaves the
// question active so choices can still be toggled.
func TestMultiFillInEnterAcceptsWithoutSubmitting(t *testing.T) {
	t.Parallel()

	f := newTestForm(t, multiChoiceQuestion("q1"), singleChoiceQuestion("q2"))
	cl := choiceListOf(t, f)

	moveOntoFillIn(t, f)
	f.HandleKey(enterKey)
	require.True(t, cl.fillIn.Focused(), "enter should activate text entry")

	f.HandleKey(printableKey('x'))
	done, _ := f.HandleKey(enterKey)
	require.False(t, done, "multi-choice waits for the confirming tab")
	require.Equal(t, 0, f.activeIdx, "the multi-choice question stays active")
	require.False(t, cl.fillIn.Focused(), "enter must leave text entry")
	require.Equal(t, "x", cl.fillIn.Value())
	require.Equal(t, "x", f.questions[0].Response().FillInText)
}

// TestFreeTextBracketsReachEditor verifies that a free-text answer
// editor absorbs brackets while editing, and that esc returns to
// selection so [ and ] switch tabs again.
func TestFreeTextBracketsReachEditor(t *testing.T) {
	t.Parallel()

	f := newTestForm(t, freeTextQuestion("q1"), singleChoiceQuestion("q2"))
	ft, ok := f.questions[0].(*FreeText)
	require.True(t, ok)
	require.True(t, ft.editor.Focused(), "free text should start ready for input")

	f.HandleKey(printableKey('['))
	require.Equal(t, 0, f.activeIdx, "the bracket must not switch tabs")
	require.Equal(t, "[", ft.editor.Value(), "the bracket must reach the editor")

	done, _ := f.HandleKey(tea.KeyPressMsg{Code: tea.KeyEsc})
	require.False(t, done, "esc must not submit")
	require.False(t, ft.editor.Focused(), "esc should leave text entry")
	require.Equal(t, "[", ft.editor.Value(), "esc should keep the typed text")

	f.HandleKey(enterKey)
	require.True(t, ft.editor.Focused(), "enter should reactivate text entry")
	require.Equal(t, 0, f.activeIdx)

	f.HandleKey(tea.KeyPressMsg{Code: tea.KeyEsc})
	f.HandleKey(printableKey(']'))
	require.Equal(t, 1, f.activeIdx, "']' should switch tabs once editing stops")
}
