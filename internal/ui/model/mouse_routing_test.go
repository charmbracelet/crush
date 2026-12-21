package model

import (
	"fmt"
	"image"
	"strconv"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/question"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/completions"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

// findPainted returns the cell where text first appears in a frame.
func findPainted(t testing.TB, frame, text string) image.Point {
	t.Helper()
	for y, line := range strings.Split(ansi.Strip(frame), "\n") {
		if before, _, ok := strings.Cut(line, text); ok {
			return image.Pt(ansi.StringWidth(before), y)
		}
	}
	t.Fatalf("%q is not painted", text)
	return image.Point{}
}

func TestOnlyLeftClicksAct(t *testing.T) {
	t.Parallel()
	type target func(*testing.T) (u *UI, at image.Point, acted func() bool)
	chatAt := func(at image.Point) target {
		return func(t *testing.T) (*UI, image.Point, func() bool) {
			u := newFrameTestUI(t)
			setChatMessages(t, u.chat, frameTestItems("message")[:12]...)
			u.layout.main = image.Rect(3, 2, 43, 12)
			u.chat.SetSize(40, 10)
			u.chat.ScrollToTop()
			return u, at, func() bool {
				u.Update(tea.MouseMotionMsg{X: 20, Y: 6, Button: tea.MouseLeft})
				return u.chat.HasHighlight()
			}
		}
	}
	for _, tc := range []struct {
		name     string
		open     target
		leftActs bool
	}{
		{"chat text", chatAt(image.Pt(5, 4)), true},
		{"left of the chat", chatAt(image.Pt(2, 4)), false},
		{"right of the chat", chatAt(image.Pt(43, 4)), false},
		{"inline answer", func(t *testing.T) (*UI, image.Point, func() bool) {
			u := newFrameTestUI(t)
			f := dialog.NewQuestionForm(u.com.Styles, question.Request{Questions: []question.Question{{
				ID: "confirm", Type: question.TypeYesNo, Text: "Proceed?",
			}}})
			answered := false
			f.OnAnswer = func([]question.Answer) { answered = true }
			u.activeInline = f
			u.updateLayoutAndSize()
			at := findPainted(t, u.View().Content, "Yes")
			return u, at, func() bool {
				// The button acts on the release of a left press on it.
				u.Update(tea.MouseReleaseMsg{X: at.X, Y: at.Y, Button: tea.MouseLeft})
				return answered
			}
		}, true},
	} {
		for _, button := range []tea.MouseButton{tea.MouseLeft, tea.MouseRight, tea.MouseMiddle} {
			t.Run(tc.name+"/"+button.String(), func(t *testing.T) {
				t.Parallel()
				u, at, acted := tc.open(t)
				u.Update(tea.MouseClickMsg{X: at.X, Y: at.Y, Button: button})
				require.Equal(t, button == tea.MouseLeft && tc.leftActs, acted())
			})
		}
	}
}

func TestClickingInlineChoiceFocusesEditor(t *testing.T) {
	t.Parallel()
	u := newFrameTestUI(t)
	u.activeInline = dialog.NewQuestionForm(u.com.Styles, question.Request{Questions: []question.Question{{
		ID: "pick", Type: question.TypeMultiChoice, Text: "Pick some",
		Choices: []question.Choice{{ID: "a", Label: "Alpha"}, {ID: "b", Label: "Bravo"}},
	}}})
	u.focusActiveInline(uiFocusMain)
	u.updateLayoutAndSize()
	at := findPainted(t, u.View().Content, "Alpha")
	u.Update(tea.MouseClickMsg{X: at.X, Y: at.Y, Button: tea.MouseLeft})
	require.Equal(t, uiFocusEditor, u.focus)
}

func TestDialogOpenedByUpdateEndsConversationDrag(t *testing.T) {
	t.Parallel()
	u := newFrameTestUI(t)
	setChatMessages(t, u.chat, frameTestItems("message")[:12]...)
	u.layout.main = image.Rect(3, 2, 43, 12)
	u.chat.SetSize(40, 10)
	u.chat.ScrollToTop()
	u.Update(tea.MouseClickMsg{X: 10, Y: 4, Button: tea.MouseLeft})
	u.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	require.True(t, u.dialog.ContainsDialog(dialog.QuitID))
	u.dialog.CloseFrontDialog()
	u.Update(tea.MouseMotionMsg{X: 20, Y: 6, Button: tea.MouseLeft})
	require.False(t, u.chat.HasHighlight(), "opening the dialog ended the drag")
}

// A double click acts once, but a quick click on another choice still acts.
func TestDoubleClickGuardKeepsQuickClicksElsewhere(t *testing.T) {
	t.Parallel()
	u := newFrameTestUI(t)
	f := dialog.NewQuestionForm(u.com.Styles, question.Request{Questions: []question.Question{{
		ID: "pick", Type: question.TypeMultiChoice, Text: "Pick some",
		Choices: []question.Choice{{ID: "a", Label: "Alpha"}, {ID: "b", Label: "Bravo"}},
	}}})
	var answers []question.Answer
	f.OnAnswer = func(a []question.Answer) { answers = a }
	u.activeInline = f
	u.focusActiveInline(uiFocusEditor)
	u.updateLayoutAndSize()
	frame := u.View().Content
	alpha, bravo := findPainted(t, frame, "Alpha"), findPainted(t, frame, "Bravo")
	for _, at := range []image.Point{alpha, alpha, bravo} {
		u.Update(tea.MouseClickMsg{X: at.X, Y: at.Y, Button: tea.MouseLeft})
		u.Update(tea.MouseReleaseMsg{X: at.X, Y: at.Y, Button: tea.MouseLeft})
	}
	u.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	require.Len(t, answers, 1)
	require.Equal(t, []string{"a", "b"}, answers[0].SelectedIDs)
}

func TestDialogEndsConversationDragBeneathIt(t *testing.T) {
	t.Parallel()
	u := newFrameTestUI(t)
	setChatMessages(t, u.chat, frameTestItems("message")[:12]...)
	u.layout.main = image.Rect(3, 2, 43, 12)
	u.chat.SetSize(40, 10)
	u.chat.ScrollToTop()
	u.Update(tea.MouseClickMsg{X: 10, Y: 4, Button: tea.MouseLeft})
	u.dialog.OpenDialog(dialog.NewPermissions(u.com, permission.PermissionRequest{ToolName: "custom"}))
	u.Update(tea.MouseReleaseMsg{X: 10, Y: 4, Button: tea.MouseLeft})
	u.dialog.CloseFrontDialog()
	u.Update(tea.MouseMotionMsg{X: 20, Y: 6})
	require.False(t, u.chat.HasHighlight(), "the dialog ended the drag that began beneath it")
}

// The scrollbar of an inline question drags with the left button only.
func TestInlineQuestionScrollbarDragsWithLeftButton(t *testing.T) {
	t.Parallel()
	var choices []question.Choice
	for i := range 30 {
		id := strconv.Itoa(i)
		choices = append(choices, question.Choice{ID: id, Label: "Choice " + id})
	}
	for _, button := range []tea.MouseButton{tea.MouseLeft, tea.MouseRight} {
		t.Run(button.String(), func(t *testing.T) {
			t.Parallel()
			u := newFrameTestUI(t)
			u.activeInline = dialog.NewQuestionForm(u.com.Styles, question.Request{Questions: []question.Question{{
				ID: "pick", Type: question.TypeSingleChoice, Text: "Pick", Choices: choices,
			}}})
			u.focusActiveInline(uiFocusEditor)
			u.updateLayoutAndSize()

			// The bar is the rightmost column of bar glyphs in the editor.
			lines := strings.Split(ansi.Strip(u.View().Content), "\n")
			bar := image.Pt(-1, -1)
			for y := u.layout.editor.Min.Y; y < u.layout.editor.Max.Y; y++ {
				for x, r := range []rune(lines[y]) {
					if (string(r) == styles.ScrollbarThumb || string(r) == styles.ScrollbarTrack) && x >= bar.X {
						bar = image.Pt(x, y)
					}
				}
			}
			require.GreaterOrEqual(t, bar.X, 0, "the question overflows")
			require.NotContains(t, lines[bar.Y], "Choice 29")

			u.Update(tea.MouseClickMsg{X: bar.X, Y: bar.Y, Button: button})
			u.Update(tea.MouseMotionMsg{X: bar.X, Y: bar.Y, Button: button})
			u.Update(tea.MouseReleaseMsg{X: bar.X, Y: bar.Y, Button: button})
			require.Equal(t, button == tea.MouseLeft, strings.Contains(u.View().Content, "Choice 29"),
				"a press at the end of the track scrolls to the end")
		})
	}
}

// openTestCompletions opens the completions popup for an @ typed in the
// editor, listing thirty files, and returns where it is drawn.
func openTestCompletions(t *testing.T, u *UI) image.Rectangle {
	t.Helper()
	u.com.Workspace = &testWorkspace{cfg: &config.Config{Options: &config.Options{TUI: &config.TUIOptions{}}}}
	u.focus = uiFocusEditor
	u.completions = completions.New(u.com.Styles.Completions.Normal, u.com.Styles.Completions.Focused, u.com.Styles.Completions.Match)
	files := make([]completions.FileCompletionValue, 30)
	for i := range files {
		files[i] = completions.FileCompletionValue{Path: fmt.Sprintf("file%02d.go", i)}
	}
	u.completions.SetItems(files, nil)
	u.textarea.SetValue("@")
	u.textarea.MoveToEnd()
	u.completionsOpen, u.completionsStartIndex = true, 0
	u.completionsPositionStart = image.Pt(5, 15)
	rect, ok := u.completionsRect()
	require.True(t, ok)
	return rect
}

func TestCompletionPopupTakesThePointer(t *testing.T) {
	t.Parallel()
	u := newFrameTestUI(t)
	rect := openTestCompletions(t, u)
	row := func(y int) string { return strings.Split(ansi.Strip(u.View().Content), "\n")[y] }
	require.Contains(t, row(rect.Max.Y-1), "file00.go", "the best match is at the bottom")
	require.Contains(t, row(rect.Min.Y), "file09.go")

	chatOffset := u.chat.list.Offset()
	u.Update(common.CoalescedWheelMsg{Mouse: tea.Mouse{X: rect.Min.X + 1, Y: rect.Min.Y}, DeltaY: -1})
	require.NotContains(t, row(rect.Min.Y), "file09.go", "the wheel scrolls the popup under the pointer")
	require.Equal(t, chatOffset, u.chat.list.Offset(), "and not the chat beneath it")

	bar := rect.Max.X - 1
	u.Update(tea.MouseClickMsg{X: bar, Y: rect.Min.Y, Button: tea.MouseLeft})
	require.Contains(t, row(rect.Min.Y), "file29.go", "a press at the top of the track shows the top")
	u.Update(tea.MouseMotionMsg{X: bar, Y: rect.Max.Y - 1, Button: tea.MouseLeft})
	u.Update(tea.MouseReleaseMsg{X: bar, Y: rect.Max.Y - 1, Button: tea.MouseLeft})
	require.Contains(t, row(rect.Max.Y-1), "file00.go", "dragging the thumb down scrolls back")
	require.True(t, u.completionsOpen, "the scrollbar picks nothing")

	pick := tea.MouseClickMsg{X: rect.Min.X + 1, Y: rect.Min.Y + 2, Button: tea.MouseLeft}
	u.Update(pick)
	u.Update(tea.MouseReleaseMsg{X: pick.X, Y: pick.Y + 1, Button: tea.MouseLeft})
	require.True(t, u.completionsOpen, "letting go off the item pressed picks nothing")
	u.Update(pick)
	require.True(t, u.completionsOpen, "a press picks nothing yet")
	offset := u.chat.list.Offset()
	u.Update(tea.MouseMotionMsg{X: pick.X, Y: 0, Button: tea.MouseLeft})
	require.Equal(t, offset, u.chat.list.Offset(), "dragging from the item scrolls nothing beneath")
	u.Update(tea.MouseReleaseMsg(pick))
	require.False(t, u.completionsOpen, "a click on an item picks it")
	require.Equal(t, "file07.go", strings.TrimSpace(u.textarea.Value()))
	u.Update(pick)
	require.Equal(t, uiFocusEditor, u.focus, "the second press of a double click reaches nothing beneath")
}

// A press that only arms a question's button activates nothing, so after
// sliding off it, a quick click on the button still answers.
func TestQuickClickAfterSlidingOffAButtonActs(t *testing.T) {
	t.Parallel()
	u := newFrameTestUI(t)
	u.openBatchFormDialog(question.Request{Questions: []question.Question{
		{ID: "q", Type: question.TypeYesNo, Text: "Proceed?"},
	}})
	form, ok := u.activeInline.(*dialog.QuestionForm)
	require.True(t, ok)
	answers := 0
	form.OnAnswer = func([]question.Answer) { answers++ }
	yes := findPainted(t, u.View().Content, "Yes")
	press := tea.MouseClickMsg{X: yes.X, Y: yes.Y, Button: tea.MouseLeft}
	u.Update(press)
	u.Update(tea.MouseReleaseMsg{X: 0, Y: 0, Button: tea.MouseLeft})
	require.Zero(t, answers, "sliding off answers nothing")
	u.Update(press)
	u.Update(tea.MouseReleaseMsg(press))
	require.Equal(t, 1, answers, "a click right after answers")
}

// drawnScreen draws the UI beneath its dialogs onto a fresh screen.
func drawnScreen(u *UI) *uv.ScreenBuffer {
	scr := uv.NewScreenBuffer(u.width, u.height)
	u.drawBackdrop(scr, scr.Bounds())
	return &scr
}

// requireCells asserts that got shows the cells of want within rect.
func requireCells(t *testing.T, want, got *uv.ScreenBuffer, rect image.Rectangle, msg string) {
	t.Helper()
	for y := rect.Min.Y; y < rect.Max.Y; y++ {
		for x := rect.Min.X; x < rect.Max.X; x++ {
			require.Equal(t, want.CellAt(x, y), got.CellAt(x, y), "%s: cell %d,%d", msg, x, y)
		}
	}
}

// requireHoverPainted asserts that lit is plain with only rect painted as
// the pointer lights it.
func requireHoverPainted(t *testing.T, u *UI, plain, lit *uv.ScreenBuffer, rect image.Rectangle, msg string) {
	t.Helper()
	common.PaintHover(plain, u.com.Styles, rect)
	for y := range plain.Height() {
		for x := range plain.Width() {
			require.Equal(t, plain.CellAt(x, y), lit.CellAt(x, y), "%s: cell %d,%d", msg, x, y)
		}
	}
}

func TestCompletionPointerLeavesTheSelection(t *testing.T) {
	t.Parallel()
	u := newFrameTestUI(t)
	rect := openTestCompletions(t, u)
	plain := drawnScreen(u)

	u.Update(tea.MouseMotionMsg{X: rect.Min.X + 1, Y: rect.Min.Y})
	top := image.Rect(rect.Min.X, rect.Min.Y, rect.Max.X-1, rect.Min.Y+1)
	requireHoverPainted(t, u, plain, drawnScreen(u), top,
		"hover lights the top row and leaves the selection at the bottom")

	u.Update(common.CoalescedWheelMsg{Mouse: tea.Mouse{X: rect.Min.X + 1, Y: rect.Min.Y}, DeltaY: -3})
	u.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	require.Equal(t, "file00.go", strings.TrimSpace(u.textarea.Value()),
		"enter picks what the keys selected, not what the pointer touched")
}

func TestPillsTakeThePointer(t *testing.T) {
	t.Parallel()
	u := newFrameTestUI(t)
	u.com.Workspace = &testWorkspace{cfg: &config.Config{Options: &config.Options{TUI: &config.TUIOptions{}}}}
	u.session = &session.Session{ID: "s1", Todos: []session.Todo{{Content: "Refactor", Status: session.TodoStatusPending}}}
	u.promptQueue.SetFetched([]string{"next"})
	u.updateLayoutAndSize()
	// The pills move up as the list below them opens, so each click finds
	// its target anew.
	click := func(text string, dx int) {
		at := findPainted(t, u.View().Content, text)
		u.Update(tea.MouseClickMsg{X: at.X + dx, Y: at.Y, Button: tea.MouseLeft})
		u.Update(tea.MouseReleaseMsg{X: at.X + dx, Y: at.Y, Button: tea.MouseLeft})
	}

	frame := u.View().Content
	hint := findPainted(t, frame, "ctrl+t")
	u.Update(tea.MouseMotionMsg{X: hint.X, Y: hint.Y})
	require.Equal(t, pillToggle, u.pillHover)
	require.NotEqual(t, frame, u.View().Content, "the hint lights under the pointer")
	todo := findPainted(t, frame, "To-Do")
	u.Update(tea.MouseMotionMsg{X: todo.X, Y: todo.Y - 1})
	require.Equal(t, pillTodos, u.pillHover, "the border is part of the pill")
	u.Update(tea.MouseMotionMsg{X: 0, Y: 0})
	require.Equal(t, pillNone, u.pillHover)

	todo = findPainted(t, u.View().Content, "To-Do")
	u.Update(tea.MouseClickMsg{X: todo.X, Y: todo.Y, Button: tea.MouseLeft})
	u.Update(tea.MouseReleaseMsg{X: 0, Y: 0, Button: tea.MouseLeft})
	require.False(t, u.pillsExpanded, "letting go off the pill opens nothing")
	click("To-Do", 0)
	require.True(t, u.pillsExpanded, "a pill opens its list")
	require.Equal(t, pillSectionTodos, u.effectiveFocusedSection())
	click("Queued", 0)
	require.True(t, u.pillsExpanded)
	require.Equal(t, pillSectionQueue, u.effectiveFocusedSection(), "another pill shows its list instead")
	click("Queued", 1)
	require.False(t, u.pillsExpanded, "the pill whose list is shown closes it")
	click("ctrl+t", 0)
	require.True(t, u.pillsExpanded, "the hint opens the list")
	click("ctrl+t", 1)
	require.False(t, u.pillsExpanded, "and closes it")
}

// lostReleases send the release of a gesture held at at elsewhere: to
// another window, or to a dialog that opens over it.
var lostReleases = []struct {
	name      string
	interrupt func(u *UI, at image.Point)
}{
	{"blur", func(u *UI, _ image.Point) { u.Update(tea.BlurMsg{}) }},
	{"dialog", func(u *UI, at image.Point) {
		u.dialog.OpenDialog(dialog.NewPermissions(u.com, permission.PermissionRequest{ToolName: "custom"}))
		u.Update(tea.MouseMotionMsg{X: at.X, Y: at.Y, Button: tea.MouseLeft})
		u.dialog.CloseFrontDialog()
	}},
}

// A press beneath the dialogs lets go of what it held once the window loses
// focus or a dialog takes the pointer, because its release may never come.
// No later release acts on the button it began on.
func TestLostReleaseLetsGoOfButtons(t *testing.T) {
	t.Parallel()
	holders := []struct {
		name string
		// setup readies u and returns where the button is drawn, and a
		// report of whether it acted.
		setup func(t *testing.T, u *UI) (image.Point, func() bool)
	}{
		{"pill", func(t *testing.T, u *UI) (image.Point, func() bool) {
			u.com.Workspace = &testWorkspace{cfg: &config.Config{Options: &config.Options{TUI: &config.TUIOptions{}}}}
			u.session = &session.Session{ID: "s1", Todos: []session.Todo{{Content: "Refactor", Status: session.TodoStatusPending}}}
			u.updateLayoutAndSize()
			return findPainted(t, u.View().Content, "To-Do"), func() bool { return u.pillsExpanded }
		}},
		{"completion", func(t *testing.T, u *UI) (image.Point, func() bool) {
			u.com.Workspace = &testWorkspace{cfg: &config.Config{Options: &config.Options{TUI: &config.TUIOptions{}}}}
			u.focus = uiFocusEditor
			u.completions = completions.New(u.com.Styles.Completions.Normal, u.com.Styles.Completions.Focused, u.com.Styles.Completions.Match)
			u.completions.SetItems([]completions.FileCompletionValue{{Path: "file.go"}}, nil)
			u.textarea.SetValue("@")
			u.textarea.MoveToEnd()
			u.completionsOpen, u.completionsStartIndex = true, 0
			u.completionsPositionStart = image.Pt(5, 15)
			rect, ok := u.completionsRect()
			require.True(t, ok)
			return image.Pt(rect.Min.X+1, rect.Max.Y-1), func() bool { return strings.Contains(u.textarea.Value(), "file.go") }
		}},
		{"inline button", func(t *testing.T, u *UI) (image.Point, func() bool) {
			u.openBatchFormDialog(question.Request{Questions: []question.Question{
				{ID: "q", Type: question.TypeYesNo, Text: "Proceed?"},
			}})
			form, ok := u.activeInline.(*dialog.QuestionForm)
			require.True(t, ok)
			answered := false
			form.OnAnswer = func([]question.Answer) { answered = true }
			return findPainted(t, u.View().Content, "Yes"), func() bool { return answered }
		}},
	}
	for _, holder := range holders {
		for _, interruption := range lostReleases {
			t.Run(holder.name+"/"+interruption.name, func(t *testing.T) {
				t.Parallel()
				u := newFrameTestUI(t)
				at, acted := holder.setup(t, u)
				press := tea.MouseClickMsg{X: at.X, Y: at.Y, Button: tea.MouseLeft}
				u.Update(press)
				interruption.interrupt(u, at)
				u.Update(tea.MouseReleaseMsg(press))
				require.False(t, acted(), "the release acts on nothing")

				u.Update(tea.FocusMsg{})
				u.Update(focusedDrawMsg{report: u.focusReports})
				u.Update(press)
				u.Update(tea.MouseReleaseMsg(press))
				require.True(t, acted(), "a click on it afterwards acts")
			})
		}
	}
}

// A selection drag beneath the dialogs ends once the window loses focus or
// a dialog takes the pointer, because its release may never come. Later
// motion neither extends the selection nor scrolls the chat at its edge.
func TestLostReleaseEndsSelectionDrags(t *testing.T) {
	t.Parallel()
	drags := []struct {
		name string
		// setup returns a UI, where the drag begins and first moves to,
		// and what it selects.
		setup func(t *testing.T) (u *UI, from, to image.Point, selected func() string)
	}{
		{"chat", func(t *testing.T) (*UI, image.Point, image.Point, func() string) {
			u := newFrameTestUI(t)
			u.chat.ScrollToTop()
			u.chat.ScrollBy(20)
			from := findPainted(t, u.View().Content, "line 25")
			// The test items have no text to copy, so their range stands in.
			selected := func() string {
				if !u.chat.HasHighlight() {
					return ""
				}
				return fmt.Sprint(u.chat.getHighlightRange())
			}
			return u, from, from.Add(image.Pt(3, 0)), selected
		}},
		{"textarea", func(t *testing.T) (*UI, image.Point, image.Point, func() string) {
			u := newSelectionTestUI()
			for _, r := range "hello world" {
				u.textarea.InsertRune(r)
			}
			u.textarea.CursorStart()
			// The text starts past the 2-cell prompt, a row below the
			// attachments.
			from := image.Pt(u.layout.editor.Min.X+2, u.layout.editor.Min.Y+1)
			return u, from, from.Add(image.Pt(2, 0)), func() string { return u.textarea.SelectedText() }
		}},
	}
	for _, drag := range drags {
		for _, lost := range lostReleases {
			t.Run(drag.name+"/"+lost.name, func(t *testing.T) {
				t.Parallel()
				u, from, to, selected := drag.setup(t)
				u.Update(tea.MouseClickMsg{X: from.X, Y: from.Y, Button: tea.MouseLeft})
				u.Update(tea.MouseMotionMsg{X: to.X, Y: to.Y, Button: tea.MouseLeft})
				require.NotEmpty(t, selected(), "the drag selects")
				lost.interrupt(u, to)
				kept := selected()
				offset := u.chat.list.Offset()

				further := to.Add(image.Pt(3, 0))
				u.Update(tea.MouseMotionMsg{X: further.X, Y: further.Y})
				require.Equal(t, kept, selected(), "moving the pointer leaves the selection as it was")
				edge := image.Pt(further.X, u.layout.main.Max.Y-1)
				u.Update(tea.MouseMotionMsg{X: edge.X, Y: edge.Y, Button: tea.MouseLeft})
				require.Equal(t, kept, selected(), "nor does a press held elsewhere")
				require.Equal(t, offset, u.chat.list.Offset(), "which scrolls nothing at the chat's edge")
			})
		}
	}
}

// The pills and the keystroke hints light under the pointer as rows do: a
// shaded background and bold text over what is drawn, in no colour of
// their own.
func TestChromeHoverIsNeutral(t *testing.T) {
	t.Parallel()
	pills := func(t *testing.T) *UI {
		u := newFrameTestUI(t)
		u.com.Workspace = &testWorkspace{cfg: &config.Config{Options: &config.Options{TUI: &config.TUIOptions{}}}}
		u.session = &session.Session{ID: "s1", Todos: []session.Todo{{Content: "Refactor", Status: session.TodoStatusPending}}}
		u.promptQueue.SetFetched([]string{"next"})
		u.updateLayoutAndSize()
		return u
	}
	details := func(t *testing.T) *UI {
		u := newFrameTestUI(t)
		u.com.Workspace = &testWorkspace{cfg: &config.Config{Options: &config.Options{TUI: &config.TUIOptions{}}}}
		u.header = newHeader(u.com)
		u.forceCompactMode = true
		u.session = &session.Session{ID: "s1", Title: "Mouse"}
		u.updateLayoutAndSize()
		return u
	}
	pill := func(target pillTarget) func(*UI) image.Rectangle {
		return func(u *UI) image.Rectangle { return u.pillAreas[target].Add(u.layout.pills.Min) }
	}
	for _, tc := range []struct {
		name, text string
		open       func(*testing.T) *UI
		rect       func(*UI) image.Rectangle
	}{
		{"todo pill", "To-Do", pills, pill(pillTodos)},
		{"queue pill", "Queued", pills, pill(pillQueue)},
		{"ctrl+t hint", "ctrl+t", pills, pill(pillToggle)},
		{"ctrl+d hint", "ctrl+d open", details, func(u *UI) image.Rectangle { return u.header.hintArea }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			u := tc.open(t)
			at := findPainted(t, u.View().Content, tc.text)
			plain := drawnScreen(u)
			u.Update(tea.MouseMotionMsg{X: at.X, Y: at.Y})
			rect := tc.rect(u)
			require.True(t, at.In(rect))
			requireHoverPainted(t, u, plain, drawnScreen(u), rect, "only the control under the pointer lights")
		})
	}
}

