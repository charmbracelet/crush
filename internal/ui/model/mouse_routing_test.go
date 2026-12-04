package model

import (
	"image"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/question"
	"github.com/charmbracelet/crush/internal/ui/attachments"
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

// screenOf returns the cells of the next frame, so tests can read styles.
func screenOf(u *UI) uv.ScreenBuffer {
	scr := uv.NewScreenBuffer(u.width, u.height)
	uv.NewStyledString(u.View().Content).Draw(scr, scr.Bounds())
	return scr
}

// clickAt sends a left click and its release at p. Each call is a separate
// gesture, so it first lets the double-click guard lapse.
func clickAt(u *UI, p image.Point) {
	u.lastActivation = clickActivation{}
	u.Update(tea.MouseClickMsg{X: p.X, Y: p.Y, Button: tea.MouseLeft})
	u.Update(tea.MouseReleaseMsg{X: p.X, Y: p.Y, Button: tea.MouseLeft})
}

func TestOnlyLeftClicksAct(t *testing.T) {
	t.Parallel()
	type target func(*testing.T) (u *UI, at image.Point, acted func() bool)
	chatAt := func(at image.Point) target {
		return func(t *testing.T) (*UI, image.Point, func() bool) {
			u := newFrameTestUI(t)
			u.chat.SetMessages(frameTestItems("message")[:12]...)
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
		release  bool
	}{
		{"chat text", chatAt(image.Pt(5, 4)), true, false},
		{"left of the chat", chatAt(image.Pt(2, 4)), false, false},
		{"right of the chat", chatAt(image.Pt(43, 4)), false, false},
		{"chat scrollbar", func(t *testing.T) (*UI, image.Point, func() bool) {
			u := newScrollbarTestUI(t)
			return u, image.Pt(42, 9), func() bool { return u.chat.Offset() != 0 }
		}, true, false},
		{"inline answer", func(t *testing.T) (*UI, image.Point, func() bool) {
			u := newFrameTestUI(t)
			f := dialog.NewQuestionForm(u.com.Styles, question.Request{Questions: []question.Question{{
				ID: "confirm", Type: question.TypeYesNo, Text: "Proceed?",
			}}})
			answered := false
			f.OnAnswer = func([]question.Answer) { answered = true }
			u.activeInline = f
			u.updateLayoutAndSize()
			return u, findPainted(t, u.View().Content, "Yes"), func() bool { return answered }
		}, true, true},
		{"pill", func(t *testing.T) (*UI, image.Point, func() bool) {
			u := newChromeTestUI(t)
			return u, findPainted(t, u.View().Content, "Queued"), func() bool {
				return strings.Contains(ansi.Strip(u.View().Content), "queued alpha")
			}
		}, true, false},
		{"initialize button", func(t *testing.T) (*UI, image.Point, func() bool) {
			u := newInitializeTestUI(t)
			return u, findPainted(t, u.View().Content, "Nope"), func() bool { return u.state == uiLanding }
		}, true, true},
	} {
		for _, button := range []tea.MouseButton{tea.MouseLeft, tea.MouseRight, tea.MouseMiddle} {
			t.Run(tc.name+"/"+button.String(), func(t *testing.T) {
				t.Parallel()
				u, at, acted := tc.open(t)
				u.Update(tea.MouseClickMsg{X: at.X, Y: at.Y, Button: button})
				if tc.release {
					u.Update(tea.MouseReleaseMsg{X: at.X, Y: at.Y, Button: button})
				}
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

// An unfocused question form starts a text selection on press, so the
// press must move focus too.
func TestSelectingInlineTextFocusesEditor(t *testing.T) {
	t.Parallel()
	u := newFrameTestUI(t)
	f := dialog.NewQuestionForm(u.com.Styles, question.Request{Questions: []question.Question{{
		ID: "answer", Type: question.TypeFreeText, Text: "Answer",
	}}})
	u.activeInline = f
	u.focusActiveInline(uiFocusEditor)
	u.updateLayoutAndSize()
	f.HandlePaste(tea.PasteMsg{Content: "copy me"})
	u.focusActiveInline(uiFocusMain)
	at := findPainted(t, u.View().Content, "copy me")
	u.Update(tea.MouseClickMsg{X: at.X, Y: at.Y, Button: tea.MouseLeft})
	require.Equal(t, uiFocusEditor, u.focus)
}

func TestDialogOpenedByUpdateEndsConversationDrag(t *testing.T) {
	t.Parallel()
	u := newFrameTestUI(t)
	u.chat.SetMessages(frameTestItems("message")[:12]...)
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
	}
	u.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	require.Len(t, answers, 1)
	require.Equal(t, []string{"a", "b"}, answers[0].SelectedIDs)
}

func TestDialogEndsConversationDragBeneathIt(t *testing.T) {
	t.Parallel()
	u := newFrameTestUI(t)
	u.chat.SetMessages(frameTestItems("message")[:12]...)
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

// A drag that crosses an inline question must not leave a choice
// looking hovered, so motion with a held button clears the hover.
func TestInlineHoverIgnoresHeldButton(t *testing.T) {
	t.Parallel()
	u := newScrollbarTestUI(t)
	f := dialog.NewQuestionForm(u.com.Styles, question.Request{Questions: []question.Question{{
		ID: "pick", Type: question.TypeSingleChoice, Text: "Pick one",
		Choices: []question.Choice{{ID: "a", Label: "Alpha"}, {ID: "g", Label: "Gamma"}},
	}}})
	u.activeInline = f
	u.layout.editor = image.Rect(3, 15, 73, 30)
	draw := func() uv.ScreenBuffer {
		scr := uv.NewScreenBuffer(80, 35)
		f.Draw(scr, u.layout.editor)
		return scr
	}
	idle := draw()
	gamma := findPainted(t, idle.Render(), "Gamma")
	idleBg := idle.CellAt(gamma.X, gamma.Y).Style.Bg
	u.Update(tea.MouseMotionMsg(tea.Mouse{X: gamma.X, Y: gamma.Y, Button: tea.MouseLeft}))
	require.Equal(t, idleBg, draw().CellAt(gamma.X, gamma.Y).Style.Bg, "a held button does not hover")
	u.Update(tea.MouseMotionMsg(tea.Mouse{X: gamma.X, Y: gamma.Y}))
	require.NotEqual(t, idleBg, draw().CellAt(gamma.X, gamma.Y).Style.Bg, "a free pointer hovers")
	u.Update(tea.MouseMotionMsg(tea.Mouse{X: gamma.X + 1, Y: gamma.Y, Button: tea.MouseLeft}))
	require.Equal(t, idleBg, draw().CellAt(gamma.X, gamma.Y).Style.Bg, "pressing a button clears the hover")
}

func TestAttachmentRemovalHoverOnLandingScreen(t *testing.T) {
	t.Parallel()
	u := newScrollbarTestUI(t)
	u.com.Config().Options = &config.Options{}
	u.header = newHeader(u.com)
	u.state = uiLanding
	u.mouseEnabled = true
	require.Equal(t, tea.MouseModeAllMotion, u.View().MouseMode, "landing must report hover")

	u.attachments = attachments.New(attachments.NewRenderer(u.com.Styles.Attachments), attachments.Keymap{})
	u.attachments.Update(message.Attachment{FileName: "a.png"})
	u.layout.editor = image.Rect(3, 15, 73, 30)
	idle := u.attachments.Render(u.layout.editor.Dx())
	x := strings.Index(ansi.Strip(idle), styles.RemoveIcon)
	require.GreaterOrEqual(t, x, 0)
	rx := u.layout.editor.Min.X + ansi.StringWidth(ansi.Strip(idle)[:x])
	u.Update(tea.MouseMotionMsg{X: rx, Y: u.layout.editor.Min.Y})
	require.NotEqual(t, idle, u.attachments.Render(u.layout.editor.Dx()), "the remove mark must show hover")
	u.Update(tea.MouseMotionMsg{X: rx + 1, Y: u.layout.editor.Min.Y, Button: tea.MouseLeft})
	require.Equal(t, idle, u.attachments.Render(u.layout.editor.Dx()), "a held button clears attachment hover")
}

// newInitializeTestUI returns a UI on the Initialize screen.
func newInitializeTestUI(t *testing.T) *UI {
	t.Helper()
	u := newFrameTestUI(t)
	u.com.Config().Options = &config.Options{InitializeAs: "AGENTS.md"}
	u.header = newHeader(u.com)
	u.setState(uiInitialize, uiFocusNone)
	return u
}

// The Initialize screen's buttons work like other buttons: hover paints the
// one under the pointer without moving the keyboard choice, and a click
// acts on the button it lands on.
func TestInitializeButtonsTakePointer(t *testing.T) {
	t.Parallel()
	u := newInitializeTestUI(t)
	idle := screenOf(u)
	yes, no := findPainted(t, idle.Render(), "Yep!"), findPainted(t, idle.Render(), "Nope")
	u.Update(tea.MouseMotionMsg(tea.Mouse{X: yes.X, Y: yes.Y}))
	hovered := screenOf(u)
	require.NotEqual(t, idle.CellAt(yes.X, yes.Y).Style, hovered.CellAt(yes.X, yes.Y).Style, "hover paints the button")
	require.Equal(t, idle.CellAt(no.X, no.Y).Style, hovered.CellAt(no.X, no.Y).Style, "hover keeps the keyboard choice")
	u.Update(tea.MouseMotionMsg(tea.Mouse{X: yes.X, Y: yes.Y + 1}))
	require.Equal(t, idle.CellAt(yes.X, yes.Y).Style, screenOf(u).CellAt(yes.X, yes.Y).Style, "leaving clears the hover")
	u.Update(tea.MouseMotionMsg(tea.Mouse{X: yes.X, Y: yes.Y}))
	u.Update(tea.KeyPressMsg{Code: tea.KeyUp})
	require.Equal(t, idle.CellAt(yes.X, yes.Y).Style, screenOf(u).CellAt(yes.X, yes.Y).Style, "keys clear the hover")
	u.Update(tea.MouseMotionMsg(tea.Mouse{X: yes.X, Y: yes.Y}))
	u.Update(tea.MouseMotionMsg(tea.Mouse{X: yes.X + 1, Y: yes.Y, Button: tea.MouseLeft}))
	require.Equal(t, idle.CellAt(yes.X, yes.Y).Style, screenOf(u).CellAt(yes.X, yes.Y).Style, "a held button clears the hover")
	clickAt(u, no)
	require.Equal(t, uiLanding, u.state, "clicking Nope skips initialization")
}

// TestWindowBlurRequiresFocusedDraw checks that draws while the terminal is
// blurred do not rearm chrome, inline controls or dialogs, and that the click
// that focuses the window is ignored until a frame has been drawn since that
// focus report, though View runs after every update.
func TestWindowBlurRequiresFocusedDraw(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		setup func(*testing.T) (u *UI, at image.Point, acted func() bool)
	}{
		{"initialize button", func(t *testing.T) (*UI, image.Point, func() bool) {
			u := newInitializeTestUI(t)
			return u, findPainted(t, screenOf(u).Render(), "Nope"), func() bool { return u.state == uiLanding }
		}},
		{"pill", func(t *testing.T) (*UI, image.Point, func() bool) {
			u := newChromeTestUI(t)
			return u, findPainted(t, screenOf(u).Render(), "Queued"), func() bool {
				return u.pillsExpanded
			}
		}},
		{"question button", func(t *testing.T) (*UI, image.Point, func() bool) {
			u := newFrameTestUI(t)
			answered := false
			f := dialog.NewQuestionForm(u.com.Styles, question.Request{Questions: []question.Question{{
				ID: "q", Type: question.TypeYesNo, Text: "Proceed?",
			}}})
			f.OnAnswer = func([]question.Answer) { answered = true }
			u.activeInline = f
			u.focusActiveInline(uiFocusEditor)
			u.updateLayoutAndSize()
			return u, findPainted(t, screenOf(u).Render(), "Yes"), func() bool { return answered }
		}},
		{"plan handoff button", func(t *testing.T) (*UI, image.Point, func() bool) {
			u := newFrameTestUI(t)
			confirmed := false
			p := dialog.NewPlanHandoffInline(u.com)
			p.OnConfirm = func(bool) tea.Cmd { confirmed = true; return nil }
			u.activeInline = p
			u.focusActiveInline(uiFocusEditor)
			u.updateLayoutAndSize()
			return u, findPainted(t, screenOf(u).Render(), "Start coding"), func() bool { return confirmed }
		}},
		{"dialog", func(t *testing.T) (*UI, image.Point, func() bool) {
			u, ws := newModeMenuTestUI(t)
			clickAt(u, u.status.badgeArea.Min)
			return u, findPainted(t, screenOf(u).Render(), "YOLO MODE"), func() bool {
				return ws.permMode == permission.PermissionModeYolo
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			u, at, acted := tc.setup(t)
			u.Update(tea.BlurMsg{})
			screenOf(u)
			clickAt(u, at)
			require.False(t, acted(), "unfocused draws must not rearm clicks")
			u.Update(tea.FocusMsg{})
			screenOf(u)
			clickAt(u, at)
			require.False(t, acted(), "the click that focuses the window is ignored")
			earlier := u.focusReports
			u.Update(tea.BlurMsg{})
			u.Update(tea.FocusMsg{})
			screenOf(u)
			u.Update(focusedDrawMsg{report: earlier})
			screenOf(u)
			clickAt(u, at)
			require.False(t, acted(), "a frame drawn since an earlier focus ends nothing")
			u.Update(focusedDrawMsg{report: u.focusReports})
			screenOf(u)
			clickAt(u, at)
			require.True(t, acted(), "a frame later, clicks act again")
		})
	}
}

// The release of a press the UI drops acts on nothing, not even a button
// that an earlier press armed and whose own release went astray, nor a
// dialog.
func TestDroppedPressReleasesNothing(t *testing.T) {
	t.Parallel()
	t.Run("second press of a double click", func(t *testing.T) {
		t.Parallel()
		u := newFrameTestUI(t)
		confirmed := false
		p := dialog.NewPlanHandoffInline(u.com)
		p.OnConfirm = func(bool) tea.Cmd { confirmed = true; return nil }
		u.activeInline = p
		u.focusActiveInline(uiFocusEditor)
		u.updateLayoutAndSize()
		at := findPainted(t, screenOf(u).Render(), "Start coding")
		press := tea.Mouse{X: at.X, Y: at.Y, Button: tea.MouseLeft}
		u.Update(tea.MouseClickMsg(press))
		u.Update(tea.MouseClickMsg(press))
		u.Update(tea.MouseReleaseMsg(press))
		require.False(t, confirmed, "the dropped press's release acts on nothing")
	})
	t.Run("click that focuses the window", func(t *testing.T) {
		t.Parallel()
		u, ws := newModeMenuTestUI(t)
		u.Update(tea.MouseClickMsg{X: u.status.badgeArea.Min.X, Y: u.status.badgeArea.Min.Y, Button: tea.MouseLeft})
		yolo := findPainted(t, screenOf(u).Render(), "YOLO MODE")
		u.Update(tea.BlurMsg{})
		u.Update(tea.FocusMsg{})
		screenOf(u)
		clickAt(u, yolo)
		require.NotEqual(t, permission.PermissionModeYolo, ws.permMode, "the dropped press's release picks no mode")
		require.True(t, u.dialog.ContainsDialog(dialog.ModeMenuID))
	})
}

// A blur loses the release of whatever press is held, so it ends every
// gesture, as a dialog opening over them does: a drag selects no more, and a
// held button acts on no later release.
func TestBlurEndsHeldGestures(t *testing.T) {
	t.Parallel()
	refocus := func(u *UI) {
		u.Update(tea.BlurMsg{})
		u.Update(tea.FocusMsg{})
		u.Update(focusedDrawMsg{report: u.focusReports})
	}
	t.Run("chat selection", func(t *testing.T) {
		t.Parallel()
		u := newFrameTestUI(t)
		u.chat.SetMessages(frameTestItems("message")[:12]...)
		u.layout.main = image.Rect(3, 2, 43, 12)
		u.chat.SetSize(40, 10)
		u.chat.ScrollToTop()
		u.Update(tea.MouseClickMsg{X: 10, Y: 4, Button: tea.MouseLeft})
		u.Update(tea.MouseMotionMsg{X: 20, Y: 6, Button: tea.MouseLeft})
		require.True(t, u.chat.HasHighlight())
		refocus(u)
		// A later press the chat never sees, such as one on a pill, drags
		// with the button held.
		u.Update(tea.MouseMotionMsg{X: 25, Y: 10, Button: tea.MouseLeft})
		require.False(t, u.chat.HasHighlight(), "the blur ended the drag")
	})
	t.Run("inline button", func(t *testing.T) {
		t.Parallel()
		u := newFrameTestUI(t)
		confirmed := false
		p := dialog.NewPlanHandoffInline(u.com)
		p.OnConfirm = func(bool) tea.Cmd { confirmed = true; return nil }
		u.activeInline = p
		u.focusActiveInline(uiFocusEditor)
		u.updateLayoutAndSize()
		at := findPainted(t, screenOf(u).Render(), "Start coding")
		u.Update(tea.MouseClickMsg{X: at.X, Y: at.Y, Button: tea.MouseLeft})
		refocus(u)
		u.Update(tea.MouseReleaseMsg{X: at.X, Y: at.Y, Button: tea.MouseLeft})
		require.False(t, confirmed, "a release after the blur acts on nothing")
	})
}

// A focus report can go astray, as when it comes while another program has
// the terminal. Typing shows the window has focus, so clicks act again.
func TestTypingEndsTheBlurGuard(t *testing.T) {
	t.Parallel()
	for name, typed := range map[string]tea.Msg{
		"key":   tea.KeyPressMsg{Code: tea.KeyDown},
		"paste": tea.PasteMsg{Content: "x"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			u := newChromeTestUI(t)
			at := findPainted(t, screenOf(u).Render(), "Queued")
			u.Update(tea.BlurMsg{})
			screenOf(u)
			u.Update(typed)
			screenOf(u)
			clickAt(u, at)
			require.True(t, u.pillsExpanded, "a click after typing acts")
		})
	}
}
