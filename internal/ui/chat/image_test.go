package chat

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/png"
	"strings"
	"testing"

	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

func newImageViewItem(t *testing.T, show bool) ToolMessageItem {
	t.Helper()
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, image.NewNRGBA(image.Rect(0, 0, 200, 200))))

	sty := styles.CharmtonePantera()
	item := NewToolMessageItem(&sty, "m1",
		message.ToolCall{ID: "c1", Name: "view", Input: `{"file_path":"/tmp/cat.png"}`, Finished: true},
		&message.ToolResult{
			ToolCallID: "c1",
			Data:       base64.StdEncoding.EncodeToString(buf.Bytes()),
			MIMEType:   "image/png",
		}, false, "/tmp",
	)
	shower := item.(ImageShower)
	shower.SetShowImages(show)
	if cmd := shower.DecodeImage(); cmd != nil {
		msg := cmd().(ImageDecodedMsg)
		require.Equal(t, "c1", msg.ID)
		shower.SetImage(msg.Data, msg.Img)
	}
	require.Nil(t, shower.DecodeImage(), "a picture is decoded once")
	return item
}

func TestToolImageWaitsForDecode(t *testing.T) {
	t.Parallel()

	decoded := newImageViewItem(t, true).Render(120)
	item := newImageViewItem(t, false)
	shower := item.(ImageShower)
	shower.SetShowImages(true)
	cmd := shower.DecodeImage()
	require.NotNil(t, cmd)

	// Rendering before the picture arrives leaves no room for it.
	require.Less(t, strings.Count(item.Render(120), "\n"), strings.Count(decoded, "\n"))
	require.Empty(t, shower.Images(120))

	msg := cmd().(ImageDecodedMsg)
	shower.SetImage(msg.Data, msg.Img)
	require.Equal(t, decoded, item.Render(120))
	require.Len(t, shower.Images(120), 1)
}

func TestToolImageShown(t *testing.T) {
	t.Parallel()

	item := newImageViewItem(t, true)
	out := item.Render(120)
	height := strings.Count(out, "\n") + 1

	imgs := item.(ImageShower).Images(120)
	require.Len(t, imgs, 1)
	img := imgs[0]
	require.NotNil(t, img.Image)
	// A 200×200 picture is 20×10 cells with the default cell size.
	require.Equal(t, 20, img.Width)
	require.Equal(t, 10, img.Height)
	// The picture covers the last rows, which are left blank for it.
	require.Equal(t, height-img.Height, img.Y)
	lines := strings.Split(out, "\n")
	for _, line := range lines[img.Y:] {
		require.Empty(t, strings.TrimSpace(ansi.Strip(ansi.Cut(line, img.X, 120))))
	}
	require.Contains(t, ansi.Strip(out), "Loaded Image")
}

func TestToolImageHidden(t *testing.T) {
	t.Parallel()

	shown := newImageViewItem(t, true).Render(120)
	item := newImageViewItem(t, false)
	out := item.Render(120)

	require.Empty(t, item.(ImageShower).Images(120))
	require.Contains(t, ansi.Strip(out), "Loaded Image")
	require.Less(t, strings.Count(out, "\n"), strings.Count(shown, "\n"))
}