// Keys, pastes, a resize, a held button and blur put out what the pointer
// lit, beneath the inline editor or in it, until it next moves with no
// button down.
func TestHoverGoesOutUntilThePointerMoves(t *testing.T) {
	t.Parallel()
	// Each control returns the UI showing it and the cells it lights.
	controls := map[string]func(*testing.T) (*UI, image.Rectangle){
		"pill": func(t *testing.T) (*UI, image.Rectangle) {
			u := newFrameTestUI(t)
			u.com.Workspace = &testWorkspace{cfg: &config.Config{Options: &config.Options{TUI: &config.TUIOptions{}}}}
			u.session = &session.Session{ID: "s1", Todos: []session.Todo{{Content: "Refactor", Status: session.TodoStatusPending}}}
			u.updateLayoutAndSize()
			u.View()
			return u, u.pillAreas[pillTodos].Add(u.layout.pills.Min)
		},
		"question choice": func(t *testing.T) (*UI, image.Rectangle) {
			u := newFrameTestUI(t)
			u.activeInline = dialog.NewQuestionForm(u.com.Styles, question.Request{Questions: []question.Question{{
				ID: "q", Type: question.TypeSingleChoice, Text: "Pick",
				Choices: []question.Choice{{ID: "a", Label: "Alpha"}, {ID: "b", Label: "Beta"}},
			}}})
			u.focus = uiFocusEditor
			u.updateLayoutAndSize()
			beta := findPainted(t, u.View().Content, "Beta")
			return u, image.Rect(u.layout.editor.Min.X, beta.Y, u.layout.editor.Max.X, beta.Y+1)
		},
	}
	events := map[string]func(u *UI, at image.Point) tea.Msg{
		"key":    func(*UI, image.Point) tea.Msg { return tea.KeyPressMsg{Code: tea.KeyRight} },
		"paste":  func(*UI, image.Point) tea.Msg { return tea.PasteMsg{} },
		"resize": func(u *UI, _ image.Point) tea.Msg { return tea.WindowSizeMsg{Width: u.width, Height: u.height} },
		"held button": func(_ *UI, at image.Point) tea.Msg {
			return tea.MouseMotionMsg{X: at.X, Y: at.Y, Button: tea.MouseLeft}
		},
		"blur": func(*UI, image.Point) tea.Msg { return tea.BlurMsg{} },
	}
	for control, open := range controls {
		for event, msg := range events {
			t.Run(control+"/"+event, func(t *testing.T) {
				t.Parallel()
				u, rect := open(t)
				at := image.Pt(rect.Min.X+2, (rect.Min.Y+rect.Max.Y-1)/2)
				plain := drawnScreen(u)
				lit := drawnScreen(u)
				common.PaintHover(lit, u.com.Styles, rect)

				u.Update(tea.MouseMotionMsg{X: at.X, Y: at.Y})
				requireCells(t, lit, drawnScreen(u), rect, "the pointer lights it")
				u.Update(msg(u, at))
				requireCells(t, plain, drawnScreen(u), rect, "the "+event+" puts it out")
				u.Update(tea.MouseMotionMsg{X: at.X + 1, Y: at.Y})
				requireCells(t, lit, drawnScreen(u), rect, "moving the pointer lights it again")
			})
		}
	}
}

