package chat

import (
	"encoding/base64"
	"image"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	fimage "github.com/charmbracelet/crush/internal/ui/image"
	"github.com/charmbracelet/crush/internal/ui/list"
)

// maxToolImageRows is the tallest a picture under a tool call may be, in
// rows.
const maxToolImageRows = 12

// ImageShower is implemented by message items that can show pictures, such
// as the image a view tool read.
type ImageShower interface {
	list.ImageItem
	SetShowImages(show bool)
	// DecodeImage returns a command that decodes the picture of the result
	// off the render path, or nil when there is nothing new to decode.
	DecodeImage() tea.Cmd
	// SetImage shows img, decoded from data, if data is still the picture
	// of the result.
	SetImage(data string, img image.Image)
}

var _ ImageShower = (*baseToolMessageItem)(nil)

// ImageDecodedMsg carries a picture decoded by [ImageShower.DecodeImage] to
// the item with the given ID.
type ImageDecodedMsg struct {
	ID   string
	Data string
	Img  image.Image
}

// toolImage is the picture of a tool result and the box it was last
// rendered in.
type toolImage struct {
	// data is the encoded picture img was, or is being, decoded from.
	data string
	img  image.Image
	// cols and rows are the box size of the last render, zero when the
	// last render did not show the picture.
	cols, rows int
}

// SetShowImages sets whether the item shows the picture of its result.
func (t *baseToolMessageItem) SetShowImages(show bool) {
	if t.showImages == show {
		return
	}
	t.showImages = show
	t.clearCache()
	t.Bump()
}

// imageData returns the encoded picture of the result, or "" when there is
// none to show.
func (t *baseToolMessageItem) imageData() string {
	if !t.showImages || t.isCompact || t.result == nil || t.result.IsError ||
		!strings.HasPrefix(t.result.MIMEType, "image/") {
		return ""
	}
	return t.result.Data
}

// DecodeImage implements [ImageShower]. A picture is decoded once per
// result.
func (t *baseToolMessageItem) DecodeImage() tea.Cmd {
	data := t.imageData()
	if data == "" || t.image.data == data {
		return nil
	}
	t.image = toolImage{data: data}
	id := t.ID()
	return func() tea.Msg {
		msg := ImageDecodedMsg{ID: id, Data: data}
		if raw, err := base64.StdEncoding.DecodeString(data); err == nil {
			msg.Img = fimage.Preview(raw)
		}
		return msg
	}
}

// SetImage implements [ImageShower].
func (t *baseToolMessageItem) SetImage(data string, img image.Image) {
	if img == nil || t.image.data != data || t.image.img != nil {
		return
	}
	t.image.img = img
	t.clearCache()
	t.Bump()
}

// resultImage returns the decoded picture of the result, or nil when there
// is none to show or it is still being decoded.
func (t *baseToolMessageItem) resultImage() image.Image {
	if data := t.imageData(); data == "" || t.image.data != data {
		return nil
	}
	return t.image.img
}

// appendImageRows reserves rows below content for the result's picture and
// records its box. The rows hold spaces rather than nothing so the list,
// which trims trailing newlines, keeps them.
func (t *baseToolMessageItem) appendImageRows(content string, width int) string {
	t.image.cols, t.image.rows = 0, 0
	img := t.resultImage()
	if img == nil {
		return content
	}
	pad := t.sty.Tool.Body.GetPaddingLeft()
	cols, rows := fimage.PreviewSize(img, cappedMessageWidth(width)-pad, maxToolImageRows)
	if rows == 0 {
		return content
	}
	t.image.cols, t.image.rows = cols, rows
	blank := "\n" + strings.Repeat(" ", pad+cols)
	return content + "\n" + strings.Repeat(blank, rows)
}

// Images implements [list.ImageItem].
func (t *baseToolMessageItem) Images(width int) []tea.Image {
	if t.image.img == nil || t.image.rows == 0 {
		return nil
	}
	_, height, ok := t.getCachedRender(t.itemWidth(width))
	if !ok {
		return nil
	}
	return []tea.Image{{
		Image:  t.image.img,
		X:      lipgloss.Width(t.prefix()) + t.sty.Tool.Body.GetPaddingLeft(),
		Y:      height - t.image.rows,
		Width:  t.image.cols,
		Height: t.image.rows,
	}}
}
