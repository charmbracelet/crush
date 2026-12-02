package model

import (
	"errors"
	"image"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/attachments"
	fimage "github.com/charmbracelet/crush/internal/ui/image"
)

// previewDecoded is the result of decoding one attachment for preview.
type previewDecoded struct {
	ID    string
	Image image.Image
	Err   error
}

// previewDecodedMsg carries decoded attachment images back to the UI.
type previewDecodedMsg struct {
	Images []previewDecoded
}

// previewTransmittedMsg marks a thumbnail as ready to render.
type previewTransmittedMsg struct {
	ID string
}

// previewResetMsg asks the UI to re-request previews after the image cache
// is cleared.
type previewResetMsg struct{}

// syncImageCapabilities refreshes the encoding, cell size, and tmux state
// used to draw attachment thumbnails. It reports whether the encoding
// changed enough to invalidate already transmitted previews.
func (m *UI) syncImageCapabilities() bool {
	enc := fimage.EncodingBlocks
	if m.caps.SupportsKittyGraphics() {
		enc = fimage.EncodingKitty
	}
	w, h := m.caps.CellSize()
	cellSize := fimage.CellSize{Width: w, Height: h}
	_, isTmux := m.caps.Env.LookupEnv("TMUX")

	changed := m.imgCapsInit && (m.imgEnc != enc || m.imgCellSize != cellSize || m.isTmux != isTmux)
	m.imgEnc = enc
	m.imgCellSize = cellSize
	m.isTmux = isTmux
	m.imgPreviewSupported = true
	m.imgCapsInit = true
	if changed && m.attachments != nil {
		m.attachments.ResetPreview()
	}
	return changed
}

// composerPreviewRows returns the rows the attachment thumbnail strip
// occupies above the composer textarea.
func (m *UI) composerPreviewRows() int {
	if m.state != uiChat || m.activeInline != nil || m.attachments == nil {
		return 0
	}
	return m.attachments.PreviewHeight()
}

// previewOptions returns the renderer options for attachment thumbnails.
func (m *UI) previewOptions() attachments.PreviewOptions {
	return attachments.PreviewOptions{
		Encoding:  m.imgEnc,
		CellSize:  m.imgCellSize,
		Tmux:      m.isTmux,
		Supported: m.imgPreviewSupported,
	}
}

// attachmentPreviewCmd decodes any image attachments that do not have a
// preview yet. It is safe to call when there are none.
func (m *UI) attachmentPreviewCmd() tea.Cmd {
	if m.attachments == nil || !m.imgPreviewSupported {
		return nil
	}
	var pending []attachments.PreviewImage
	for _, img := range m.attachments.PreviewImages() {
		if m.attachments.PreviewStatus(img.ID) != attachments.PreviewIdle {
			continue
		}
		m.attachments.SetPreviewStatus(img.ID, attachments.PreviewDecoding)
		pending = append(pending, img)
	}
	if len(pending) == 0 {
		return nil
	}
	return func() tea.Msg {
		decoded := make([]previewDecoded, 0, len(pending))
		for _, img := range pending {
			image, err := decodePreviewImage(img.Attachment)
			decoded = append(decoded, previewDecoded{ID: img.ID, Image: image, Err: err})
		}
		return previewDecodedMsg{Images: decoded}
	}
}

// handlePreviewDecoded transmits decoded thumbnails to the terminal and
// records any that could not be loaded.
func (m *UI) handlePreviewDecoded(msg previewDecodedMsg) tea.Cmd {
	if m.attachments == nil {
		return nil
	}
	var cmds []tea.Cmd
	for _, d := range msg.Images {
		if d.Err != nil || d.Image == nil {
			m.attachments.SetPreviewStatus(d.ID, attachments.PreviewFailed)
			continue
		}
		if fimage.HasTransmitted(d.ID, attachments.PreviewThumbCols, attachments.PreviewThumbRows) {
			m.attachments.SetPreviewStatus(d.ID, attachments.PreviewReady)
			continue
		}
		transmit := m.imgEnc.Transmit(
			d.ID,
			d.Image,
			m.imgCellSize,
			attachments.PreviewThumbCols,
			attachments.PreviewThumbRows,
			m.isTmux,
		)
		if transmit == nil {
			m.attachments.SetPreviewStatus(d.ID, attachments.PreviewReady)
			continue
		}
		m.attachments.SetPreviewStatus(d.ID, attachments.PreviewTransmitting)
		id := d.ID
		cmds = append(cmds, tea.Sequence(
			transmit,
			func() tea.Msg { return previewTransmittedMsg{ID: id} },
		))
	}
	if len(cmds) == 0 {
		return nil
	}
	m.invalidateFrames()
	return tea.Batch(cmds...)
}

// handlePreviewTransmitted marks a thumbnail as ready and repaints.
func (m *UI) handlePreviewTransmitted(msg previewTransmittedMsg) {
	if m.attachments == nil {
		return
	}
	m.attachments.SetPreviewStatus(msg.ID, attachments.PreviewReady)
	m.invalidateFrames()
}

// handlePreviewReset clears transmitted previews so they can be decoded and
// sent again after the image cache is cleared.
func (m *UI) handlePreviewReset() tea.Cmd {
	if m.attachments == nil {
		return nil
	}
	m.attachments.ResetPreview()
	return m.attachmentPreviewCmd()
}

// decodePreviewImage decodes an attachment from its inline content, or from
// disk when only a path is available.
func decodePreviewImage(att message.Attachment) (image.Image, error) {
	if len(att.Content) > 0 {
		return fimage.DecodeBytes(att.Content)
	}
	if att.FilePath != "" {
		return fimage.DecodeFile(att.FilePath)
	}
	return nil, errors.New("attachment has no image data")
}