// A held button puts out what the pointer lit even when the UI dropped its
// press, as it does the click that focuses the window.
func TestHeldButtonPutsOutHoverAfterADroppedPress(t *testing.T) {
	t.Parallel()
	// Each control returns the UI showing it and a point the pointer
	// lights it from.
	for name, open := range map[string]func(*testing.T) (*UI, image.Point){
		"pill": func(t *testing.T) (*UI, image.Point) {
			u := newFrameTestUI(t)
			u.com.Workspace = &testWorkspace{cfg: &config.Config{Options: &config.Options{TUI: &config.TUIOptions{}}}}
			u.session = &session.Session{ID: "s1", Todos: []session.Todo{{Content: "Refactor", Status: session.TodoStatusPending}}}
			u.updateLayoutAndSize()
			pill := u.pillAreas[pillTodos].Add(u.layout.pills.Min)
			return u, image.Pt(pill.Min.X+2, (pill.Min.Y+pill.Max.Y-1)/2)
		},
		"chat link": func(t *testing.T) (*UI, image.Point) {
			u := newFrameTestUI(t)
			setChatMessages(t, u.chat,
				&spotTestItem{focusableTestItem{testMessageItem: testMessageItem{id: "a", text: "see link and more"}}},
			)
			u.chat.Blur()
			return u, image.Pt(u.layout.main.Min.X+5, rowOf(t, u.View().Content, "see link"))
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			u, at := open(t)
			plain := u.View().Content
			u.Update(tea.BlurMsg{})
			u.Update(tea.FocusMsg{})
			u.Update(tea.MouseMotionMsg{X: at.X, Y: at.Y})
			require.NotEqual(t, plain, u.View().Content, "the pointer lights it")
			u.Update(tea.MouseClickMsg{X: at.X, Y: at.Y, Button: tea.MouseLeft})
			u.Update(tea.MouseMotionMsg{X: at.X + 1, Y: at.Y, Button: tea.MouseLeft})
			require.Equal(t, plain, u.View().Content, "the held button puts it out")
		})
	}
}

