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
	"github.com/charmbracelet/crush/internal/ui/common"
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
	Escape,
	// Focus moves the keyboard to the chips and back. While there, Left
	// and Right pick a chip and Remove drops it.
	Focus,
	Left,
	Right,
	Remove key.Binding
}

// PreviewMsg asks to show an attachment in the preview dialog.
type PreviewMsg struct {
	Attachment message.Attachment
}

func New(renderer *Renderer, keyMap Keymap) *Attachments {
	return &Attachments{
		keyMap:   keyMap,
		renderer: renderer,
		selected: -1,
		hover:    -1,
	}
}

type Attachments struct {
	renderer *Renderer
	keyMap   Keymap
	list     []message.Attachment
	deleting bool
	// selected is the chip picked with the keyboard, -1 when the keyboard
	// is in the textarea.
	selected int
	// hover is the chip under the pointer, -1 for none, and hoverRemove
	// whether the pointer is on its remove button.
	hover       int
	hoverRemove bool
	// pressed is the chip or remove button a held press began on.
	pressed common.ButtonPress
}

func (m *Attachments) List() []message.Attachment { return m.list }

func (m *Attachments) Reset() {
	m.list = nil
	m.selected, m.hover = -1, -1
}

// Focused reports whether the keyboard is on the chips.
func (m *Attachments) Focused() bool { return m.selected >= 0 }

// TakesKeys reports whether the chips act on keys, and not the textarea:
// they are focused, or wait for the number of the one to delete.
func (m *Attachments) TakesKeys() bool { return m.Focused() || m.deleting }

// Selected returns the chip picked with the keyboard.
func (m *Attachments) Selected() (message.Attachment, bool) {
	if m.selected < 0 || m.selected >= len(m.list) {
		return message.Attachment{}, false
	}
	return m.list[m.selected], true
}

// Blur moves the keyboard back to the textarea.
func (m *Attachments) Blur() { m.selected = -1 }

// Remove drops the attachment at index i.
func (m *Attachments) Remove(i int) {
	if i < 0 || i >= len(m.list) {
		return
	}
	m.list = slices.Delete(m.list, i, i+1)
	switch {
	case len(m.list) == 0:
		m.selected = -1
	case m.selected >= len(m.list):
		m.selected = len(m.list) - 1
	}
	m.hover = -1
}

func (m *Attachments) Update(msg tea.Msg) bool {
	switch msg := msg.(type) {
	case message.Attachment:
		m.list = append(m.list, msg)
		return true
	case tea.KeyPressMsg:
		if m.Focused() {
			switch {
			case key.Matches(msg, m.keyMap.Focus, m.keyMap.Escape):
				m.selected = -1
				return true
			case key.Matches(msg, m.keyMap.Left):
				m.selected = max(m.selected-1, 0)
				return true
			case key.Matches(msg, m.keyMap.Right):
				// Stop at the last chip drawn; the rest are behind "N more…".
				last := len(m.list) - 1
				if n := len(m.renderer.bounds); n > 0 {
					last = min(last, n-1)
				}
				m.selected = min(m.selected+1, last)
				return true
			case key.Matches(msg, m.keyMap.Remove):
				m.Remove(m.selected)
				return true
			}
			// Any other key goes back to typing.
			m.selected = -1
		}
		switch {
		case !m.deleting && key.Matches(msg, m.keyMap.Focus):
			if len(m.list) == 0 {
				return false
			}
			m.selected = 0
			return true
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
			return true
		case m.deleting:
			// Handle digit keys for individual attachment deletion.
			r := msg.Code
			if r >= '0' && r <= '9' {
				num := int(r - '0')
				if num < len(m.list) {
					m.list = slices.Delete(m.list, num, num+1)
				}
				m.deleting = false
			}
			return true
		}
	}
	return false
}

// Press holds a left press at x within the attachment row, and reports
// whether it landed on a chip, which acts once the press is released over
// the same part of it.
func (m *Attachments) Press(x int) bool {
	return m.pressed.Press(m.buttonAt(x, true))
}

