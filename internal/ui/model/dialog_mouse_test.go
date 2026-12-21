package model

import (
	"image"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/stretchr/testify/require"
)

type dialogMouseActionMsg struct{}

// mouseActionDialog counts the clicks it gets, each of which acts, or only
// highlights a row when highlight is set.
type mouseActionDialog struct {
	highlight bool
	clicks    int
}

func (*mouseActionDialog) ID() string {
	return "mouse-action"
}

func (d *mouseActionDialog) HandleMsg(msg tea.Msg) dialog.Action {
	if _, ok := msg.(tea.MouseClickMsg); !ok {
		return nil
	}
	d.clicks++
	cmd := func() tea.Msg { return dialogMouseActionMsg{} }
	if d.highlight {
		return dialog.ActionHighlight{Cmd: cmd}
	}
	return dialog.ActionCmd{Cmd: cmd}
}

func (*mouseActionDialog) Draw(uv.Screen, uv.Rectangle) *tea.Cursor {
	return nil
}

func TestMouseClickExecutesDialogActionCommand(t *testing.T) {
	t.Parallel()

	m := newTestUI()
	m.dialog = dialog.NewOverlay()
	m.dialog.OpenDialog(new(mouseActionDialog))

	_, cmd := m.Update(tea.MouseClickMsg(tea.Mouse{Button: tea.MouseLeft}))
	require.NotNil(t, cmd)
	require.IsType(t, dialogMouseActionMsg{}, cmd())
}

// A click that only highlights a row runs its command and leaves the second
// click of a double click to the dialog, which opens the row on it.
func TestMouseHighlightLeavesDoubleClickToDialog(t *testing.T) {
	t.Parallel()

	m := newTestUI()
	m.dialog = dialog.NewOverlay()
	d := &mouseActionDialog{highlight: true}
	m.dialog.OpenDialog(d)

	click := tea.MouseClickMsg(tea.Mouse{X: 3, Y: 4, Button: tea.MouseLeft})
	_, cmd := m.Update(click)
	require.NotNil(t, cmd)
	require.IsType(t, dialogMouseActionMsg{}, cmd())
	m.Update(click)
	require.Equal(t, 2, d.clicks)
}

// The press that closes a dialog owns its gesture: held on the top row, it
// scrolls nothing the dialog covered.
func TestPressClosingDialogOwnsItsGesture(t *testing.T) {
	t.Parallel()
	for name, open := range map[string]func(*UI) dialog.Dialog{
		"picker": func(u *UI) dialog.Dialog { return dialog.NewNotifications(u.com) },
		"mode menu": func(u *UI) dialog.Dialog {
			return dialog.NewModeMenu(u.com, dialog.ModeNormal, dialog.ModeNormal, image.Pt(10, 20), false)
		},
		"attachment preview": func(u *UI) dialog.Dialog {
			att := message.Attachment{FileName: "a.txt", MimeType: "text/plain", Content: []byte("hi")}
			return dialog.NewAttachmentPreview(u.com, att, nil)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			u := newFrameTestUI(t)
			u.View()
			offset := u.chat.list.Offset()
			u.dialog.OpenDialog(open(u))
			u.View()

			at := tea.Mouse{X: u.layout.main.Min.X + 5, Y: 0, Button: tea.MouseLeft}
			u.Update(tea.MouseClickMsg(at))
			require.False(t, u.dialog.HasDialogs(), "a press outside closes the dialog")
			for range 5 {
				u.Update(tea.MouseMotionMsg(at))
			}
			u.Update(tea.MouseReleaseMsg(at))
			require.Equal(t, offset, u.chat.list.Offset(), "the held press scrolls nothing beneath")
		})
	}
}

// The click that focuses the terminal's window arrives right behind the
// focus report, and is not meant for what it lands on.
func TestClickFocusingWindowIsIgnored(t *testing.T) {
	t.Parallel()
	u := newFrameTestUI(t)
	u.dialog.OpenDialog(dialog.NewNotifications(u.com))
	outside := tea.MouseClickMsg{X: 1, Y: 1, Button: tea.MouseLeft}
	for _, msg := range []tea.Msg{tea.BlurMsg{}, outside, tea.FocusMsg{}, outside} {
		u.Update(msg)
		u.View()
	}
	require.True(t, u.dialog.HasDialogs(), "clicks around a blur close nothing")

	u.Update(focusedDrawMsg{report: u.focusReports})
	u.View()
	u.Update(outside)
	require.False(t, u.dialog.HasDialogs(), "a click once a frame is drawn with focus closes the picker")
	u.Update(tea.MouseReleaseMsg(outside))

	offset := u.chat.list.Offset()
	u.Update(tea.BlurMsg{})
	top := tea.Mouse{X: u.layout.main.Min.X + 5, Y: 0, Button: tea.MouseLeft}
	u.Update(tea.MouseClickMsg(top))
	for range 5 {
		u.Update(tea.MouseMotionMsg(top))
	}
	require.Equal(t, offset, u.chat.list.Offset(), "nor does a drag from such a click scroll the chat")
	u.Update(tea.MouseReleaseMsg(top))

	u.dialog.OpenDialog(dialog.NewNotifications(u.com))
	u.Update(tea.FocusMsg{})
	stale := focusedDrawMsg{report: u.focusReports}
	u.Update(tea.BlurMsg{})
	u.Update(tea.FocusMsg{})
	u.Update(stale)
	u.Update(tea.MouseClickMsg{X: 2, Y: 1, Button: tea.MouseLeft})
	require.True(t, u.dialog.HasDialogs(), "a frame drawn for an earlier refocus doesn't end the guard")
}

// A resize moves the dialogs from under a pointer that did not move, so
// the row it lit goes out until it moves again.
func TestResizePutsOutDialogHover(t *testing.T) {
	t.Parallel()

	u := newFrameTestUI(t)
	u.dialog.OpenDialog(dialog.NewNotifications(u.com))
	unlit := fullFrame(u)
	at := findPainted(t, unlit, "OSC")
	u.Update(tea.MouseMotionMsg{X: at.X, Y: at.Y})
	require.NotEqual(t, unlit, fullFrame(u), "the row under the pointer is lit")

	u.Update(tea.WindowSizeMsg{Width: u.width, Height: u.height + 2})
	resized := fullFrame(u)
	u.Update(tea.MouseMotionMsg{X: 0, Y: 0})
	require.Equal(t, fullFrame(u), resized, "nothing is lit after the resize")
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
			u := newFrameTestUI(t)
			u.dialog.OpenDialog(dialog.NewNotifications(u.com))
			u.Update(tea.BlurMsg{})
			u.Update(typed)
			u.View()
			u.Update(tea.MouseClickMsg{X: 1, Y: 1, Button: tea.MouseLeft})
			require.False(t, u.dialog.HasDialogs(), "a click after typing closes the picker")
		})
	}
}

var _ dialog.Dialog = (*mouseActionDialog)(nil)
