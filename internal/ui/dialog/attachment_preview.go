package dialog

import (
	"bytes"
	"image"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	k "github.com/charmbracelet/crush/internal/keybinds"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/stringext"
	"github.com/charmbracelet/crush/internal/ui/common"
	fimage "github.com/charmbracelet/crush/internal/ui/image"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/dustin/go-humanize"
)

// AttachmentPreviewID is the identifier for the attachment preview dialog.
const AttachmentPreviewID = "attachment_preview"

// maxPreviewLines is the most lines of a text file the preview shows, so a
// huge file doesn't stall highlighting.
const maxPreviewLines = 2000

// maxPreviewCols is the widest a line of text gets before it wraps.
const maxPreviewCols = 120

// previewGap is the blank cells between the preview and the dialog's
// sides, and between the preview and the title.
const previewGap = 1

// AttachmentPreview shows an attached picture large or the text of an
// attached file.
type AttachmentPreview struct {
	com  *common.Common
	att  message.Attachment
	img  image.Image
	text string
	// textWidth is the widest line of text, measured once so redraws stay
	// cheap, and wrapWidth the width the viewport's text is wrapped at.
	textWidth, wrapWidth int
	viewport             viewport.Model
	help                 help.Model
	keyMap               struct {
		Scroll,
		Close key.Binding
	}
	// bounds is where the dialog was last drawn, and picture where its
	// picture was, in screen cells.
	bounds, picture image.Rectangle
}

var _ Dialog = (*AttachmentPreview)(nil)

var (
	previewScrollUpKey     = k.Keybind("preview.scroll_up", "up", "ctrl+k", "k")
	previewScrollDownKey   = k.Keybind("preview.scroll_down", "down", "ctrl+j", "j")
	previewPageUpKey       = k.Keybind("preview.page_up", "b", "pgup")
	previewPageDownKey     = k.Keybind("preview.page_down", "f", "pgdown", " ")
	previewHalfPageUpKey   = k.Keybind("preview.half_page_up", "u")
	previewHalfPageDownKey = k.Keybind("preview.half_page_down", "d")
	previewMoveLeftKey     = k.Keybind("preview.move_left", "left", "h")
	previewMoveRightKey    = k.Keybind("preview.move_right", "right", "l")
	previewCloseKey        = k.Keybind("preview.close", "esc", "alt+esc")
)

// NewAttachmentPreview creates a dialog previewing att. An image
// attachment shows img, its decoded picture, or no preview when img is nil.
func NewAttachmentPreview(com *common.Common, att message.Attachment, img image.Image) *AttachmentPreview {
	p := &AttachmentPreview{com: com, att: att, img: img}
	switch {
	case att.IsImage():
	case utf8.Valid(att.Content) && !bytes.ContainsRune(att.Content, 0):
		lines := strings.Split(stringext.NormalizeSpace(string(att.Content)), "\n")
		if len(lines) > maxPreviewLines {
			lines = append(lines[:maxPreviewLines], "…")
		}
		p.text, _ = common.SyntaxHighlight(com.Styles, strings.Join(lines, "\n"), att.FileName, nil)
		p.textWidth = lipgloss.Width(p.text)
	}
	p.viewport = viewport.New()
	p.help = help.New()
	p.help.Styles = com.Styles.DialogHelpStyles()
	p.viewport.KeyMap = viewport.KeyMap{
		Up:           previewScrollUpKey.Binding(""),
		Down:         previewScrollDownKey.Binding(""),
		PageUp:       previewPageUpKey.Binding(""),
		PageDown:     previewPageDownKey.Binding(""),
		HalfPageUp:   previewHalfPageUpKey.Binding(""),
		HalfPageDown: previewHalfPageDownKey.Binding(""),
		Left:         previewMoveLeftKey.Binding(""),
		Right:        previewMoveRightKey.Binding(""),
	}
	p.keyMap.Scroll = k.Join("scroll", previewScrollUpKey, previewScrollDownKey)
	p.keyMap.Close = previewCloseKey.Binding("exit")
	return p
}

// ID implements [Dialog].
func (*AttachmentPreview) ID() string { return AttachmentPreviewID }

// HandleMsg implements [Dialog].
func (p *AttachmentPreview) HandleMsg(msg tea.Msg) Action {
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		if key.Matches(msg, p.keyMap.Close) {
			return ActionClose{}
		}
		p.viewport, _ = p.viewport.Update(msg)
	case common.CoalescedWheelMsg:
		p.viewport, _ = p.viewport.Update(tea.MouseWheelMsg(msg.Mouse))
	case tea.MouseClickMsg:
		if !image.Pt(msg.X, msg.Y).In(p.bounds) {
			return ActionClose{}
		}
	}
	return nil
}

