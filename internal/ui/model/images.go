package model

import (
	"image"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/dialog"
)

// attachmentImageMsg carries the decoded picture of an attachment to
// preview.
type attachmentImageMsg struct {
	att message.Attachment
	img image.Image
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
	for _, p := range m.pluginScreen.panels {
		if p.Region == lua.RegionOverlay {
			imgs = cutOut(imgs, p.visible)
		}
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
