package model

import (
	"fmt"
	"image"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/completions"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

// openCompletions opens the completion popup on file paths.
func openCompletions(u *UI, paths ...string) {
	u.completions = completions.New(u.com.Styles.Completions.Normal, u.com.Styles.Completions.Focused, u.com.Styles.Completions.Match)
	files := make([]completions.FileCompletionValue, len(paths))
	for i, path := range paths {
		files[i].Path = path
	}
	u.completions.SetItems(files, nil)
	u.completionsOpen = true
}

func TestCompletionPopupOwnsPointerInput(t *testing.T) {
	t.Parallel()
	u := newFrameTestUI(t)
	paths := make([]string, 20)
	for i := range paths {
		paths[i] = fmt.Sprintf("candidate-%02d.go", i)
	}
	openCompletions(u, paths...)
	u.completionsPositionStart = image.Pt(5, 15)
	u.textarea.SetValue("@")
	u.textarea.MoveToEnd()
	at := findPainted(t, u.View().Content, "candidate-")
	focus, offset := u.focus, u.chat.Offset()
	u.Update(common.CoalescedWheelMsg{Mouse: tea.Mouse{X: at.X, Y: at.Y}, DeltaY: -6})
	require.Equal(t, "@", u.textarea.Value(), "wheel never inserts a completion")
	require.Equal(t, offset, u.chat.Offset(), "popup wheel must not reach the conversation")

	// A modal blocks the popup even where their screen rectangles overlap.
	u.View()
	u.dialog.OpenDialog(stubDialog{})
	u.Update(tea.MouseClickMsg{X: at.X, Y: at.Y, Button: tea.MouseLeft})
	require.Equal(t, "@", u.textarea.Value())
	u.dialog.CloseFrontDialog()

	frame := ansi.Strip(u.View().Content)
	at = findPainted(t, frame, "candidate-")
	line := strings.Split(frame, "\n")[at.Y]
	path := strings.Fields(ansi.Cut(line, at.X, ansi.StringWidth(line)))[0]
	u.Update(tea.MouseClickMsg{X: at.X, Y: at.Y, Button: tea.MouseLeft})
	require.Equal(t, path+" ", u.textarea.Value())
	require.Equal(t, 1, strings.Count(ansi.Strip(u.View().Content), "candidate-"), "accepting closes the popup")
	u.Update(tea.MouseMotionMsg{X: at.X + 4, Y: at.Y, Button: tea.MouseLeft})
	require.False(t, u.chat.HasHighlight(), "popup acceptance must not start text selection behind it")
	require.Equal(t, focus, u.focus)
}

// Hover takes over from the keyboard only when the pointer moves on screen,
// so a popup that moves beneath a still pointer is hovered again.
func TestCompletionHoverPaintsWithoutSelecting(t *testing.T) {
	t.Parallel()
	u := newFrameTestUI(t)
	u.focus = uiFocusEditor
	openCompletions(u, "alpha", "beta", "gamma")
	u.textarea.SetValue("@")
	u.textarea.MoveToEnd()
	u.completionsPositionStart = image.Pt(10, 20)
	idle := u.View().Content
	gamma := findPainted(t, idle, "gamma")
	u.Update(tea.MouseMotionMsg{X: gamma.X, Y: gamma.Y})
	require.NotEqual(t, idle, u.View().Content, "hover paints the row under the pointer")
	u.Update(tea.MouseMotionMsg{X: gamma.X + 1, Y: gamma.Y, Button: tea.MouseLeft})
	require.Equal(t, idle, u.View().Content, "a held button hides the hover")
	u.Update(tea.MouseMotionMsg{X: gamma.X, Y: gamma.Y})
	u.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	require.Equal(t, "alpha ", u.textarea.Value(), "Enter acts on the keyboard choice, not the hover")
}

func TestInlineEditorSuspendsCompletionPopup(t *testing.T) {
	t.Parallel()
	u := newFrameTestUI(t)
	openCompletions(u, "hidden-completion")
	u.textarea.SetValue("@unfinished")
	at := findPainted(t, u.View().Content, "hidden-completion")
	u.activeInline = dialog.NewPlanHandoffInline(u.com)
	u.Update(tea.MouseClickMsg{X: at.X, Y: at.Y, Button: tea.MouseLeft})
	require.NotContains(t, ansi.Strip(u.View().Content), "hidden-completion")
	require.Equal(t, "@unfinished", u.textarea.Value(), "an inline editor takes pointer ownership immediately")
}
