package attachments

import (
	"fmt"
	"path/filepath"
	"slices"
	"strconv"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/x/ansi"
)

const maxFilename = 15

// minFilename is the narrowest a filename may be trimmed to in order to
// keep the "N more…" hint alongside it. Below this the name is mostly
// ellipsis and identifies nothing, so the hint gives way to the name.
const minFilename = 5

type Keymap struct {
	DeleteMode,
	DeleteAll,
	Escape key.Binding
}

func New(renderer *Renderer, keyMap Keymap) *Attachments {
	return &Attachments{
		keyMap:   keyMap,
		renderer: renderer,
		preview:  NewPreview(),
	}
}

type Attachments struct {
	renderer *Renderer
	keyMap   Keymap
	list     []message.Attachment
	deleting bool
	preview  *Preview
}

func (m *Attachments) List() []message.Attachment { return m.list }
func (m *Attachments) Reset() {
	m.list = nil
	m.preview.Reset()
}

// RemoveMatching removes the first attachment matching match, returning
// whether one was removed.
func (m *Attachments) RemoveMatching(match func(message.Attachment) bool) bool {
	for i, att := range m.list {
		if match(att) {
			m.list = slices.Delete(m.list, i, i+1)
			m.preview.Prune(m.list)
			return true
		}
	}
	return false
}

// HasMatching reports whether any attachment matches match.
func (m *Attachments) HasMatching(match func(message.Attachment) bool) bool {
	for _, att := range m.list {
		if match(att) {
			return true
		}
	}
	return false
}

// PreviewImages returns the image attachments eligible for thumbnails.
func (m *Attachments) PreviewImages() []PreviewImage { return m.preview.Images(m.list) }

// PreviewHeight returns the rows the composer thumbnails occupy.
func (m *Attachments) PreviewHeight() int { return m.preview.Height(m.list) }

// PreviewStatus reports a thumbnail's decode/transmit state.
func (m *Attachments) PreviewStatus(id string) PreviewStatus { return m.preview.Status(id) }

// SetPreviewStatus records a thumbnail's decode/transmit state.
func (m *Attachments) SetPreviewStatus(id string, status PreviewStatus) {
	m.preview.SetStatus(id, status)
}

// ResetPreview clears thumbnail state while keeping attachments.
func (m *Attachments) ResetPreview() { m.preview.Reset() }

// RenderPreview renders the composer thumbnail strip.
func (m *Attachments) RenderPreview(opts PreviewOptions, width int) string {
	images := m.preview.Images(m.list)
	return m.renderer.RenderPreview(images, m.preview.Total(m.list), m.preview.Status, opts, width)
}

func (m *Attachments) Update(msg tea.Msg) bool {
	switch msg := msg.(type) {
	case message.Attachment:
		m.list = append(m.list, msg)
		m.preview.Prune(m.list)
		return true
	case tea.KeyPressMsg:
		switch {
		case key.Matches(msg, m.keyMap.DeleteMode):
			if len(m.list) > 0 {
				m.deleting = true
			}
			return true
		case m.deleting && key.Matches(msg, m.keyMap.Escape):
			m.deleting = false
			return true
		case m.deleting && key.Matches(msg, m.keyMap.DeleteAll):
			m.deleting = false
			m.list = nil
			m.preview.Reset()
			return true
		case m.deleting:
			// Handle digit keys for individual attachment deletion.
			r := msg.Code
			if r >= '0' && r <= '9' {
				num := int(r - '0')
				if num < len(m.list) {
					m.list = slices.Delete(m.list, num, num+1)
					m.preview.Prune(m.list)
				}
				m.deleting = false
			}
			return true
		}
	}
	return false
}

// HandleClick processes a mouse click at the given x offset within the
// attachment row. If the click lands on a remove button, the
// corresponding attachment is removed. It returns true if the click was
// handled.
func (m *Attachments) HandleClick(x int) bool {
	if m.deleting || len(m.list) == 0 {
		return false
	}
	idx := m.renderer.HitTestRemove(m.list, x)
	if idx >= 0 && idx < len(m.list) {
		m.list = slices.Delete(m.list, idx, idx+1)
		m.preview.Prune(m.list)
		return true
	}
	return false
}

func (m *Attachments) Render(width int) string {
	// The editor is interactive, so the remove button is shown.
	return m.renderer.Render(m.list, m.deleting, true, width)
}

