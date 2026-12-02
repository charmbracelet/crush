package model

import (
	"testing"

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
	innerWidth := max(0, u.layout.editor.Dx()-composerFrameWidth-2*u.composerBodyPadding())
	_ = u.attachments.Render(innerWidth)

	for x := range innerWidth {
		if renderer.HitTestRemove(u.attachments.List(), x) == 0 {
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

	_, _ = u.Update(tea.MouseClickMsg(tea.Mouse{
		X:      u.layout.editor.Min.X + composerFrameWidth + u.composerBodyPadding() + removeX,
		Y:      u.layout.editor.Min.Y + 1,
		Button: uv.MouseLeft,
	}))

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
			_, _ = u.Update(tea.MouseClickMsg(tea.Mouse{
				X:      u.layout.editor.Min.X + composerFrameWidth + u.composerBodyPadding() + removeX,
				Y:      u.layout.editor.Min.Y + 1,
				Button: tt.button,
			}))

			require.Len(t, u.attachments.List(), tt.remaining)
		})
	}
}