// A press held on a control puts out what the pointer lit and shows, apart
// from hover, whether letting go would act: pressed while the pointer is
// on the control it began on, and plain once it slides off, even onto
// another control.
func TestHeldPressShowsWhereReleaseActs(t *testing.T) {
	t.Parallel()
	// Each control returns the UI showing it, a point on it, and a point
	// on nothing a release there would act on.
	for name, open := range map[string]func(*testing.T) (u *UI, on, off image.Point){
		"pill": func(t *testing.T) (*UI, image.Point, image.Point) {
			u := newFrameTestUI(t)
			u.com.Workspace = &testWorkspace{cfg: &config.Config{Options: &config.Options{TUI: &config.TUIOptions{}}}}
			u.session = &session.Session{ID: "s1", Todos: []session.Todo{{Content: "Refactor", Status: session.TodoStatusPending}}}
			u.updateLayoutAndSize()
			pill := u.pillAreas[pillTodos].Add(u.layout.pills.Min)
			on := image.Pt(pill.Min.X+2, (pill.Min.Y+pill.Max.Y-1)/2)
			return u, on, image.Pt(on.X, u.layout.main.Min.Y+1)
		},
		"completion onto the next": func(t *testing.T) (*UI, image.Point, image.Point) {
			u := newFrameTestUI(t)
			rect := openTestCompletions(t, u)
			on := image.Pt(rect.Min.X+2, rect.Min.Y)
			return u, on, on.Add(image.Pt(0, 1))
		},
		"attachment": func(t *testing.T) (*UI, image.Point, image.Point) {
			u := newAttachmentPreviewTestUI(t, message.Attachment{FileName: "a.txt", MimeType: "text/plain", Content: []byte("hi")})
			on := findPainted(t, fullFrame(u), "a.txt")
			return u, on, on.Add(image.Pt(20, 0))
		},
		"question button onto the other": func(t *testing.T) (*UI, image.Point, image.Point) {
			u := newFrameTestUI(t)
			u.activeInline = dialog.NewQuestionForm(u.com.Styles, question.Request{Questions: []question.Question{{
				ID: "confirm", Type: question.TypeYesNo, Text: "Proceed?",
			}}})
			u.focusActiveInline(uiFocusEditor)
			u.updateLayoutAndSize()
			frame := fullFrame(u)
			return u, findPainted(t, frame, "Yes"), findPainted(t, frame, "No")
		},
		"permission button onto the other": func(t *testing.T) (*UI, image.Point, image.Point) {
			u := newFrameTestUI(t)
			u.dialog.OpenDialog(dialog.NewPermissions(u.com, permission.PermissionRequest{ToolName: "custom"}))
			frame := fullFrame(u)
			return u, findPainted(t, frame, "Deny"), findPainted(t, frame, "Allow")
		},
		"picker row onto the next": func(t *testing.T) (*UI, image.Point, image.Point) {
			u := newFrameTestUI(t)
			u.dialog.OpenDialog(dialog.NewNotifications(u.com))
			frame := fullFrame(u)
			return u, findPainted(t, frame, "OSC"), findPainted(t, frame, "Bell")
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			u, on, off := open(t)
			plain := fullFrame(u)
			u.Update(tea.MouseMotionMsg{X: on.X, Y: on.Y})
			hovered := fullFrame(u)
			require.NotEqual(t, plain, hovered, "the pointer lights it")

			u.Update(tea.MouseClickMsg{X: on.X, Y: on.Y, Button: tea.MouseLeft})
			u.Update(tea.MouseMotionMsg{X: on.X + 1, Y: on.Y, Button: tea.MouseLeft})
			pressed := fullFrame(u)
			require.NotEqual(t, hovered, pressed, "a held press looks apart from hover")
			require.NotEqual(t, plain, pressed, "a held press shows")

			u.Update(tea.MouseMotionMsg{X: off.X, Y: off.Y, Button: tea.MouseLeft})
			require.Equal(t, plain, fullFrame(u), "sliding off shows that letting go does nothing")
			u.Update(tea.MouseMotionMsg{X: on.X, Y: on.Y, Button: tea.MouseLeft})
			require.Equal(t, pressed, fullFrame(u), "sliding back shows the press again")
		})
	}
}

