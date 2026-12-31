package model

import (
	"bytes"
	"image"
	"image/png"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/attachments"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/stretchr/testify/require"
)

func newAttachmentPreviewTestUI(t *testing.T, atts ...message.Attachment) *UI {
	t.Helper()

	u := newFrameTestUI(t)
	u.focus = uiFocusEditor
	u.mouseEnabled = true
	u.imagesEnabled = true
	u.attachments = attachments.New(attachments.NewRenderer(u.com.Styles.Attachments), attachmentsKeymap(u.keyMap))
	u.updateLayoutAndSize()
	for _, att := range atts {
		require.True(t, u.attachments.Update(att))
	}
	_ = u.attachments.Render(u.layout.editor.Dx())
	return u
}

// openPreview delivers the preview request cmd returns, and the decoded
// picture of an image attachment, as the program would.
func openPreview(t *testing.T, u *UI, cmd tea.Cmd) {
	t.Helper()
	require.NotNil(t, cmd)
	msg, ok := cmd().(attachments.PreviewMsg)
	require.True(t, ok)
	_, cmd = u.Update(msg)
	deliverAttachmentImage(u, cmd)
}

// deliverAttachmentImage runs cmd and hands any decoded attachment picture
// it yields back to the UI.
func deliverAttachmentImage(u *UI, cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	switch msg := cmd().(type) {
	case attachmentImageMsg:
		_, _ = u.Update(msg)
	case tea.BatchMsg:
		for _, c := range msg {
			deliverAttachmentImage(u, c)
		}
	}
}

func TestKeyboardOpensAttachmentPreview(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, image.NewNRGBA(image.Rect(0, 0, 200, 100))))
	u := newAttachmentPreviewTestUI(t,
		message.Attachment{FileName: "a.txt", MimeType: "text/plain", Content: []byte("hi")},
		message.Attachment{FileName: "cat.png", MimeType: "image/png", Content: buf.Bytes()},
	)

	_, _ = u.Update(tea.KeyPressMsg{Code: 'a', Mod: tea.ModAlt})
	_, _ = u.Update(tea.KeyPressMsg{Code: tea.KeyRight})
	require.True(t, u.attachments.Focused())
	require.False(t, u.textarea.Focused(), "the cursor leaves the textarea")
	require.Empty(t, u.textarea.Value(), "keys don't reach the textarea")

	_, cmd := u.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	openPreview(t, u, cmd)
	preview, ok := u.dialog.DialogLast().(*dialog.AttachmentPreview)
	require.True(t, ok, "enter opens the preview")

	_ = u.View()
	img, ok := preview.Image()
	require.True(t, ok)
	require.Equal(t, []tea.Image{img}, u.viewImages(), "the preview's picture is shown over the dialog")

	_, _ = u.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	require.False(t, u.dialog.HasDialogs())
	require.True(t, u.attachments.Focused(), "closing the preview goes back to the chips")
	require.False(t, u.textarea.Focused(), "the cursor stays out of the textarea")

	_, _ = u.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	require.False(t, u.attachments.Focused())
	require.True(t, u.textarea.Focused())
}

func TestClickOnAttachmentOpensPreviewAndHoverHighlights(t *testing.T) {
	t.Parallel()

	u := newAttachmentPreviewTestUI(t, message.Attachment{FileName: "a.txt", MimeType: "text/plain", Content: []byte("hi")})
	require.Equal(t, tea.MouseModeAllMotion, u.View().MouseMode, "hover needs every motion")

	y := u.layout.editor.Min.Y
	x := u.layout.editor.Min.X + 1
	before := u.attachments.Render(u.layout.editor.Dx())
	_, _ = u.Update(tea.MouseMotionMsg(tea.Mouse{X: x, Y: y}))
	require.NotEqual(t, before, u.attachments.Render(u.layout.editor.Dx()), "hovering highlights the chip")

	_, cmd := u.Update(tea.MouseClickMsg(tea.Mouse{X: x, Y: y, Button: uv.MouseLeft}))
	openPreview(t, u, cmd)
	require.IsType(t, &dialog.AttachmentPreview{}, u.dialog.DialogLast())
	require.Len(t, u.attachments.List(), 1)
}

func TestHoverDoesNotEdgeScrollChat(t *testing.T) {
	t.Parallel()

	u := newAttachmentPreviewTestUI(t, message.Attachment{FileName: "a.txt"})
	_ = u.View()
	u.chat.ScrollToBottom()
	offset := u.chat.list.Offset()

	_, _ = u.Update(tea.MouseMotionMsg(tea.Mouse{X: 5, Y: 0}))
	require.Equal(t, offset, u.chat.list.Offset())
}