// SetStyles updates the chip styles used when rendering.
func (m *Attachments) SetStyles(s styles.AttachmentStyles) { m.renderer.SetStyles(s) }

func NewRenderer(s styles.AttachmentStyles) *Renderer {
	return &Renderer{styles: s}
}

// SetStyles updates the renderer styles in place.
func (r *Renderer) SetStyles(s styles.AttachmentStyles) { r.styles = s }

type Renderer struct {
	styles styles.AttachmentStyles
	// bounds stores the X-coordinate ranges of each chip's remove
	// button from the most recent Render call, for mouse hit-testing.
	bounds []chipBounds
}

// chipBounds holds the rendered strings and the X-coordinate range of
// each chip's remove button for hit-testing.
type chipBounds struct {
	startX    int
	removeEnd int // exclusive end X of the remove button (0 if none)
}

// Render renders the attachment chips. Each chip shows an icon and a
// filename; when showRemove is true a remove button (✕) follows on the
// right, and in deleting mode that slot shows the numeral to press
// instead, so toggling delete-mode doesn't shift the chips. showRemove
// should be false for attachments on already-posted messages, where
// removal is not possible.
func (r *Renderer) Render(attachments []message.Attachment, deleting, showRemove bool, width int) string {
	var chips []string
	r.bounds = r.bounds[:0]
	if width <= 0 {
		return ""
	}

	removeStr := ""
	removeW := 0
	if showRemove && !deleting {
		removeStr = r.styles.Remove.String()
		removeW = lipgloss.Width(removeStr)
	}

	var offset int
	for i, att := range attachments {
		filename := filepath.Base(att.FileName)
		if ansi.StringWidth(filename) > maxFilename {
			filename = ansi.Truncate(filename, maxFilename, "…")
		}

		iconStr := r.icon(att).String()
		nameStyle := r.styles.Normal
		if !showRemove {
			nameStyle = nameStyle.MarginRight(1)
		}

		trailingStr := removeStr
		if deleting {
			trailingStr = r.styles.Deleting.Render(strconv.Itoa(i))
		}

		hidden := len(attachments) - i
		hintW := 0
		if hidden > 1 {
			hintW = lipgloss.Width(r.more(hidden - 1))
		}

		nameStr := nameStyle.Render(filename)
		chipW := lipgloss.Width(iconStr) + lipgloss.Width(nameStr) + lipgloss.Width(trailingStr)

		if offset+chipW+hintW > width {
			if i > 0 {
				chips = append(chips, r.more(hidden))
				break
			}

			tail := ""
			room := width - lipgloss.Width(iconStr) - lipgloss.Width(trailingStr) - hintW - nameStyle.GetHorizontalFrameSize()
			if hidden > 1 && room >= minFilename {
				nameStr = nameStyle.Render(ansi.Truncate(filename, room, "…"))
				chipW = lipgloss.Width(iconStr) + lipgloss.Width(nameStr) + lipgloss.Width(trailingStr)
				tail = r.more(hidden - 1)
			}

			chips = append(chips, iconStr, nameStr, trailingStr)
			r.track(chipW, removeW, width)
			if tail != "" {
				chips = append(chips, tail)
			}
			break
		}

		chips = append(chips, iconStr, nameStr, trailingStr)
		r.track(offset+chipW, removeW, width)
		offset += chipW
	}

	return ansi.Truncate(lipgloss.JoinHorizontal(lipgloss.Left, chips...), max(width, 0), "")
}

func (r *Renderer) track(chipEnd, removeW, width int) {
	if removeW == 0 || chipEnd > width {
		return
	}
	startX := chipEnd - removeW
	r.bounds = append(r.bounds, chipBounds{
		startX:    startX,
		removeEnd: startX + removeW - r.styles.Remove.GetHorizontalMargins(),
	})
}

func (r *Renderer) more(n int) string {
	return r.styles.More.Render(fmt.Sprintf("%d more…", n))
}

// HitTestRemove returns the index of the attachment whose remove button
// contains the given x coordinate, or -1 if none.
func (r *Renderer) HitTestRemove(_ []message.Attachment, x int) int {
	for i, b := range r.bounds {
		if x >= b.startX && x < b.removeEnd {
			return i
		}
	}
	return -1
}

func (r *Renderer) icon(a message.Attachment) lipgloss.Style {
	if a.IsImage() {
		return r.styles.Image
	}
	if a.IsMarkdown() {
		return r.styles.Skill
	}
	return r.styles.Text
}
