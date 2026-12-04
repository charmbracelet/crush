package dialog

import (
	"fmt"
	"image"
	"image/color"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/question"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

// clickQuestionText draws f and clicks where text is painted.
func clickQuestionText(t *testing.T, f *QuestionForm, area image.Rectangle, text string) (done, handled bool) {
	t.Helper()
	point := paintedTextPoint(t, drawScreen(f, area), text)
	return f.HandleMouseClick(point.X, point.Y)
}

// clickQuestionButton draws f, presses where text is painted, and releases there.
func clickQuestionButton(t *testing.T, f *QuestionForm, area image.Rectangle, text string) (done, handled bool) {
	t.Helper()
	point := paintedTextPoint(t, drawScreen(f, area), text)
	done, handled = f.HandleMouseClick(point.X, point.Y)
	require.False(t, done)
	require.True(t, handled)
	return f.HandleButtonRelease(point.X, point.Y)
}

// A narrow viewport clips the buttons, so a click on their row just right
// of the viewport misses instead of answering.
func TestQuestionButtonsRejectClippedCells(t *testing.T) {
	t.Parallel()
	sty := styles.CharmtonePantera()
	narrow := image.Rect(5, 3, 12, 20)

	d := NewYesNo(&sty, question.Question{ID: "yes", Text: "Continue?"})
	yes := paintedTextPoint(t, drawScreen(d, narrow), "Yes")
	require.False(t, d.pressButton(narrow.Max.X, yes.Y))
	done, handled := d.releaseButton(narrow.Max.X, yes.Y)
	require.False(t, done)
	require.False(t, handled)

	c := NewConfirmComponent(&sty, "Confirm", "Context", nil, nil, nil)
	submitted := false
	c.OnConfirm = func() { submitted = true }
	yup := paintedTextPoint(t, drawScreen(c, narrow), "Yup!")
	require.False(t, c.pressButton(narrow.Max.X, yup.Y))
	done, handled = c.releaseButton(narrow.Max.X, yup.Y)
	require.False(t, done)
	require.False(t, handled)
	require.False(t, submitted)
}

// Clicking another choice closes an open note under the choice it was
// opened for, so later input reaches neither. A click inside the note keeps
// it open.
func TestQuestionClickSavesNoteUnderOriginalChoice(t *testing.T) {
	t.Parallel()
	for _, kind := range []question.Type{question.TypeSingleChoice, question.TypeMultiChoice} {
		for _, test := range []struct {
			name, click string
			selected    []string
			note        string
		}{
			{"other choice", "Beta", []string{"b"}, "Alpha note"},
			{"own note", "Alpha note", []string{"a"}, "Alpha note see 3"},
		} {
			t.Run(string(kind)+"/"+test.name, func(t *testing.T) {
				t.Parallel()
				sty := styles.CharmtonePantera()
				f := NewQuestionForm(&sty, question.Request{Questions: []question.Question{{
					ID: "q", Type: kind, Text: "Pick",
					Choices: []question.Choice{{ID: "a", Label: "Alpha"}, {ID: "b", Label: "Beta"}},
				}}})
				var answers []question.Answer
				f.OnAnswer = func(value []question.Answer) { answers = value }
				area := image.Rect(5, 3, 65, 18)
				f.HandleKey(tea.KeyPressMsg{Code: 'n', Mod: tea.ModAlt})
				f.HandlePaste(tea.PasteMsg{Content: "Alpha note"})
				_, handled := clickQuestionText(t, f, area, test.click)
				require.True(t, handled)
				f.HandlePaste(tea.PasteMsg{Content: " see 3"})
				for range 2 {
					if done, _ := f.HandleKey(enterKey); done {
						break
					}
				}
				require.Len(t, answers, 1)
				require.Equal(t, test.selected, answers[0].SelectedIDs)
				require.Equal(t, map[string]string{"a": test.note}, answers[0].Notes)
			})
		}
	}
}

// Clicking a yes or no button answers with the open note.
func TestQuestionYesNoClickKeepsNote(t *testing.T) {
	t.Parallel()
	sty := styles.CharmtonePantera()
	f := NewQuestionForm(&sty, question.Request{Questions: []question.Question{{
		ID: "q", Type: question.TypeYesNo, Text: "Proceed?",
	}}})
	var answers []question.Answer
	f.OnAnswer = func(value []question.Answer) { answers = value }
	f.HandleKey(tea.KeyPressMsg{Code: 'n', Mod: tea.ModAlt})
	f.HandlePaste(tea.PasteMsg{Content: "draft"})
	done, handled := clickQuestionButton(t, f, image.Rect(5, 3, 65, 18), "Yes")
	require.True(t, done && handled)
	require.Len(t, answers, 1)
	require.Equal(t, "draft", answers[0].Notes[question.QuestionNoteKey])
}

// Leaving a question with its note open keeps the draft in the answer,
// also after coming back to the question.
func TestQuestionTabSnapshotsActiveNote(t *testing.T) {
	t.Parallel()
	for _, tabs := range []string{"]]", "][]]"} {
		sty := styles.CharmtonePantera()
		f := NewQuestionForm(&sty, question.Request{Questions: []question.Question{
			{ID: "a", Type: question.TypeYesNo, Text: "First?"},
			{ID: "b", Type: question.TypeYesNo, Text: "Second?"},
		}})
		var answers []question.Answer
		f.OnAnswer = func(value []question.Answer) { answers = value }
		f.HandleKey(tea.KeyPressMsg{Code: 'n', Mod: tea.ModAlt})
		f.HandlePaste(tea.PasteMsg{Content: "Keep this draft"})
		// While the note is open, [ and ] are typed into it, so switch
		// tabs the way a tab click does.
		for _, tab := range tabs {
			if tab == ']' {
				f.switchTab(f.activeIdx + 1)
			} else {
				f.switchTab(f.activeIdx - 1)
			}
		}
		done, _ := f.HandleKey(enterKey)
		require.True(t, done, tabs)
		require.Equal(t, "Keep this draft", answers[0].Notes[question.QuestionNoteKey], tabs)
	}
}

func TestQuestionMouseSubmit(t *testing.T) {
	t.Parallel()
	for _, kind := range []question.Type{question.TypeSingleChoice, question.TypeMultiChoice, question.TypeFreeText} {
		t.Run(string(kind), func(t *testing.T) {
			t.Parallel()
			sty := styles.CharmtonePantera()
			f := NewQuestionForm(&sty, question.Request{Questions: []question.Question{{
				ID: "answer", Type: kind, Text: "Choose", Choices: []question.Choice{{ID: "a", Label: "Alpha"}},
			}}})
			var answers []question.Answer
			f.OnAnswer = func(value []question.Answer) { answers = value }
			area := image.Rect(5, 3, 65, 18)
			if kind == question.TypeFreeText {
				done, handled := clickQuestionButton(t, f, area, "Submit")
				require.False(t, done, "an empty answer cannot submit")
				require.True(t, handled)
				f.HandlePaste(tea.PasteMsg{Content: "Written answer"})
			} else {
				done, handled := clickQuestionText(t, f, area, "Alpha")
				require.False(t, done, "choosing does not submit")
				require.True(t, handled)
			}
			require.Empty(t, answers)
			done, handled := clickQuestionButton(t, f, area, "Submit")
			require.True(t, done)
			require.True(t, handled)
			require.Len(t, answers, 1)
			if kind == question.TypeFreeText {
				require.Equal(t, "Written answer", answers[0].FillInText)
			} else {
				require.Equal(t, []string{"a"}, answers[0].SelectedIDs)
			}
		})
	}
}

func TestQuestionMouseSubmitSingleChoiceFillIn(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		text      string
		canSubmit bool
	}{
		{name: "empty"},
		{name: "whitespace", text: "  \t  "},
		{name: "written", text: "  Custom answer  ", canSubmit: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sty := styles.CharmtonePantera()
			f := NewQuestionForm(&sty, question.Request{Questions: []question.Question{{
				ID: "answer", Type: question.TypeSingleChoice, Text: "Choose", Choices: []question.Choice{{ID: "a", Label: "Alpha"}},
			}}})
			var answers []question.Answer
			f.OnAnswer = func(value []question.Answer) { answers = value }
			area := image.Rect(5, 3, 65, 18)
			done, handled := clickQuestionText(t, f, area, "Something else?")
			require.False(t, done)
			require.True(t, handled)
			f.HandlePaste(tea.PasteMsg{Content: tc.text})
			screen := ansi.Strip(drawScreen(f, area).Render())
			done, handled = clickQuestionButton(t, f, area, "Submit")
			require.True(t, handled)
			require.Equal(t, tc.canSubmit, done)
			if tc.canSubmit {
				require.NotContains(t, screen, "Answer required")
				require.Len(t, answers, 1)
				require.Equal(t, "Custom answer", answers[0].FillInText)
				require.Empty(t, answers[0].SelectedIDs)
				return
			}
			require.Empty(t, answers)
			require.Contains(t, screen, "Answer required")
			require.NotContains(t, screen, "Add note")
			// Only drawn buttons take clicks: the hidden Add note beneath
			// the hint must not open a note that takes the next paste.
			hint := paintedTextPoint(t, drawScreen(f, area), "Answer required")
			f.HandleMouseClick(hint.X, hint.Y)
			f.HandleButtonRelease(hint.X, hint.Y)
			f.HandlePaste(tea.PasteMsg{Content: "Typed"})
			done, _ = clickQuestionButton(t, f, area, "Submit")
			require.True(t, done)
			require.Equal(t, "Typed", answers[0].FillInText)
			require.Empty(t, answers[0].Notes)
		})
	}
}