func TestInitializeButtonsTakeThePointer(t *testing.T) {
	t.Parallel()
	for i, button := range []string{"Yep!", "Nope"} {
		t.Run(button, func(t *testing.T) {
			t.Parallel()
			u := newFrameTestUI(t)
			u.com.Workspace = &testWorkspace{cfg: &config.Config{Options: &config.Options{InitializeAs: "AGENTS.md", TUI: &config.TUIOptions{}}}}
			u.header = newHeader(u.com)
			u.state = uiInitialize
			u.updateLayoutAndSize()

			frame := u.View().Content
			at := findPainted(t, frame, button)
			require.Equal(t, i, u.initButtonAt(at.X, at.Y))
			u.Update(tea.MouseMotionMsg{X: at.X, Y: at.Y})
			require.NotEqual(t, frame, u.View().Content, "the button lights under the pointer")
			_, cmd := u.Update(tea.MouseClickMsg{X: at.X, Y: at.Y, Button: tea.MouseLeft})
			require.Nil(t, cmd, "a press answers nothing yet")
			_, cmd = u.Update(tea.MouseReleaseMsg{X: 0, Y: 0, Button: tea.MouseLeft})
			require.Nil(t, cmd, "letting go off the button pressed answers nothing")
			require.Equal(t, uiInitialize, u.state)
			u.Update(tea.MouseClickMsg{X: at.X, Y: at.Y, Button: tea.MouseLeft})
			_, cmd = u.Update(tea.MouseReleaseMsg{X: at.X, Y: at.Y, Button: tea.MouseLeft})
			require.NotNil(t, cmd, "a click answers the prompt")
			if button == "Nope" {
				require.Equal(t, uiLanding, u.state)
			}
		})
	}
}

