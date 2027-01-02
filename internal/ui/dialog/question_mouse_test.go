package dialog

import (
	"image"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/question"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/stretchr/testify/require"
)

// clickQuestionText draws f and clicks where text is painted.
func clickQuestionText(t *testing.T, f *QuestionForm, area image.Rectangle, text string) (done, handled bool) {
	t.Helper()
	point := paintedTextPoint(t, drawScreen(f, area), text)
	return f.HandleMouseClick(point.X, point.Y)
}

// A narrow viewport clips the buttons, so a click on their row just right
// of the viewport misses instead of answering.
func TestQuestionButtonsRejectClippedCells(t *testing.T) {
	t.Parallel()
	sty := styles.CharmtonePantera()
	narrow := image.Rect(5, 3, 12, 20)

	d := NewYesNo(&sty, question.Question{ID: "yes", Text: "Continue?"})
	yes := paintedTextPoint(t, drawScreen(d, narrow), "Yes")
	done, handled := d.HandleMouseClick(narrow.Max.X, yes.Y)
	require.False(t, done)
	require.False(t, handled)

	c := NewConfirmComponent(&sty, "Confirm", "Context", nil, nil, nil)
	submitted := false
	c.OnConfirm = func() { submitted = true }
	yup := paintedTextPoint(t, drawScreen(c, narrow), "Yup!")
	done, handled = c.HandleMouseClick(narrow.Max.X, yup.Y)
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
	done, handled := clickQuestionText(t, f, image.Rect(5, 3, 65, 18), "Yes")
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

// A click or a paste meant for what the form covers as it appears does not
// answer it.
func TestQuestionFormAbsorbsPointerAndPasteWhileAppearing(t *testing.T) {
	t.Parallel()
	sty := styles.CharmtonePantera()
	area := image.Rect(5, 3, 65, 18)
	now := time.Unix(1000, 0)
	newForm := func(kind question.Type) (*QuestionForm, *[]question.Answer) {
		f := NewQuestionForm(&sty, question.Request{Questions: []question.Question{{ID: "q", Type: kind, Text: "Go?"}}})
		f.SetFocused(true)
		f.SetClock(func() time.Time { return now })
		f.StartGrace()
		answers := new([]question.Answer)
		f.OnAnswer = func(value []question.Answer) { *answers = value }
		return f, answers
	}

	f, answers := newForm(question.TypeYesNo)
	done, handled := clickQuestionText(t, f, area, "Yes")
	require.False(t, done)
	require.True(t, handled)
	require.Empty(t, *answers)
	_, handled = f.HandleMouseClick(area.Min.X, area.Min.Y-1)
	require.False(t, handled, "a click outside the form goes where it was meant")
	f.SetClock(func() time.Time { return now.Add(graceMaxDelay) })
	done, _ = clickQuestionText(t, f, area, "Yes")
	require.True(t, done)
	require.Len(t, *answers, 1)

	f, answers = newForm(question.TypeFreeText)
	f.HandlePaste(tea.PasteMsg{Content: "draft"})
	f.SetClock(func() time.Time { return now.Add(graceMaxDelay) })
	f.HandlePaste(tea.PasteMsg{Content: "answer"})
	f.HandleKey(enterKey)
	require.Len(t, *answers, 1)
	require.Equal(t, "answer", (*answers)[0].FillInText)
}
