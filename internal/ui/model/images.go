package model

import (
	"image"
	"maps"

	tea "charm.land/bubbletea/v2"
	fimage "github.com/charmbracelet/crush/internal/ui/image"
)

// attachmentPreviewRows is how tall the previews of pictures attached to
// the prompt are, in rows.
const attachmentPreviewRows = 5

// attachmentPreviewsMsg carries pictures decoded for attachment previews,
// keyed by the first byte of the attachment's content. A nil picture marks
// content that is not a picture Crush can read.
type attachmentPreviewsMsg map[*byte]image.Image

// previewKey identifies attachment content by its first byte, which stays
// put for as long as the attachment exists.
func previewKey(content []byte) *byte {
	if len(content) == 0 {
		return nil
	}
	return &content[0]
}

// decodeAttachmentPreviews decodes, off the UI goroutine, the pictures
// attached to the prompt that have no preview yet.
func (m *UI) decodeAttachmentPreviews() tea.Cmd {
	if !m.imagesEnabled {
		return nil
	}
	var pending [][]byte
	for _, att := range m.attachments.List() {
		key := previewKey(att.Content)
		if !att.IsImage() || key == nil {
			continue
		}
		if _, ok := m.attachmentPreviews[key]; ok {
			continue
		}
		if m.attachmentPreviews == nil {
			m.attachmentPreviews = make(map[*byte]image.Image)
		}
		// Mark it so a second attachment arriving before this decode
		// finishes doesn't decode it again.
		m.attachmentPreviews[key] = nil
		pending = append(pending, att.Content)
	}
	if len(pending) == 0 {
		return nil
	}
	return func() tea.Msg {
		previews := make(attachmentPreviewsMsg, len(pending))
		for _, data := range pending {
			previews[previewKey(data)] = fimage.Preview(data)
		}
		return previews
	}
}

// handleAttachmentPreviews stores decoded previews and makes room for them.
func (m *UI) handleAttachmentPreviews(msg attachmentPreviewsMsg) {
	m.changeAttachments(func() bool {
		maps.Copy(m.attachmentPreviews, msg)
		return true
	})
	m.invalidateFrames()
}

// pruneAttachmentPreviews drops the previews of removed attachments.
func (m *UI) pruneAttachmentPreviews() {
	if len(m.attachmentPreviews) == 0 {
		return
	}
	live := make(map[*byte]bool, len(m.attachments.List()))
	for _, att := range m.attachments.List() {
		live[previewKey(att.Content)] = true
	}
	maps.DeleteFunc(m.attachmentPreviews, func(key *byte, _ image.Image) bool {
		return !live[key]
	})
}

// attachmentPictures returns the decoded previews of the attachments, in
// attachment order.
func (m *UI) attachmentPictures() []image.Image {
	if m.activeInline != nil || len(m.attachmentPreviews) == 0 || !m.imagesEnabled {
		return nil
	}
	var pics []image.Image
	for _, att := range m.attachments.List() {
		if img := m.attachmentPreviews[previewKey(att.Content)]; img != nil {
			pics = append(pics, img)
		}
	}
	return pics
}

// attachmentPreviewHeight is the number of rows the editor reserves above
// the attachment chips for previews.
func (m *UI) attachmentPreviewHeight() int {
	if len(m.attachmentPictures()) == 0 {
		return 0
	}
	return attachmentPreviewRows
}

// editorTopRows is the number of rows renderEditorView draws above the
// textarea: the previews, if any, and the attachments row, which is
// always reserved.
func (m *UI) editorTopRows() int {
	return m.attachmentPreviewHeight() + 1
}

// attachmentImages places the attachment previews side by side at the top
// of the editor, clipped to it.
func (m *UI) attachmentImages() []tea.Image {
	pics := m.attachmentPictures()
	if len(pics) == 0 {
		return nil
	}
	editor := m.layout.editor
	clip := image.Rect(editor.Min.X, editor.Min.Y, editor.Max.X, editor.Min.Y+attachmentPreviewRows)
	imgs := make([]tea.Image, 0, len(pics))
	x := editor.Min.X
	for _, pic := range pics {
		cols, rows := fimage.PreviewSize(pic, editor.Max.X-x, attachmentPreviewRows)
		if cols == 0 {
			break
		}
		imgs = append(imgs, tea.Image{
			Image:  pic,
			X:      x,
			Y:      clip.Max.Y - rows,
			Width:  cols,
			Height: rows,
			Clip:   &clip,
		})
		x += cols + 1
	}
	return imgs
}

// viewImages returns the pictures shown in the current frame: those in the
// visible chat messages and the attachment previews. Pictures are drawn
// over everything else, so they are hidden while a dialog is open and cut
// around the popups drawn over them.
func (m *UI) viewImages() []tea.Image {
	if !m.imagesEnabled || m.dialog.HasDialogs() {
		return nil
	}
	var imgs []tea.Image
	if m.state == uiChat {
		imgs = m.chat.Images(m.layout.main)
	}
	if m.state == uiChat || m.state == uiLanding {
		imgs = append(imgs, m.attachmentImages()...)
	}
	if m.isCompact && m.detailsOpen {
		imgs = cutOut(imgs, m.layout.sessionDetails)
	}
	if rect, ok := m.completionsRect(); ok {
		imgs = cutOut(imgs, rect)
	}
	return imgs
}

// cutOut keeps the images out of hole by splitting each one that overlaps
// it into copies clipped to the parts around the hole: above, below, left,
// and right of it. Bubble Tea sends a picture once for all its copies.
func cutOut(imgs []tea.Image, hole image.Rectangle) []tea.Image {
	if hole.Empty() {
		return imgs
	}
	out := make([]tea.Image, 0, len(imgs))
	for _, img := range imgs {
		visible := image.Rect(img.X, img.Y, img.X+img.Width, img.Y+img.Height)
		if img.Clip != nil {
			visible = visible.Intersect(*img.Clip)
		}
		if !visible.Overlaps(hole) {
			out = append(out, img)
			continue
		}
		middle := image.Rect(visible.Min.X, max(visible.Min.Y, hole.Min.Y), visible.Max.X, min(visible.Max.Y, hole.Max.Y))
		parts := [...]image.Rectangle{
			image.Rect(visible.Min.X, visible.Min.Y, visible.Max.X, hole.Min.Y),
			image.Rect(visible.Min.X, hole.Max.Y, visible.Max.X, visible.Max.Y),
			image.Rect(middle.Min.X, middle.Min.Y, hole.Min.X, middle.Max.Y),
			image.Rect(hole.Max.X, middle.Min.Y, middle.Max.X, middle.Max.Y),
		}
		for _, part := range parts {
			part = part.Intersect(visible)
			if part.Empty() {
				continue
			}
			piece := img
			piece.Clip = &part
			out = append(out, piece)
		}
	}
	return out
}
