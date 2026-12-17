package dialog

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/common"
	fimage "github.com/charmbracelet/crush/internal/ui/image"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/stretchr/testify/require"
)

func newTestPreview(att message.Attachment, showImages bool) *AttachmentPreview {
	sty := styles.CharmtonePantera()
	var img image.Image
	if showImages {
		img = fimage.Preview(att.Content)
	}
	return NewAttachmentPreview(&common.Common{Styles: &sty}, att, img)
}

func TestAttachmentPreviewShowsPictureInsideDialog(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, image.NewNRGBA(image.Rect(0, 0, 400, 200))))
	p := newTestPreview(message.Attachment{FileName: "cat.png", MimeType: "image/png", Content: buf.Bytes()}, true)

	area := image.Rect(0, 0, 120, 40)
	_ = drawScreen(p, area)
	img, ok := p.Image()
	require.True(t, ok)
	pic := image.Rect(img.X, img.Y, img.X+img.Width, img.Y+img.Height)
	require.False(t, pic.Empty())
	require.True(t, pic.In(p.bounds), "picture %v must sit inside the dialog %v", pic, p.bounds)
	require.Greater(t, pic.Min.Y, p.bounds.Min.Y, "picture must sit below the title")

	t.Run("not when pictures are off", func(t *testing.T) {
		t.Parallel()
		p := newTestPreview(message.Attachment{FileName: "cat.png", MimeType: "image/png", Content: buf.Bytes()}, false)
		scr := drawScreen(p, area)
		_, ok := p.Image()
		require.False(t, ok)
		require.Contains(t, screenText(scr), "No preview for this file.")
	})
}

func TestAttachmentPreviewScrollsText(t *testing.T) {
	t.Parallel()

	var lines []string
	for i := range 200 {
		lines = append(lines, fmt.Sprintf("line %d", i))
	}
	p := newTestPreview(message.Attachment{FileName: "notes.txt", MimeType: "text/plain", Content: []byte(strings.Join(lines, "\n"))}, true)

	area := image.Rect(0, 0, 80, 30)
	scr := drawScreen(p, area)
	require.Contains(t, screenText(scr), "line 0")
	require.NotContains(t, screenText(scr), "line 199")

	for range 20 {
		require.Nil(t, p.HandleMsg(tea.KeyPressMsg{Code: tea.KeyPgDown}))
	}
	scr = drawScreen(p, area)
	require.Contains(t, screenText(scr), "line 199")
}

func TestAttachmentPreviewBinaryFile(t *testing.T) {
	t.Parallel()

	p := newTestPreview(message.Attachment{FileName: "a.bin", MimeType: "application/octet-stream", Content: []byte{0, 1, 2}}, true)
	scr := drawScreen(p, image.Rect(0, 0, 80, 30))
	require.Contains(t, screenText(scr), "No preview for this file.")
}

func TestAttachmentPreviewClickOutsideCloses(t *testing.T) {
	t.Parallel()

	p := newTestPreview(message.Attachment{FileName: "a.txt", MimeType: "text/plain", Content: []byte("hi")}, true)
	_ = drawScreen(p, image.Rect(0, 0, 80, 30))

	inside := p.bounds.Min
	require.Nil(t, p.HandleMsg(tea.MouseClickMsg(tea.Mouse{X: inside.X, Y: inside.Y, Button: tea.MouseLeft})))
	require.IsType(t, ActionClose{}, p.HandleMsg(tea.MouseClickMsg(tea.Mouse{X: 0, Y: 0, Button: tea.MouseLeft})))
	require.IsType(t, ActionClose{}, p.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEscape}))
}