func TestQuestionCompactTabsMouseNavigation(t *testing.T) {
	t.Parallel()
	sty := styles.CharmtonePantera()
	f := NewQuestionForm(&sty, question.Request{Questions: []question.Question{
		{ID: "first", Type: question.TypeFreeText, Text: "First answer"},
		{ID: "second", Type: question.TypeFreeText, Text: "Second answer"},
	}})
	area := image.Rect(5, 3, 29, 18)
	require.Contains(t, ansi.Strip(drawScreen(f, area).Render()), "1/3")
	for _, step := range []struct{ arrow, counter string }{{">", "2/3"}, {"<", "1/3"}} {
		done, handled := clickQuestionText(t, f, area, step.arrow)
		require.False(t, done)
		require.True(t, handled)
		require.Contains(t, ansi.Strip(drawScreen(f, area).Render()), step.counter)
	}
}

// Dragging over painted text selects it for the next paste to replace,
// also across wide characters and wrapped rows.
func TestQuestionMouseSelectionReplacesText(t *testing.T) {
	t.Parallel()
	freeText := question.Question{ID: "a", Type: question.TypeFreeText, Text: "Write an answer"}
	fillIn := question.Question{ID: "a", Type: question.TypeSingleChoice, Text: "Choose", Choices: []question.Choice{{ID: "a", Label: "Alpha"}}}
	long := strings.Repeat("word ", 25)
	for _, test := range []struct {
		name     string
		question question.Question
		area     image.Rectangle
		answer   string
		// selected is the painted text the drag covers, cells wide.
		selected string
		cells    int
		wrapped  bool
		want     string
	}{
		{"plain", freeText, image.Rect(5, 3, 55, 16), "Alpha beta", "beta", 4, false, "Alpha Gamma"},
		{"wide characters", freeText, image.Rect(5, 3, 45, 16), "界語 notes", "界語", 4, false, "Gamma notes"},
		{"wrapped fill-in", fillIn, image.Rect(5, 3, 145, 20), long + "TARGET finish", "TARGET", 6, true, long + "Gamma finish"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			sty := styles.CharmtonePantera()
			f := NewQuestionForm(&sty, question.Request{Questions: []question.Question{test.question}})
			var answers []question.Answer
			f.OnAnswer = func(value []question.Answer) { answers = value }
			if test.question.Type == question.TypeSingleChoice {
				_, handled := clickQuestionText(t, f, test.area, "Something else?")
				require.True(t, handled)
			}
			f.HandlePaste(tea.PasteMsg{Content: test.answer})
			screen := drawScreen(f, test.area)
			start := paintedTextPoint(t, screen, test.selected)
			if test.wrapped {
				require.Greater(t, start.Y, paintedTextPoint(t, screen, "word").Y, "the selection must start on a wrapped row")
			}
			require.True(t, f.HandleMouseDown(start.X, start.Y))
			require.True(t, f.HandleMouseDrag(start.X+test.cells, start.Y))
			handled, _ := f.HandleMouseRelease(start.X+test.cells, start.Y)
			require.True(t, handled)
			f.HandlePaste(tea.PasteMsg{Content: "Gamma"})
			done, _ := f.HandleKey(enterKey)
			require.True(t, done)
			require.Equal(t, test.want, answers[0].FillInText)
		})
	}
}