func TestDetailsHintAndPanelTakeThePointer(t *testing.T) {
	t.Parallel()
	u := newFrameTestUI(t)
	u.com.Workspace = &testWorkspace{cfg: &config.Config{Options: &config.Options{TUI: &config.TUIOptions{}}}}
	u.header = newHeader(u.com)
	u.forceCompactMode = true
	u.session = &session.Session{ID: "s1", Title: "Mouse"}
	u.updateLayoutAndSize()

	frame := u.View().Content
	hint := findPainted(t, frame, "ctrl+d open")
	u.Update(tea.MouseMotionMsg{X: hint.X, Y: hint.Y})
	require.True(t, u.detailsHintLit)
	require.NotEqual(t, frame, u.View().Content, "the hint lights under the pointer")

	u.Update(tea.MouseClickMsg{X: hint.X, Y: hint.Y, Button: tea.MouseLeft})
	require.False(t, u.detailsOpen, "a press on the hint opens nothing yet")
	u.Update(tea.MouseReleaseMsg{X: hint.X, Y: hint.Y, Button: tea.MouseLeft})
	require.True(t, u.detailsOpen, "the hint opens the details")
	require.Equal(t, hint, findPainted(t, u.View().Content, "ctrl+d close"))
	panel := u.detailsPanel
	require.False(t, panel.Empty())

	u.focus = uiFocusEditor
	u.Update(tea.MouseClickMsg{X: panel.Min.X + 2, Y: panel.Max.Y - 1, Button: tea.MouseLeft})
	require.True(t, u.detailsOpen, "a click on the panel keeps it open")
	require.Equal(t, uiFocusEditor, u.focus, "and reaches nothing beneath")
	offset := u.chat.list.Offset()
	u.Update(common.CoalescedWheelMsg{Mouse: tea.Mouse{X: panel.Min.X + 2, Y: panel.Min.Y + 1}, DeltaY: -3})
	require.Equal(t, offset, u.chat.list.Offset(), "nor does the wheel")

	beside := tea.MouseClickMsg{X: panel.Min.X + 2, Y: panel.Max.Y + 1, Button: tea.MouseLeft}
	u.Update(beside)
	require.False(t, u.detailsOpen, "a click elsewhere closes it")
	require.Equal(t, uiFocusEditor, u.focus, "and goes no further")
	u.Update(tea.MouseReleaseMsg(beside))
	u.Update(beside)
	require.Equal(t, uiFocusEditor, u.focus, "nor does the second press of a double click")

	u.detailsOpen = true
	u.updateLayoutAndSize()
	offset = u.chat.list.Offset()
	top := tea.Mouse{X: 0, Y: 0, Button: tea.MouseLeft}
	u.Update(tea.MouseClickMsg(top))
	for range 5 {
		u.Update(tea.MouseMotionMsg(top))
	}
	require.False(t, u.detailsOpen)
	require.Equal(t, offset, u.chat.list.Offset(), "nor does a drag from the click that closed it")
}

