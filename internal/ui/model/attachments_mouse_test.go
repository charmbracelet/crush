package model

import (
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/question"
	"github.com/charmbracelet/crush/internal/ui/attachments"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/stretchr/testify/require"
)

type attachmentClickWorkspace struct {
	historyWorkspace
}

func (attachmentClickWorkspace) AgentIsReady() bool { return false }

func newAttachmentClickTestUI(t *testing.T) (*UI, int) {
	t.Helper()

	u := newTestUI()
	u.com.Workspace = attachmentClickWorkspace{}
	u.dialog = dialog.NewOverlay()
	sty := u.com.Styles.Attachments
	renderer := attachments.NewRenderer(sty)
	u.attachments = attachments.New(renderer, attachments.Keymap{})
	u.updateLayoutAndSize()
	require.True(t, u.attachments.Update(message.Attachment{FileName: "test.txt"}))
	_ = u.attachments.Render(u.layout.editor.Dx())

	for x := range u.layout.editor.Dx() {
		if i, onRemove := renderer.HitTest(x); i == 0 && onRemove {
			return u, x
		}
	}
	t.Fatal("remove button was not rendered")
	return nil, 0
}

func TestAttachmentClickIgnoredWhileInlineEditorIsActive(t *testing.T) {
	t.Parallel()

	u, removeX := newAttachmentClickTestUI(t)
	u.openBatchFormDialog(question.Request{
		Questions: []question.Question{{
			ID:   "question",
			Type: question.TypeFreeText,
			Text: "Question?",
		}},
	})

	clickAttachments(u, tea.Mouse{
		X:      u.layout.editor.Min.X + removeX,
		Y:      u.layout.editor.Min.Y,
		Button: uv.MouseLeft,
	})

	require.Len(t, u.attachments.List(), 1)
}

func TestAttachmentClickRequiresLeftMouseButton(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		button    tea.MouseButton
		remaining int
	}{
		{name: "left", button: uv.MouseLeft, remaining: 0},
		{name: "middle", button: uv.MouseMiddle, remaining: 1},
		{name: "right", button: uv.MouseRight, remaining: 1},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			u, removeX := newAttachmentClickTestUI(t)
			clickAttachments(u, tea.Mouse{
				X:      u.layout.editor.Min.X + removeX,
				Y:      u.layout.editor.Min.Y,
				Button: tt.button,
			})

			require.Len(t, u.attachments.List(), tt.remaining)
		})
	}
}

// TestClickAfterActivationIsIgnoredBriefly checks the double-click guard: the
// second click of a double-click on a remove button lands on the next chip,
// which slid under the pointer, and must not remove it too.
func TestClickAfterActivationIsIgnoredBriefly(t *testing.T) {
	t.Parallel()

	u, removeX := newAttachmentClickTestUI(t)
	require.True(t, u.attachments.Update(message.Attachment{FileName: "next.txt"}))
	_ = u.attachments.Render(u.layout.editor.Dx())
	click := tea.Mouse{
		X:      u.layout.editor.Min.X + removeX,
		Y:      u.layout.editor.Min.Y,
		Button: uv.MouseLeft,
	}

	_, _ = u.Update(tea.MouseClickMsg(click))
	_, _ = u.Update(tea.MouseReleaseMsg{X: click.X, Y: click.Y + 1, Button: uv.MouseLeft})
	require.Len(t, u.attachments.List(), 2, "letting go off the chip removes nothing")

	clickAttachments(u, click)
	_ = u.attachments.Render(u.layout.editor.Dx())
	clickAttachments(u, click)
	require.Len(t, u.attachments.List(), 1, "a double-click removes only the chip it started on")

	u.lastActivation.at = time.Now().Add(-doubleClickThreshold)
	_ = u.attachments.Render(u.layout.editor.Dx())
	clickAttachments(u, click)
	require.Empty(t, u.attachments.List())
}

// clickAttachments presses and releases at mouse.
func clickAttachments(u *UI, mouse tea.Mouse) tea.Cmd {
	_, _ = u.Update(tea.MouseClickMsg(mouse))
	_, cmd := u.Update(tea.MouseReleaseMsg(mouse))
	return cmd
}
