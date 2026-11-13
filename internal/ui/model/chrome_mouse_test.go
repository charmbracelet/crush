package model

import (
	"image"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/question"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

// newChromeTestUI returns a chat with a pending to-do and two queued
// prompts, so the pills are painted.
func newChromeTestUI(t *testing.T) *UI {
	t.Helper()
	u := newFrameTestUI(t)
	u.com.Config().Options = &config.Options{}
	u.session = &session.Session{ID: "chrome", Todos: []session.Todo{{Content: "painted task", Status: session.TodoStatusPending}}}
	u.header = newHeader(u.com)
	u.promptQueue.SetFetched([]string{"queued alpha", "queued beta"})
	u.updateLayoutAndSize()
	return u
}

func TestChromePillsPaintAndActions(t *testing.T) {
	t.Parallel()
	u := newChromeTestUI(t)
	u.textarea.SetValue("unfinished draft")
	focus := u.focus
	idle := screenOf(u)
	queue := findPainted(t, idle.Render(), "Queued")
	box := image.Pt(queue.X, queue.Y-1)

	u.Update(tea.MouseMotionMsg{X: queue.X, Y: queue.Y, Button: tea.MouseLeft})
	require.Equal(t, idle.CellAt(box.X, box.Y).Style, screenOf(u).CellAt(box.X, box.Y).Style, "a held button does not hover")
	u.Update(tea.MouseMotionMsg{X: queue.X, Y: queue.Y})
	hovered := screenOf(u)
	require.NotEqual(t, idle.CellAt(box.X, box.Y).Style, hovered.CellAt(box.X, box.Y).Style, "hover brightens the pill's box")
	require.Equal(t, ansi.Strip(idle.Render()), ansi.Strip(hovered.Render()), "hover changes no text")
	u.Update(tea.MouseMotionMsg{X: queue.X + 1, Y: queue.Y, Button: tea.MouseLeft})
	require.Equal(t, idle.CellAt(box.X, box.Y).Style, screenOf(u).CellAt(box.X, box.Y).Style, "pressing a button clears the hover")

	frame := func() string { return ansi.Strip(u.View().Content) }
	clickAt(u, findPainted(t, frame(), "Queued"))
	require.Contains(t, frame(), "queued alpha", "clicking a pill opens its section")
	clickAt(u, findPainted(t, frame(), "To-Do"))
	require.Contains(t, frame(), "painted task", "switching sections keeps the panel open")
	require.NotContains(t, frame(), "queued alpha")
	clickAt(u, findPainted(t, frame(), "ctrl+t close"))
	require.NotContains(t, frame(), "painted task")
	require.Contains(t, frame(), "ctrl+t open")
	require.Equal(t, focus, u.focus, "pills never take focus")
	require.Equal(t, "unfinished draft", u.textarea.Value())
}

// Nothing beneath the compact details overlay reacts to the pointer.
func TestCompactDetailsCoverThePointer(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		gesture func(t *testing.T, u *UI, frame string)
	}{
		{"pill clicks", func(t *testing.T, u *UI, frame string) {
			for _, label := range []string{"To-Do", "Queued", "ctrl+t open"} {
				clickAt(u, findPainted(t, frame, label))
			}
		}},
		{"chat selection", func(t *testing.T, u *UI, frame string) {
			at := findPainted(t, frame, "line 199")
			u.Update(tea.MouseClickMsg{X: at.X, Y: at.Y, Button: tea.MouseLeft})
			u.Update(tea.MouseMotionMsg{X: at.X + 4, Y: at.Y, Button: tea.MouseLeft})
			u.Update(tea.MouseReleaseMsg{X: at.X + 4, Y: at.Y, Button: tea.MouseLeft})
		}},
		{"scrollbar hover and click", func(_ *testing.T, u *UI, _ string) {
			x, y := u.layout.main.Max.X-1, u.layout.main.Min.Y
			u.Update(tea.MouseMotionMsg{X: x, Y: y})
			clickAt(u, image.Pt(x, y))
		}},
		{"scrollbar release", func(_ *testing.T, u *UI, _ string) {
			// Some terminals report a release without its button.
			u.Update(tea.MouseReleaseMsg{X: u.layout.main.Max.X - 1, Y: u.layout.main.Min.Y})
		}},
		{"wheel", func(_ *testing.T, u *UI, _ string) {
			u.Update(common.CoalescedWheelMsg{Mouse: tea.Mouse{X: u.layout.main.Min.X + 1, Y: u.layout.main.Min.Y}, DeltaY: -3})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			u := newChromeTestUI(t)
			// A click that reaches the chat would focus it and repaint
			// the help.
			u.focus = uiFocusEditor
			u.chat.scrollbarMode = config.ScrollbarDefault
			u.width, u.height = 100, 18
			u.updateLayoutAndSize()
			closed := u.View().Content
			toggleDetails := tea.KeyPressMsg{Code: 'd', Mod: tea.ModCtrl}
			u.Update(toggleDetails)
			require.Contains(t, ansi.Strip(u.View().Content), "Modified Files", "the overlay must open")
			tc.gesture(t, u, closed)
			u.Update(toggleDetails)
			require.Equal(t, closed, u.View().Content)
		})
	}
}

// TestDetailsHintTakesPointer checks that the compact header's details hint
// underlines on hover and toggles the overlay on click, also while a
// question is open, without taking focus from the form.
func TestDetailsHintTakesPointer(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		question bool
	}{{"chat", false}, {"question", true}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			u := newChromeTestUI(t)
			u.forceCompactMode = true
			u.focus = uiFocusEditor
			if tc.question {
				u.activeInline = dialog.NewQuestionForm(u.com.Styles, question.Request{Questions: []question.Question{{ID: "q", Type: question.TypeFreeText, Text: "Why?"}}})
			}
			u.updateLayoutAndSize()
			idle := screenOf(u)
			hint := findPainted(t, idle.Render(), "ctrl+d open")
			require.Equal(t, uv.UnderlineNone, idle.CellAt(hint.X, hint.Y).Style.Underline)
			u.Update(tea.MouseMotionMsg{X: hint.X, Y: hint.Y})
			require.NotEqual(t, uv.UnderlineNone, screenOf(u).CellAt(hint.X, hint.Y).Style.Underline, "hover underlines the hint")

			clickAt(u, hint)
			frame := ansi.Strip(u.View().Content)
			require.Contains(t, frame, "ctrl+d close")
			require.Equal(t, uiFocusEditor, u.focus)
			if tc.question {
				require.Contains(t, frame, "Why?", "the question stays open")
			}
			clickAt(u, findPainted(t, frame, "ctrl+d close"))
			require.Contains(t, ansi.Strip(u.View().Content), "ctrl+d open")
		})
	}
}