// In a short window the details panel covers an inline form, which neither
// lights nor scrolls under the pointer there.
func TestDetailsPanelCoversInlineForms(t *testing.T) {
	t.Parallel()
	u := newFrameTestUI(t)
	u.com.Config().Options = &config.Options{}
	u.session = &session.Session{ID: "details"}
	u.header = newHeader(u.com)
	u.width, u.height = 100, 18
	u.updateLayoutAndSize()
	u.chat.SetMessages(frameTestItems("message")...)
	require.True(t, u.isCompact)
	u.Update(tea.KeyPressMsg{Code: 'd', Mod: tea.ModCtrl})
	require.Contains(t, ansi.Strip(u.View().Content), "Modified Files", "the panel must open")

	buttons := dialog.NewQuestionForm(u.com.Styles, question.Request{Questions: []question.Question{{
		ID: "proceed", Type: question.TypeYesNo, Text: "Proceed?",
	}}})
	u.activeInline = buttons
	drawButtons := func() string {
		scr := uv.NewScreenBuffer(u.width, u.height)
		buttons.Draw(scr, u.layout.editor)
		return scr.Render()
	}
	unlit := drawButtons()
	yes := findPainted(t, unlit, "Yes")
	require.True(t, yes.In(u.detailsPanel), "the panel must cover the buttons")
	u.Update(tea.MouseMotionMsg{X: yes.X, Y: yes.Y})
	require.Equal(t, unlit, drawButtons(), "a button beneath the panel stays unlit")
	u.detailsOpen = false
	u.Update(tea.MouseMotionMsg{X: yes.X, Y: yes.Y})
	require.NotEqual(t, unlit, drawButtons(), "the button lights once the panel is gone")
	u.detailsOpen = true

	form := dialog.NewQuestionForm(u.com.Styles, question.Request{Questions: []question.Question{{
		ID: "answer", Type: question.TypeFreeText, Text: "Answer",
		Description: strings.Repeat("Question context.  \n", 40),
	}}})
	u.activeInline = form
	drawForm := func() string {
		scr := uv.NewScreenBuffer(u.width, u.height)
		form.Draw(scr, u.layout.editor)
		return scr.Render()
	}
	top := u.layout.editor.Min
	require.True(t, top.In(u.detailsPanel), "the panel must cover the form's top")
	before := drawForm()
	u.Update(common.CoalescedWheelMsg{Mouse: tea.Mouse{X: top.X, Y: top.Y}, DeltaY: 6})
	require.Equal(t, before, drawForm(), "the wheel leaves the form beneath the panel")

	below := image.Pt(top.X, u.detailsPanel.Max.Y)
	require.True(t, below.In(u.layout.editor), "the form must show below the panel")
	u.Update(common.CoalescedWheelMsg{Mouse: tea.Mouse{X: below.X, Y: below.Y}, DeltaY: 6})
	require.NotEqual(t, before, drawForm(), "the wheel scrolls the form below the panel")
}

