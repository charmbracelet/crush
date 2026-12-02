package attachments

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/message"
	fimage "github.com/charmbracelet/crush/internal/ui/image"
	"github.com/charmbracelet/x/ansi"
)

const (
	// MaxPreviewImages is the number of thumbnails shown above the composer.
	MaxPreviewImages = 3
	// PreviewThumbCols and PreviewThumbRows size each thumbnail.
	PreviewThumbCols = 12
	PreviewThumbRows = 5
)

// PreviewStatus tracks the decode/transmit state of one preview image.
type PreviewStatus uint8

const (
	PreviewIdle PreviewStatus = iota
	PreviewDecoding
	PreviewTransmitting
	PreviewReady
	PreviewFailed
)

// PreviewImage pairs a stable media ID with its attachment.
type PreviewImage struct {
	ID         string
	Attachment message.Attachment
}

// PreviewOptions describes how thumbnails can be rendered.
type PreviewOptions struct {
	Encoding  fimage.Encoding
	CellSize  fimage.CellSize
	Tmux      bool
	Supported bool
}

// Preview remembers per-image preview status across frames.
type Preview struct {
	status map[string]PreviewStatus
}

// NewPreview creates an empty preview tracker.
func NewPreview() *Preview {
	return &Preview{status: map[string]PreviewStatus{}}
}

// MediaID returns a stable identifier for an attachment's content, falling
// back to its path when there is no inline data.
func MediaID(a message.Attachment) string {
	if len(a.Content) > 0 {
		sum := sha256.Sum256(a.Content)
		return hex.EncodeToString(sum[:8])
	}
	return a.FilePath
}

// Images returns up to MaxPreviewImages image attachments.
func (p *Preview) Images(list []message.Attachment) []PreviewImage {
	images := make([]PreviewImage, 0, MaxPreviewImages)
	for _, att := range list {
		if !att.IsImage() {
			continue
		}
		images = append(images, PreviewImage{ID: MediaID(att), Attachment: att})
		if len(images) == MaxPreviewImages {
			break
		}
	}
	return images
}

// Total returns the number of image attachments in list.
func (p *Preview) Total(list []message.Attachment) int {
	var n int
	for _, att := range list {
		if att.IsImage() {
			n++
		}
	}
	return n
}

// Height returns the rows the preview strip occupies.
func (p *Preview) Height(list []message.Attachment) int {
	if p.Total(list) == 0 {
		return 0
	}
	return PreviewThumbRows
}

// Status reports the last known status for an image.
func (p *Preview) Status(id string) PreviewStatus { return p.status[id] }

// SetStatus records an image's status.
func (p *Preview) SetStatus(id string, status PreviewStatus) { p.status[id] = status }

// Reset clears all tracked statuses.
func (p *Preview) Reset() { clear(p.status) }

// Prune drops statuses for images no longer attached.
func (p *Preview) Prune(list []message.Attachment) {
	if len(p.status) == 0 {
		return
	}
	keep := make(map[string]struct{}, len(list))
	for _, att := range list {
		if att.IsImage() {
			keep[MediaID(att)] = struct{}{}
		}
	}
	for id := range p.status {
		if _, ok := keep[id]; !ok {
			delete(p.status, id)
		}
	}
}

// RenderPreview renders up to MaxPreviewImages thumbnails followed by an
// accurate "+N more" hint.
func (r *Renderer) RenderPreview(images []PreviewImage, total int, status func(string) PreviewStatus, opts PreviewOptions, width int) string {
	if len(images) == 0 || width <= 0 {
		return ""
	}
	var cells []string
	for i, img := range images {
		if i > 0 {
			cells = append(cells, " ")
		}
		cells = append(cells, r.thumbnail(img, status(img.ID), opts))
	}
	row := lipgloss.JoinHorizontal(lipgloss.Top, cells...)
	if hidden := total - len(images); hidden > 0 {
		row = lipgloss.JoinHorizontal(lipgloss.Bottom, row, " ", r.styles.More.Render(fmt.Sprintf("+%d more", hidden)))
	}
	return ansi.Truncate(row, width, "")
}

func (r *Renderer) thumbnail(img PreviewImage, status PreviewStatus, opts PreviewOptions) string {
	var body string
	switch {
	case !opts.Supported || status == PreviewFailed:
		body = r.styles.NoPreview.Render("No preview")
	case status == PreviewReady && fimage.HasTransmitted(img.ID, PreviewThumbCols, PreviewThumbRows):
		body = opts.Encoding.Render(img.ID, PreviewThumbCols, PreviewThumbRows)
	default:
		body = "…"
	}
	if body == "" {
		body = r.styles.NoPreview.Render("No preview")
	}
	return r.styles.Thumbnail.
		Width(PreviewThumbCols).
		Height(PreviewThumbRows).
		Align(lipgloss.Center, lipgloss.Center).
		Render(body)
}