func TestQuestionMouseNoteAndFillInEditing(t *testing.T) {
	t.Parallel()
	sty := styles.CharmtonePantera()
	f := NewQuestionForm(&sty, question.Request{Questions: []question.Question{{
		ID: "a", Type: question.TypeSingleChoice, Text: "Pick", Choices: []question.Choice{{ID: "alpha", Label: "Alpha"}},
	}}})
	area := image.Rect(5, 3, 65, 18)
	_, handled := clickQuestionButton(t, f, area, "Add note")
	require.True(t, handled)
	f.HandlePaste(tea.PasteMsg{Content: "Keep draft"})
	position := paintedTextPoint(t, drawScreen(f, area), "Keep draft")
	require.True(t, f.HandleMouseDown(position.X+5, position.Y))
	require.True(t, f.HandleMouseDrag(position.X+10, position.Y))
	handled, _ = f.HandleMouseRelease(position.X+10, position.Y)
	require.True(t, handled)
	f.HandlePaste(tea.PasteMsg{Content: "note"})
	require.Equal(t, "Keep note", f.questions[0].Response().Notes["alpha"])
	_, handled = clickQuestionButton(t, f, area, "Save note")
	require.True(t, handled)
	position = paintedTextPoint(t, drawScreen(f, area), "Keep note")
	require.True(t, f.HandleMouseDown(position.X, position.Y), "clicking a saved note reopens its editor")
	drawScreen(f, area)
	f.HandlePaste(tea.PasteMsg{Content: "!"})
	require.Equal(t, "Keep note!", f.questions[0].Response().Notes["alpha"])

	position = paintedTextPoint(t, drawScreen(f, area), "Something else?")
	require.True(t, f.HandleMouseDown(position.X, position.Y))
	f.HandleMouseRelease(position.X, position.Y)
	f.HandlePaste(tea.PasteMsg{Content: "Custom answer"})
	response := f.questions[0].Response()
	require.Equal(t, "Custom answer", response.FillInText)
	require.Equal(t, "Keep note!", response.Notes["alpha"])
	addNote := paintedTextPoint(t, drawScreen(f, area), "Add note")
	f.HandleMouseClick(addNote.X, addNote.Y)
	f.HandleButtonRelease(addNote.X, addNote.Y)
	f.SetFocused(true)
	f.HandlePaste(tea.PasteMsg{Content: "Custom note"})
	require.Contains(t, drawScreen(f, area).Render(), "Custom note", "the fill-in's question note is editable and visible")
	require.Equal(t, "Custom note", f.questions[0].Response().Notes[question.QuestionNoteKey])

	// Opening a note on an empty fill-in keeps Save note clickable.
	f2 := NewQuestionForm(&sty, question.Request{Questions: []question.Question{{
		ID: "b", Type: question.TypeSingleChoice, Text: "Pick", Choices: []question.Choice{{ID: "alpha", Label: "Alpha"}},
	}}})
	f2.HandleKey(tea.KeyPressMsg{Code: tea.KeyDown})
	f2.HandleKey(tea.KeyPressMsg{Code: tea.KeyEscape})
	f2.HandleKey(tea.KeyPressMsg{Code: 'n', Mod: tea.ModAlt})
	f2.HandlePaste(tea.PasteMsg{Content: "Draft on empty fill-in"})
	_, handled = clickQuestionButton(t, f2, area, "Save note")
	require.True(t, handled)
	require.Equal(t, "Draft on empty fill-in", f2.questions[0].Response().Notes[question.QuestionNoteKey])
}