// Only a selection drag begun on the chat scrolls it at its edges. A press
// held on a control above or below the chat scrolls nothing, wherever the
// pointer goes.
func TestOnlyChatDragsEdgeScroll(t *testing.T) {
	t.Parallel()
	pills := func(t *testing.T) (*UI, image.Point) {
		u := newFrameTestUI(t)
		u.com.Workspace = &testWorkspace{cfg: &config.Config{Options: &config.Options{TUI: &config.TUIOptions{}}}}
		u.session = &session.Session{ID: "s1", Todos: []session.Todo{{Content: "Refactor", Status: session.TodoStatusPending}}}
		u.updateLayoutAndSize()
		return u, findPainted(t, u.View().Content, "To-Do")
	}
	hint := func(t *testing.T) (*UI, image.Point) {
		u := newFrameTestUI(t)
		u.com.Workspace = &testWorkspace{cfg: &config.Config{Options: &config.Options{TUI: &config.TUIOptions{}}}}
		u.header = newHeader(u.com)
		u.forceCompactMode = true
		u.session = &session.Session{ID: "s1", Title: "Mouse"}
		u.updateLayoutAndSize()
		return u, findPainted(t, u.View().Content, "ctrl+d open")
	}
	chat := func(t *testing.T) (*UI, image.Point) {
		u := newFrameTestUI(t)
		u.chat.ScrollToTop()
		u.chat.ScrollBy(20)
		return u, findPainted(t, u.View().Content, "line 25")
	}
	for _, tc := range []struct {
		name   string
		open   func(*testing.T) (*UI, image.Point)
		top    bool // drag to the chat's top edge rather than its bottom
		scroll bool
	}{
		{"pill", pills, false, false},
		{"details hint", hint, true, false},
		{"chat selection down", chat, false, true},
		{"chat selection up", chat, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			u, at := tc.open(t)
			u.chat.ScrollToTop()
			u.chat.ScrollBy(20)
			u.View()
			offset := u.chat.list.Offset()
			u.Update(tea.MouseClickMsg{X: at.X, Y: at.Y, Button: tea.MouseLeft})
			edge := image.Pt(at.X, u.layout.main.Max.Y-1)
			if tc.top {
				edge.Y = 0
			}
			for range 3 {
				u.Update(tea.MouseMotionMsg{X: edge.X, Y: edge.Y, Button: tea.MouseLeft})
			}
			if tc.scroll {
				require.NotEqual(t, offset, u.chat.list.Offset(), "a drag from the chat scrolls it at its edge")
			} else {
				require.Equal(t, offset, u.chat.list.Offset(), "a press held off the chat scrolls nothing")
			}
		})
	}
}

// The wheel scrolls an inline question's summary by as far as it turned,
// and only while the pointer is over the summary or its scrollbar.
func TestInlineQuestionWheelScrollsTheSummary(t *testing.T) {
	t.Parallel()
	var qs []question.Question
	for i := range 60 {
		qs = append(qs, question.Question{ID: strconv.Itoa(i), Type: question.TypeYesNo, Text: "Question " + strconv.Itoa(i) + "?"})
	}
	u := newFrameTestUI(t)
	f := dialog.NewQuestionForm(u.com.Styles, question.Request{Questions: qs})
	f.HandleKey(tea.KeyPressMsg{Code: '[', Text: "["})
	u.activeInline = f
	u.focusActiveInline(uiFocusEditor)
	u.updateLayoutAndSize()
	wheel := func(at image.Point, dy float64) {
		u.Update(common.CoalescedWheelMsg{Mouse: tea.Mouse{X: at.X, Y: at.Y, Button: tea.MouseWheelDown}, DeltaY: dy})
	}

	frame := u.View().Content
	wheel(findPainted(t, frame, "Ready to go?"), 3)
	require.Contains(t, ansi.Strip(u.View().Content), "• Question 0?:", "the wheel over the title scrolls nothing")
	wheel(findPainted(t, frame, "• Question 0?:"), 3)
	frame = ansi.Strip(u.View().Content)
	require.NotContains(t, frame, "• Question 2?:", "over the summary it scrolls as far as it turned")
	require.Contains(t, frame, "• Question 3?:")
}
