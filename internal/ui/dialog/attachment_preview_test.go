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
	// The border, the title, then a blank row above the picture, and a
	// blank cell between it and each side.
	require.Equal(t, p.bounds.Min.Y+3, pic.Min.Y, "a blank row sits between the title and the picture")
	require.Equal(t, p.bounds.Min.X+2, pic.Min.X, "a blank cell sits left of the picture")
	require.Equal(t, p.bounds.Max.X-2, pic.Max.X, "a blank cell sits right of the picture")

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

	p.HandleMsg(wheelAt(0, 0, 0, 3))
	require.Zero(t, p.viewport.YOffset(), "the wheel off the dialog scrolls nothing")
	at := paintedTextPoint(t, scr, "line 0")
	p.HandleMsg(wheelAt(at.X, at.Y, 0, 12))
	require.Equal(t, 12, p.viewport.YOffset(), "over the text it scrolls as far as it turned")

	for range 20 {
		require.Nil(t, p.HandleMsg(tea.KeyPressMsg{Code: tea.KeyPgDown}))
	}
	scr = drawScreen(p, area)
	require.Contains(t, screenText(scr), "line 199")

	// The scrollbar drags the text back to the top.
	bar := p.bar.area
	require.Equal(t, styles.ScrollbarThumb, scr.CellAt(bar.Min.X, bar.Max.Y-1).Content, "the bar is drawn where the pointer grabs it")
	require.True(t, p.Hover(bar.Min.X, bar.Max.Y-1), "the bar lights up under the pointer")
	require.Nil(t, p.HandleMsg(click(bar.Min.X, bar.Max.Y-1, tea.MouseLeft)))
	require.Nil(t, p.HandleMsg(tea.MouseMotionMsg{X: bar.Min.X, Y: bar.Min.Y, Button: tea.MouseLeft}))
	require.Nil(t, p.HandleMsg(tea.MouseReleaseMsg{X: bar.Min.X + 5, Y: bar.Min.Y, Button: tea.MouseLeft}))
	require.True(t, p.viewport.AtTop(), "dragging the thumb to the top scrolls to the top")
	require.Contains(t, screenText(drawScreen(p, area)), "line 0")
}

func TestAttachmentPreviewWrapsText(t *testing.T) {
	t.Parallel()

	long := strings.TrimSpace(strings.Repeat("word ", 60))
	p := newTestPreview(message.Attachment{FileName: "notes.txt", MimeType: "text/plain", Content: []byte("short\n" + long)}, true)
	scr := drawScreen(p, image.Rect(0, 0, 200, 40))

	var rows []string
	lines := strings.Split(screenText(scr), "\n")
	for i, line := range lines {
		if strings.Contains(line, "short") {
			require.Contains(t, lines[i-2], "notes.txt", "a blank row sits between the title and the text")
			require.Empty(t, strings.Trim(lines[i-1], " │"))
		}
		if strings.Contains(line, "word") || strings.Contains(line, "short") {
			rows = append(rows, line)
		}
	}
	require.Len(t, rows, 4, "the long line wraps onto three rows")
	for _, row := range rows {
		text := strings.Trim(row, " ")
		text = strings.TrimSuffix(strings.TrimPrefix(text, "│"), "│")
		require.True(t, strings.HasPrefix(text, " "), "a blank cell sits left of the text: %q", row)
		require.True(t, strings.HasSuffix(text, " "), "a blank cell sits right of the text: %q", row)
		require.LessOrEqual(t, len(strings.TrimSpace(text)), maxPreviewCols)
	}
	require.Equal(t, maxPreviewCols+2*previewGap+2, p.bounds.Dx(), "the dialog fits 120 columns and the gaps")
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