// Tab keys reach a textarea while it is edited, and a selection starts
// editing, so only blur and resize can cancel a selection.
func TestQuestionSelectionCanceledByBlurAndResize(t *testing.T) {
	t.Parallel()
	for _, event := range []tea.Msg{tea.BlurMsg{}, tea.WindowSizeMsg{Width: 80, Height: 24}} {
		t.Run(fmt.Sprintf("%T", event), func(t *testing.T) {
			t.Parallel()
			sty := styles.CharmtonePantera()
			f := NewQuestionForm(&sty, question.Request{Questions: []question.Question{
				{ID: "first", Type: question.TypeFreeText, Text: "First"},
				{ID: "second", Type: question.TypeFreeText, Text: "Second"},
			}})
			f.HandlePaste(tea.PasteMsg{Content: "Keep text"})
			position := paintedTextPoint(t, drawScreen(f, image.Rect(5, 3, 65, 20)), "Keep text")
			require.True(t, f.HandleMouseDown(position.X, position.Y))
			f.HandleScrollbar(event)
			require.False(t, f.HandleMouseDrag(position.X+4, position.Y))
			handled, _ := f.HandleMouseRelease(position.X+4, position.Y)
			require.False(t, handled)
			require.Equal(t, "Keep text", f.questions[0].Response().FillInText)
		})
	}
}