// Point follows the pointer moving to x within the attachment row, or off
// the row when onRow is false, while a press is held, and reports whether
// that changes the chip or remove button drawn pressed.
func (m *Attachments) Point(x int, onRow bool) bool {
	return m.pressed.Point(m.buttonAt(x, onRow))
}

// PressSpan returns the columns of the chip or remove button a held press
// began on while the pointer is still over it, from start to before end,
// or ok false for none. [Attachments.Render] draws it in its hover look,
// for the caller to light one step further, as a held button is.
func (m *Attachments) PressSpan() (start, end int, ok bool) {
	b := m.pressed.Lit()
	if b < 0 || b/2 >= len(m.renderer.bounds) {
		return 0, 0, false
	}
	c := m.renderer.bounds[b/2]
	if b%2 == 1 {
		return c.removeStart, c.endX, true
	}
	return c.startX, c.removeStart, true
}

// Release ends a press on a release of button at x within the attachment
// row, or off the row when onRow is false. Released over the remove button
// it began on, it removes that attachment, and over the rest of the chip it
// began on, it returns a command to preview it. It reports whether the
// release acted.
func (m *Attachments) Release(button tea.MouseButton, x int, onRow bool) (bool, tea.Cmd) {
	b := m.pressed.Release(button, m.buttonAt(x, onRow))
	if b < 0 {
		return false, nil
	}
	idx := b / 2
	if b%2 == 1 {
		m.Remove(idx)
		return true, nil
	}
	return true, Preview(m.list[idx])
}

// buttonAt returns what a click at x within the attachment row lands on,
// or -1, as off the row when onRow is false: 2i for the chip of attachment
// i, and 2i+1 for its remove button.
func (m *Attachments) buttonAt(x int, onRow bool) int {
	if !onRow || m.deleting {
		return -1
	}
	idx, onRemove := m.renderer.HitTest(x)
	if idx < 0 || idx >= len(m.list) {
		return -1
	}
	if onRemove {
		return 2*idx + 1
	}
	return 2 * idx
}

// SetHover records the pointer at x within the attachment row, or off the
// row when onRow is false. It returns true if the highlight changed.
func (m *Attachments) SetHover(x int, onRow bool) bool {
	idx, onRemove := -1, false
	if onRow && !m.deleting {
		idx, onRemove = m.renderer.HitTest(x)
	}
	if idx == m.hover && onRemove == m.hoverRemove {
		return false
	}
	m.hover, m.hoverRemove = idx, onRemove
	return true
}

func (m *Attachments) Render(width int) string {
	hl := highlight{selected: m.selected, hover: m.hover, hoverRemove: m.hoverRemove}
	if b := m.pressed.Lit(); b >= 0 {
		hl.hover, hl.hoverRemove = b/2, b%2 == 1
	}
	// The editor is interactive, so the remove button is shown.
	return m.renderer.render(m.list, m.deleting, true, width, hl)
}

// Preview returns a command that asks to show att in the preview dialog.
func Preview(att message.Attachment) tea.Cmd {
	return func() tea.Msg { return PreviewMsg{Attachment: att} }
}

// SetKeymap changes the keys the chips react to.
func (m *Attachments) SetKeymap(keyMap Keymap) { m.keyMap = keyMap }

// SetStyles updates the chip styles used when rendering.
func (m *Attachments) SetStyles(s styles.AttachmentStyles) { m.renderer.SetStyles(s) }

func NewRenderer(s styles.AttachmentStyles) *Renderer {
	return &Renderer{styles: s}
}

// SetStyles updates the renderer styles in place.
func (r *Renderer) SetStyles(s styles.AttachmentStyles) { r.styles = s }

type Renderer struct {
	styles styles.AttachmentStyles
	// bounds stores the X-coordinate ranges of each chip from the most
	// recent Render call, for mouse hit-testing.
	bounds []chipBounds
}

