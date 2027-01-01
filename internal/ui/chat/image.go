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
// as the image a view tool read. An item keeps room for its picture at all
// times, but holds the decoded pixels, which take megabytes, only between
// DecodeImage and ReleaseImage.
type ImageShower interface {
	list.ImageItem
	SetShowImages(show bool)
	// HasImage reports whether the item has a picture to show, decoded or
	// not.
	HasImage() bool
	// DecodeImage returns a command that decodes the picture of the result
	// off the render path, or nil when there is nothing new to decode.
	DecodeImage() tea.Cmd
	// SetImage shows img, decoded from data, if the item still waits for
	// it. A nil img means data could not be decoded.
	SetImage(data string, img image.Image)
	// ReleaseImage drops the decoded picture. DecodeImage brings it back.
	ReleaseImage()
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
	// data is the encoded picture the rest was read from.
	data string
	// bounds is the size of the decoded picture, read from its header, so
	// the box is known without decoding. Empty when data can't be shown.
	bounds image.Rectangle
	// decoding is set while a command decodes data.
	decoding bool
	// img is nil unless the picture is decoded.
	img image.Image
	// cols and rows are the box size of the last render, zero when the
	// last render had no room for the picture.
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

// picture returns the picture of the result, reading its size the first
// time, or nil when there is none to show.
func (t *baseToolMessageItem) picture() *toolImage {
	data := t.imageData()
	if data == "" {
		return nil
	}
	if t.image.data != data {
		t.image = toolImage{
			data:   data,
			bounds: fimage.PreviewBounds(base64.NewDecoder(base64.StdEncoding, strings.NewReader(data))),
		}
	}
	if t.image.bounds.Empty() {
		return nil
	}
	return &t.image
}

// HasImage implements [ImageShower].
func (t *baseToolMessageItem) HasImage() bool { return t.picture() != nil }

// DecodeImage implements [ImageShower].
func (t *baseToolMessageItem) DecodeImage() tea.Cmd {
	pic := t.picture()
	if pic == nil || pic.decoding || pic.img != nil {
		return nil
	}
	pic.decoding = true
	id, data := t.ID(), pic.data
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
	if !t.image.decoding || t.image.data != data {
		return
	}
	t.image.decoding = false
	t.image.img = img
	if img == nil {
		// Only the header was readable: give the room back.
		t.image.bounds = image.Rectangle{}
		t.clearCache()
	}
	t.Bump()
}

// ReleaseImage implements [ImageShower]. The item keeps its height, so
// nothing is rendered again.
func (t *baseToolMessageItem) ReleaseImage() {
	t.image.decoding = false
	t.image.img = nil
}

// appendImageRows reserves rows below content for the result's picture and
// records its box. The rows hold spaces rather than nothing so the list,
// which trims trailing newlines, keeps them.
func (t *baseToolMessageItem) appendImageRows(content string, width int) string {
	t.image.cols, t.image.rows = 0, 0
	pic := t.picture()
	if pic == nil {
		return content
	}
	pad := t.sty.Tool.Body.GetPaddingLeft()
	cols, rows := fimage.PreviewSize(pic.bounds, cappedMessageWidth(width)-pad, maxToolImageRows)
	if rows == 0 {
		return content
	}
	pic.cols, pic.rows = cols, rows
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