// Hover paints the button under the pointer and leaves the keyboard choice,
// which Enter answers, alone.
func TestInlineButtonHoverOnlyPaints(t *testing.T) {
	t.Parallel()
	sty := styles.CharmtonePantera()
	d := NewYesNo(&sty, question.Question{ID: "q", Type: question.TypeYesNo, Text: "Proceed?"})
	d.SetFocused(true)
	area := image.Rect(5, 3, 65, 12)
	screen := drawScreen(d, area)
	// No starts selected, so hovering Yes must not answer yes.
	yes, no := paintedTextPoint(t, screen, "Yes"), paintedTextPoint(t, screen, "No")
	idle, selected := screen.CellAt(yes.X, yes.Y).Style, screen.CellAt(no.X, no.Y).Style
	answer := d.Response()
	d.SetHover(yes.X, yes.Y)
	screen = drawScreen(d, area)
	require.Equal(t, color.RGBAModel.Convert(sty.Button.Hovered.GetBackground()), color.RGBAModel.Convert(screen.CellAt(yes.X, yes.Y).Style.Bg))
	require.Equal(t, selected, screen.CellAt(no.X, no.Y).Style, "the keyboard choice keeps its colour")
	require.Equal(t, answer, d.Response())
	d.SetHover(-1, -1)
	require.Equal(t, idle, drawScreen(d, area).CellAt(yes.X, yes.Y).Style)

	// Keys and blur clear button hover on YesNo, Confirm, QuestionForm, and PlanHandoffInline.
	d.SetHover(yes.X, yes.Y)
	drawScreen(d, area)
	d.HandleKey(tea.KeyPressMsg{Code: tea.KeyUp})
	require.Equal(t, idle, drawScreen(d, area).CellAt(yes.X, yes.Y).Style, "key clears YesNo hover")
	d.SetHover(yes.X, yes.Y)
	drawScreen(d, area)
	d.HandleScrollbar(tea.BlurMsg{})
	require.Equal(t, idle, drawScreen(d, area).CellAt(yes.X, yes.Y).Style, "blur clears YesNo hover")

	c := NewConfirmComponent(&sty, "Confirm", "Context", nil, nil, nil)
	c.SetFocused(true)
	cScr := drawScreen(c, area)
	notYet := paintedTextPoint(t, cScr, "Not yet")
	cIdle := cScr.CellAt(notYet.X, notYet.Y).Style
	c.SetHover(notYet.X, notYet.Y)
	drawScreen(c, area)
	c.HandleKey(tea.KeyPressMsg{Code: tea.KeyUp})
	require.Equal(t, cIdle, drawScreen(c, area).CellAt(notYet.X, notYet.Y).Style, "key clears Confirm hover")
	c.SetHover(notYet.X, notYet.Y)
	drawScreen(c, area)
	c.HandleScrollbar(tea.BlurMsg{})
	require.Equal(t, cIdle, drawScreen(c, area).CellAt(notYet.X, notYet.Y).Style, "blur clears Confirm hover")

	f := NewQuestionForm(&sty, question.Request{Questions: []question.Question{
		{ID: "q1", Type: question.TypeSingleChoice, Text: "One", Choices: []question.Choice{{ID: "a", Label: "Alpha"}, {ID: "b", Label: "Beta"}}},
		{ID: "q2", Type: question.TypeSingleChoice, Text: "Two", Choices: []question.Choice{{ID: "c", Label: "Gamma"}}},
	}})
	fArea := image.Rect(5, 3, 65, 18)
	fScr := drawScreen(f, fArea)
	nextBtn := paintedTextPoint(t, fScr, "Next")
	fIdle := fScr.CellAt(nextBtn.X, nextBtn.Y).Style
	f.SetHover(nextBtn.X, nextBtn.Y)
	drawScreen(f, fArea)
	f.HandleKey(tea.KeyPressMsg{Code: tea.KeyDown})
	require.Equal(t, fIdle, drawScreen(f, fArea).CellAt(nextBtn.X, nextBtn.Y).Style, "key clears QuestionForm hover")
	f.SetHover(nextBtn.X, nextBtn.Y)
	drawScreen(f, fArea)
	f.HandleScrollbar(tea.BlurMsg{})
	require.Equal(t, fIdle, drawScreen(f, fArea).CellAt(nextBtn.X, nextBtn.Y).Style, "blur clears QuestionForm hover")

	p := NewPlanHandoffInline(testCommon())
	p.SetFocused(true)
	pArea := image.Rect(0, 0, 80, 10)
	pScr := drawScreen(p, pArea)
	revise := paintedTextPoint(t, pScr, "Revise plan")
	pIdle := pScr.CellAt(revise.X, revise.Y).Style
	p.SetHover(revise.X, revise.Y)
	drawScreen(p, pArea)
	p.HandleKey(tea.KeyPressMsg{Code: tea.KeyRight})
	require.Equal(t, pIdle, drawScreen(p, pArea).CellAt(revise.X, revise.Y).Style, "key clears PlanHandoffInline hover")
}