// chipBounds holds the X-coordinate range of a chip and of its remove
// button.
type chipBounds struct {
	startX      int
	removeStart int // start X of the remove button, endX when there is none
	endX        int // exclusive end X of the chip, before its margin
}

// highlight is which chips to draw highlighted.
type highlight struct {
	selected, hover int
	hoverRemove     bool
}

// Render renders the attachment chips. Each chip shows an icon and a
// filename; when showRemove is true a remove button (✕) follows on the
// right, and in deleting mode that slot shows the numeral to press
// instead, so toggling delete-mode doesn't shift the chips. showRemove
// should be false for attachments on already-posted messages, where
// removal is not possible.
func (r *Renderer) Render(attachments []message.Attachment, deleting, showRemove bool, width int) string {
	return r.render(attachments, deleting, showRemove, width, highlight{selected: -1, hover: -1})
}

func (r *Renderer) render(attachments []message.Attachment, deleting, showRemove bool, width int, hl highlight) string {
	var chips []string
	r.bounds = r.bounds[:0]
	if width <= 0 {
		return ""
	}

	removeW := 0
	if showRemove && !deleting {
		removeW = lipgloss.Width(r.styles.Remove.String())
	}

	var offset int
	for i, att := range attachments {
		filename := filepath.Base(att.FileName)
		if ansi.StringWidth(filename) > maxFilename {
			filename = ansi.Truncate(filename, maxFilename, "…")
		}

		iconStyle := r.icon(att)
		nameStyle := r.styles.Normal
		if i == hl.selected || (i == hl.hover && !hl.hoverRemove) {
			iconStyle = iconStyle.
				Background(r.styles.IconFocused.GetBackground()).
				Foreground(r.styles.IconFocused.GetForeground())
			nameStyle = r.styles.Focused
		}
		iconStr := iconStyle.String()
		margin := r.styles.Remove.GetMarginRight()
		if !showRemove {
			nameStyle = nameStyle.MarginRight(1)
			margin = 1
		}

		var trailingStr string
		switch {
		case deleting:
			trailingStr = r.styles.Deleting.Render(strconv.Itoa(i))
		case !showRemove:
		case i == hl.hover && hl.hoverRemove:
			trailingStr = r.styles.RemoveHover.String()
		default:
			trailingStr = r.styles.Remove.String()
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
			r.track(0, chipW-margin, removeW, width)
			if tail != "" {
				chips = append(chips, tail)
			}
			break
		}

		chips = append(chips, iconStr, nameStr, trailingStr)
		r.track(offset, offset+chipW-margin, removeW, width)
		offset += chipW
	}

	return ansi.Truncate(lipgloss.JoinHorizontal(lipgloss.Left, chips...), max(width, 0), "")
}

func (r *Renderer) track(startX, endX, removeW, width int) {
	if endX > width {
		return
	}
	if removeW > 0 {
		removeW -= r.styles.Remove.GetHorizontalMargins()
	}
	r.bounds = append(r.bounds, chipBounds{
		startX:      startX,
		removeStart: endX - removeW,
		endX:        endX,
	})
}

func (r *Renderer) more(n int) string {
	return r.styles.More.Render(fmt.Sprintf("%d more…", n))
}

// HitTest returns the index of the chip at the given x coordinate, or -1
// if none, and whether x is on the chip's remove button.
func (r *Renderer) HitTest(x int) (int, bool) {
	for i, b := range r.bounds {
		if x >= b.startX && x < b.endX {
			return i, x >= b.removeStart
		}
	}
	return -1, false
}

// ChipBounds returns the columns of the chip at x, from its start to before
// its margin, or ok false if there is none.
func (r *Renderer) ChipBounds(x int) (start, end int, ok bool) {
	for _, b := range r.bounds {
		if x >= b.startX && x < b.endX {
			return b.startX, b.endX, true
		}
	}
	return 0, 0, false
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
