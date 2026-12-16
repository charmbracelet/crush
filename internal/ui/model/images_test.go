package model

import (
	"bytes"
	"image"
	"image/png"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/attachments"
	"github.com/stretchr/testify/require"
)

func TestCutOut(t *testing.T) {
	t.Parallel()

	img := tea.Image{X: 0, Y: 0, Width: 10, Height: 10}
	clips := func(imgs []tea.Image) []image.Rectangle {
		var rects []image.Rectangle
		for _, img := range imgs {
			require.NotNil(t, img.Clip)
			rects = append(rects, *img.Clip)
		}
		return rects
	}

	t.Run("leaves images away from the hole alone", func(t *testing.T) {
		t.Parallel()
		out := cutOut([]tea.Image{img}, image.Rect(20, 20, 30, 30))
		require.Equal(t, []tea.Image{img}, out)
	})

	t.Run("splits around a hole in the middle", func(t *testing.T) {
		t.Parallel()
		out := cutOut([]tea.Image{img}, image.Rect(3, 4, 6, 7))
		require.Equal(t, []image.Rectangle{
			image.Rect(0, 0, 10, 4),
			image.Rect(0, 7, 10, 10),
			image.Rect(0, 4, 3, 7),
			image.Rect(6, 4, 10, 7),
		}, clips(out))
	})

	t.Run("keeps the part above a popup at the bottom", func(t *testing.T) {
		t.Parallel()
		clipped := img
		clip := image.Rect(0, 0, 10, 8)
		clipped.Clip = &clip
		out := cutOut([]tea.Image{clipped}, image.Rect(0, 5, 40, 20))
		require.Equal(t, []image.Rectangle{image.Rect(0, 0, 10, 5)}, clips(out))
	})

	t.Run("hides images under the hole", func(t *testing.T) {
		t.Parallel()
		require.Empty(t, cutOut([]tea.Image{img}, image.Rect(-1, -1, 11, 11)))
	})
}

func TestImageAttachmentsShowNoPreview(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, image.NewNRGBA(image.Rect(0, 0, 100, 100))))

	m := newTestUI()
	m.imagesEnabled = true
	m.attachments = attachments.New(attachments.NewRenderer(m.com.Styles.Attachments), attachments.Keymap{})
	m.updateLayoutAndSize()
	editorHeight := m.layout.editor.Dy()

	m.changeAttachments(func() bool {
		return m.attachments.Update(message.Attachment{FileName: "cat.png", MimeType: "image/png", Content: buf.Bytes()})
	})

	require.Equal(t, editorHeight, m.layout.editor.Dy())
	require.Equal(t, m.layout.editor.Min.Y+1, m.textareaArea().Min.Y)
	require.Empty(t, m.viewImages())
}
