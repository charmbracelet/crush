package model

import (
	"image"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/chat"
	"github.com/charmbracelet/crush/internal/ui/dialog"
)

// attachmentImageMsg carries the decoded picture of an attachment to
// preview.
type attachmentImageMsg struct {
	att message.Attachment
	img image.Image
}

// applyShowImages tells an item that can show pictures whether it may.
func (m *Chat) applyShowImages(msg chat.MessageItem) {
	if item, ok := msg.(chat.ImageShower); ok {
		item.SetShowImages(m.showImages)
	}
}

// syncViewport keeps renders and decoded pictures within a screen of the
// viewport and drops those further away, so a chat holds a few of each
// however long it is. The viewport is settled first, as the draw that follows
// cannot start decoding what it scrolls into view.
func (m *Chat) syncViewport() tea.Cmd {
	m.settle()
	var cmds []tea.Cmd
	near := make(map[chat.ImageShower]struct{})
	start, end := m.list.NearbyItemIndices(m.list.Height())
	m.list.ReleaseFar(start, end)
	if !m.showImages {
		return nil
	}
	for i := start; i <= end; i++ {
		item, ok := m.list.ItemAt(i).(chat.ImageShower)
		if !ok || !item.HasImage() {
			continue
		}
		near[item] = struct{}{}
		cmds = append(cmds, item.DecodeImage())
	}
	for item := range m.pictures {
		if _, ok := near[item]; !ok {
			item.ReleaseImage()
		}
	}
	m.pictures = near
	return tea.Batch(cmds...)
}

// viewImages returns the pictures shown in the current frame: the one in an
// attachment preview, or else those in the visible chat messages. Pictures
// are drawn over everything else, so chat pictures are hidden while a
// dialog is open and cut around the popups drawn over them.
func (m *UI) viewImages() []tea.Image {
	if !m.imagesEnabled {
		return nil
	}
	if preview, ok := m.dialog.DialogLast().(*dialog.AttachmentPreview); ok {
		if img, ok := preview.Image(); ok {
			return []tea.Image{img}
		}
		return nil
	}
	if m.dialog.HasDialogs() {
		return nil
	}
	if m.state != uiChat {
		return nil
	}
	imgs := m.chat.Images(m.layout.main)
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