func TestQuestionMouseNextAndUnansweredConfirm(t *testing.T) {
	t.Parallel()
	sty := styles.CharmtonePantera()
	f := NewQuestionForm(&sty, question.Request{Questions: []question.Question{
		{ID: "one", Type: question.TypeSingleChoice, Text: "First", Choices: []question.Choice{{ID: "alpha", Label: "Alpha"}}},
		{ID: "two", Type: question.TypeMultiChoice, Text: "Second", Choices: []question.Choice{{ID: "beta", Label: "Beta"}}},
	}})
	var answers []question.Answer
	f.OnAnswer = func(value []question.Answer) { answers = value }
	area := image.Rect(5, 3, 65, 22)
	for range 2 {
		done, handled := clickQuestionButton(t, f, area, "Next")
		require.False(t, done)
		require.True(t, handled)
		require.Empty(t, answers)
	}
	require.Contains(t, drawScreen(f, area).Render(), "unanswered")
	done, handled := clickQuestionButton(t, f, area, "Yup!")
	require.True(t, done)
	require.True(t, handled)
	require.Len(t, answers, 2)
	require.Equal(t, []string{"alpha"}, answers[0].SelectedIDs)
	require.Empty(t, answers[1].SelectedIDs, "unanswered submission remains allowed")
}

func TestQuestionWheelExcludesActionsAndPreservesAnswer(t *testing.T) {
	t.Parallel()
	sty := styles.CharmtonePantera()
	f := NewQuestionForm(&sty, question.Request{Questions: []question.Question{{
		ID: "one", Type: question.TypeSingleChoice, Text: "First",
		Description: strings.Repeat("Some context.  \n", 30), Choices: []question.Choice{{ID: "alpha", Label: "Alpha"}},
	}}})
	area := image.Rect(5, 3, 65, 18)
	before := drawScreen(f, area).Render()
	response := f.questions[0].Response()
	require.False(t, f.HandleWheelAt(6, area.Max.Y-1, 0, 5))
	require.Equal(t, before, drawScreen(f, area).Render())
	require.True(t, f.HandleWheelAt(6, area.Min.Y+1, 0, 5))
	require.NotEqual(t, before, drawScreen(f, area).Render())
	require.Equal(t, response, f.questions[0].Response())
}