// Image returns the picture to draw over the dialog, if any.
func (p *AttachmentPreview) Image() (tea.Image, bool) {
	if p.img == nil || p.picture.Empty() {
		return tea.Image{}, false
	}
	return tea.Image{
		Image:  p.img,
		X:      p.picture.Min.X,
		Y:      p.picture.Min.Y,
		Width:  p.picture.Dx(),
		Height: p.picture.Dy(),
	}, true
}

// Draw implements [Dialog].
func (p *AttachmentPreview) Draw(scr uv.Screen, area uv.Rectangle) *tea.Cursor {
	t := p.com.Styles
	frame := t.Dialog.View.GetHorizontalFrameSize()
	maxWidth := max(0, area.Dx()*9/10-frame)
	minWidth := min(maxWidth, 40)

	rc := NewRenderContext(t, 0)
	rc.Title = filepath.Base(p.att.FileName)
	rc.TitleInfo = t.Dialog.SecondaryText.Render(" " + humanize.Bytes(uint64(len(p.att.Content))))
	maxHeight := max(0, area.Dy()*9/10-rc.ChromeHeight())

	var body string
	width := minWidth
	p.picture = image.Rectangle{}
	switch {
	case p.img != nil:
		cols, rows := fimage.PreviewSize(p.img, maxWidth-2*previewGap, maxHeight-previewGap)
		width = max(width, cols+2*previewGap)
		body = strings.TrimSuffix(strings.Repeat(strings.Repeat(" ", width)+"\n", previewGap+rows), "\n")
		p.picture = image.Rect(0, 0, cols, rows)
	case p.text != "":
		// One column is kept for the scrollbar.
		wrapAt := min(maxPreviewCols, maxWidth-2*previewGap-1)
		p.wrapText(wrapAt)
		total := p.viewport.TotalLineCount()
		height := max(0, min(maxHeight-previewGap, total))
		scrollbar := 0
		if total > height {
			scrollbar = 1
		}
		width = min(maxWidth, max(width, min(p.textWidth, wrapAt)+2*previewGap+scrollbar))
		p.viewport.SetWidth(width - 2*previewGap - scrollbar)
		p.viewport.SetHeight(height)
		view := lipgloss.NewStyle().Padding(0, previewGap).Render(p.viewport.View())
		body = strings.Repeat("\n", previewGap) + joinScrollbar(t, view, height, total, height, p.viewport.YOffset())
	default:
		body = t.Dialog.SecondaryText.Render("No preview for this file.")
	}

	rc.Width = width + frame
	rc.AddPart(body)
	rc.Help = renderDialogHelp(t, &p.help, p, width)
	view := rc.Render()
	w, h := lipgloss.Size(view)
	p.bounds = common.CenterRect(area, min(w, area.Dx()), min(h, area.Dy()))
	if !p.picture.Empty() {
		// The picture is the body, which sits above the help and the
		// bottom of the frame and is centered between the sides.
		bottom := t.Dialog.View.GetBorderBottomSize() + t.Dialog.View.GetPaddingBottom() + lipgloss.Height(rc.Help)
		left := t.Dialog.View.GetBorderLeftSize() + t.Dialog.View.GetPaddingLeft() + (width-p.picture.Dx())/2
		p.picture = p.picture.Add(image.Pt(p.bounds.Min.X+left, p.bounds.Min.Y+h-bottom-p.picture.Dy()))
		p.picture = p.picture.Intersect(p.bounds)
	}
	DrawCenter(scr, area, view)
	return nil
}

// wrapText wraps the viewport's text at width cells, rewrapping only when
// the width changes.
func (p *AttachmentPreview) wrapText(width int) {
	width = max(1, width)
	if width == p.wrapWidth {
		return
	}
	p.wrapWidth = width
	p.viewport.SetContent(lipgloss.Wrap(p.text, width, ""))
}

// ShortHelp implements [help.KeyMap].
func (p *AttachmentPreview) ShortHelp() []key.Binding {
	if p.viewport.TotalLineCount() > p.viewport.Height() {
		return []key.Binding{p.keyMap.Scroll, p.keyMap.Close}
	}
	return []key.Binding{p.keyMap.Close}
}

// FullHelp implements [help.KeyMap].
func (p *AttachmentPreview) FullHelp() [][]key.Binding {
	return [][]key.Binding{p.ShortHelp()}
}
