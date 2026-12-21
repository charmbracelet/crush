package dialog

import (
	"image"
	"strconv"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/question"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/stretchr/testify/require"
)

// clickQuestionText draws f, then presses and lets go where text is
// painted. It returns what the press did and whether the release acted.
func clickQuestionText(t *testing.T, f *QuestionForm, area image.Rectangle, text string) (PressResult, bool) {
	t.Helper()
	point := paintedTextPoint(t, drawScreen(f, area), text)
	pressed := f.HandleMouseClick(point.X, point.Y)
	_, released := f.HandleButtonRelease(point.X, point.Y)
	return pressed, released
}

// A narrow viewport clips the buttons, so a click on their row just right
// of the viewport misses instead of answering.
func TestQuestionButtonsRejectClippedCells(t *testing.T) {
	t.Parallel()
	sty := styles.CharmtonePantera()
	narrow := image.Rect(5, 3, 12, 20)

	d := NewYesNo(&sty, question.Question{ID: "yes", Text: "Continue?"})
	yes := paintedTextPoint(t, drawScreen(d, narrow), "Yes")
	require.Equal(t, PressMissed, d.HandleMouseClick(narrow.Max.X, yes.Y))

	c := NewConfirmComponent(&sty, "Confirm", "Context", nil, nil, nil)
	submitted := false
	c.OnConfirm = func() { submitted = true }
	yup := paintedTextPoint(t, drawScreen(c, narrow), "Yup!")
	require.Equal(t, PressMissed, c.HandleMouseClick(narrow.Max.X, yup.Y))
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
				pressed, released := clickQuestionText(t, f, area, test.click)
				require.Equal(t, PressArmed, pressed)
				require.True(t, released)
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

// requireOnlyLit asserts that lit is plain with only rects painted as the
// pointer lights them.
func requireOnlyLit(t *testing.T, sty *styles.Styles, plain, lit uv.ScreenBuffer, msg string, rects ...image.Rectangle) {
	t.Helper()
	for _, rect := range rects {
		common.PaintHover(plain, sty, rect)
	}
	for y := range plain.Height() {
		for x := range plain.Width() {
			require.Equal(t, plain.CellAt(x, y), lit.CellAt(x, y), "%s: cell %d,%d", msg, x, y)
		}
	}
}

// The pointer lights the choice under it and nothing else: the cursor, its
// bar and colours stay, and the keys act on the cursor. A fill-in or note
// being edited does not light, so its caret and text keep their own colours.
func TestQuestionChoiceHoverOnlyLights(t *testing.T) {
	t.Parallel()
	area := image.Rect(5, 3, 65, 18)
	for kind, keys := range map[question.Type][]tea.KeyPressMsg{
		question.TypeSingleChoice: {enterKey},
		question.TypeMultiChoice:  {spaceKey, enterKey},
	} {
		t.Run(string(kind), func(t *testing.T) {
			t.Parallel()
			sty := styles.CharmtonePantera()
			f := NewQuestionForm(&sty, question.Request{Questions: []question.Question{{
				ID: "q", Type: kind, Text: "Pick",
				Choices: []question.Choice{{ID: "a", Label: "Alpha"}, {ID: "b", Label: "Beta"}},
			}}})
			f.SetFocused(true)
			var answers []question.Answer
			f.OnAnswer = func(value []question.Answer) { answers = value }

			plain := drawScreen(f, area)
			beta := paintedTextPoint(t, plain, "Beta")
			f.SetHover(beta.X, beta.Y)
			requireOnlyLit(t, &sty, plain, drawScreen(f, area), "the pointer lights Beta's row",
				image.Rect(area.Min.X, beta.Y, area.Max.X, beta.Y+1))

			for _, key := range keys {
				f.HandleKey(key)
			}
			require.Len(t, answers, 1)
			require.Equal(t, []string{"a"}, answers[0].SelectedIDs, "the keys act on the cursor")
		})
	}

	t.Run("fill-in being edited", func(t *testing.T) {
		t.Parallel()
		sty := styles.CharmtonePantera()
		f := NewQuestionForm(&sty, question.Request{Questions: []question.Question{{
			ID: "q", Type: question.TypeSingleChoice, Text: "Pick",
			Choices: []question.Choice{{ID: "a", Label: "Alpha"}},
		}}})
		f.SetFocused(true)
		f.HandleKey(tea.KeyPressMsg{Code: tea.KeyDown})
		f.HandleKey(enterKey)
		f.HandlePaste(tea.PasteMsg{Content: "typed"})
		plain := drawScreen(f, area)
		typed := paintedTextPoint(t, plain, "typed")
		f.SetHover(typed.X, typed.Y)
		requireOnlyLit(t, &sty, plain, drawScreen(f, area), "the fill-in stays as drawn")
	})

	t.Run("note being edited", func(t *testing.T) {
		t.Parallel()
		sty := styles.CharmtonePantera()
		f := NewQuestionForm(&sty, question.Request{Questions: []question.Question{{
			ID: "q", Type: question.TypeSingleChoice, Text: "Pick",
			Choices: []question.Choice{{ID: "a", Label: "Alpha"}},
		}}})
		f.SetFocused(true)
		f.HandleKey(tea.KeyPressMsg{Code: 'n', Mod: tea.ModAlt})
		f.HandlePaste(tea.PasteMsg{Content: "noted"})
		plain := drawScreen(f, area)
		alpha := paintedTextPoint(t, plain, "Alpha")
		noted := paintedTextPoint(t, plain, "noted")
		require.Greater(t, noted.Y, alpha.Y)
		f.SetHover(noted.X, noted.Y)
		requireOnlyLit(t, &sty, plain, drawScreen(f, area), "the choice lights and its note stays as drawn",
			image.Rect(area.Min.X, alpha.Y, area.Max.X, alpha.Y+1))
	})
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
	yes := paintedTextPoint(t, drawScreen(f, image.Rect(5, 3, 65, 18)), "Yes")
	require.Equal(t, PressArmed, f.HandleMouseClick(yes.X, yes.Y), "a press answers nothing yet")
	done, handled := f.HandleButtonRelease(yes.X, yes.Y)
	require.True(t, done && handled)
	require.Len(t, answers, 1)
	require.Equal(t, "draft", answers[0].Notes[question.QuestionNoteKey])
}

// A press on a button or a choice answers nothing until its release, so
// sliding off it onto another leaves the question as it was.
func TestQuestionPressAnswersNothing(t *testing.T) {
	t.Parallel()
	choices := []question.Choice{{ID: "a", Label: "Alpha"}, {ID: "b", Label: "Bravo"}, {ID: "c", Label: "Charlie"}}
	for _, test := range []struct {
		kind           question.Type
		press, release string
	}{
		{question.TypeYesNo, "No", "Yes"},
		{question.TypeSingleChoice, "Bravo", "Charlie"},
		{question.TypeMultiChoice, "Bravo", "Charlie"},
	} {
		t.Run(string(test.kind), func(t *testing.T) {
			t.Parallel()
			sty := styles.CharmtonePantera()
			f := NewQuestionForm(&sty, question.Request{Questions: []question.Question{
				{ID: "a", Type: test.kind, Text: "First?", Choices: choices},
				{ID: "b", Type: question.TypeYesNo, Text: "Second?"},
			}})
			before := f.questions[0].Response()
			scr := drawScreen(f, image.Rect(5, 3, 65, 20))
			press, release := paintedTextPoint(t, scr, test.press), paintedTextPoint(t, scr, test.release)
			require.Equal(t, PressArmed, f.HandleMouseClick(press.X, press.Y))
			_, handled := f.HandleButtonRelease(release.X, release.Y)
			require.False(t, handled)
			require.False(t, f.isAnswered(0), "sliding off answers nothing")
			require.Equal(t, before, f.questions[0].Response())
		})
	}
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

// A tab lights over its frame under the pointer, as rows do, whether or not
// it is the active one.
func TestQuestionTabLightsUnderPointer(t *testing.T) {
	t.Parallel()
	sty := styles.CharmtonePantera()
	f := NewQuestionForm(&sty, question.Request{Questions: []question.Question{
		{ID: "a", Label: "Alpha", Type: question.TypeYesNo, Text: "First?"},
		{ID: "b", Label: "Beta", Type: question.TypeYesNo, Text: "Second?"},
	}})
	f.SetFocused(true)
	area := image.Rect(5, 3, 65, 25)
	for _, label := range []string{"Alpha", "Beta"} {
		f.SetHover(-1, -1)
		plain := drawScreen(f, area)
		// The frame runs from the corner left of the label to the one right
		// of it, a row above and below.
		at := paintedTextPoint(t, plain, label)
		left, right := at.X, at.X
		for plain.CellAt(left, at.Y-1).Content != "╭" {
			left--
		}
		for plain.CellAt(right, at.Y-1).Content != "╮" {
			right++
		}
		f.SetHover(at.X, at.Y)
		requireOnlyLit(t, &sty, plain, drawScreen(f, area), label+" lights under the pointer",
			image.Rect(left, at.Y-1, right+1, at.Y+2))
	}
}

// The scrollbar of a question that overflows lights up under the pointer
// and drags its content, on a choice list, a free text and the confirm tab.
func TestQuestionScrollbarsDrag(t *testing.T) {
	t.Parallel()
	var choices []question.Choice
	var many []question.Question
	for i := range 30 {
		id := strconv.Itoa(i)
		choices = append(choices, question.Choice{ID: id, Label: "Choice " + id})
		many = append(many, question.Question{ID: id, Type: question.TypeFreeText, Text: "Question " + id})
	}
	area := image.Rect(5, 3, 65, 18)
	for name, test := range map[string]struct {
		batch question.Request
		area  image.Rectangle
		setup func(f *QuestionForm)
	}{
		"choices": {area: area, batch: question.Request{Questions: []question.Question{{
			ID: "q", Type: question.TypeSingleChoice, Text: "Pick", Choices: choices,
		}}}},
		// The answer box scrolls itself; the question around it scrolls
		// only when the box does not fit.
		"free text": {area: image.Rect(5, 3, 65, 7), batch: question.Request{Questions: []question.Question{{
			ID: "q", Type: question.TypeFreeText, Text: "Write", Description: "Some words.",
		}}}},
		"confirm": {
			area:  area,
			batch: question.Request{Questions: many},
			setup: func(f *QuestionForm) { f.switchTab(len(f.labels) - 1) },
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			sty := styles.CharmtonePantera()
			f := NewQuestionForm(&sty, test.batch)
			f.SetFocused(true)
			if test.setup != nil {
				test.setup(f)
			}
			area := test.area
			scr := drawScreen(f, area)
			s, ok := f.activeBar()
			require.True(t, ok)
			bar, _, total := s.scrollBar()
			at := bar.area
			require.False(t, at.Empty(), "the question overflows")
			thumb := -1
			for y := at.Min.Y; y < at.Max.Y; y++ {
				if scr.CellAt(at.Min.X, y).Content == styles.ScrollbarThumb {
					thumb = y
				}
			}
			require.Positive(t, thumb, "the bar is drawn where the pointer grabs it")

			f.SetHover(at.Min.X, at.Min.Y)
			require.True(t, bar.Hovered(), "the bar lights up under the pointer")
			scr = drawScreen(f, area)
			require.Equal(t, styles.ScrollbarGripLeft, scr.CellAt(at.Min.X-1, thumb).Content, "the lit thumb widens into a grip")
			f.SetHover(at.Min.X-1, thumb)
			onGrip := drawScreen(f, area)
			require.Equal(t, scr.Render(), onGrip.Render(), "the grip keeps the bar lit and lights nothing beneath it")
			require.False(t, f.HandleMouseDown(at.Min.X-2, thumb), "a press past the grip leaves it")
			require.True(t, f.HandleMouseDown(at.Min.X-1, thumb), "a press on the grip grabs the thumb")
			released, _ := f.HandleMouseRelease(at.Min.X-1, thumb)
			require.True(t, released)

			require.True(t, f.HandleMouseDown(at.Min.X, at.Max.Y-1))
			handled, _ := f.HandleMouseRelease(at.Min.X, at.Max.Y-1)
			require.True(t, handled)
			drawScreen(f, area)
			_, top, _ := s.scrollBar()
			require.Equal(t, total-at.Dy(), top, "a press at the end of the track scrolls to the end")

			require.True(t, f.HandleMouseDown(at.Min.X, at.Max.Y-1))
			require.True(t, f.HandleMouseDrag(at.Min.X, at.Min.Y))
			drawScreen(f, area)
			_, top, _ = s.scrollBar()
			require.Zero(t, top, "dragging the thumb to the top scrolls to the top")
			f.SetHover(at.Min.X-1, at.Min.Y)
			require.False(t, f.HandleMouseDrag(at.Min.X, at.Max.Y-1), "moving without the button ended the drag")
		})
	}
}
