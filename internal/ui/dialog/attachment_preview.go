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
	// bar is the text's scrollbar.
	bar viewBar
}

var _ Dialog = (*AttachmentPreview)(nil)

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
	p.keyMap.Scroll = key.NewBinding(
		key.WithKeys("up", "down", "pgup", "pgdown"),
		key.WithHelp("↑/↓", "scroll"),
	)
	p.keyMap.Close = CloseKey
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
		// The wheel scrolls the text as far as it turned, while the
		// pointer is over it or its scrollbar.
		if msg.DeltaY != 0 && p.bar.wheelOver(msg.Mouse.X, msg.Mouse.Y) {
			p.viewport.SetYOffset(p.viewport.YOffset() + int(msg.DeltaY))
		}
	case tea.MouseClickMsg, tea.MouseMotionMsg, tea.MouseReleaseMsg:
		if top, ok := p.bar.update(msg, p.viewport.YOffset(), p.viewport.TotalLineCount()); ok {
			p.viewport.SetYOffset(top)
		} else if click, ok := msg.(tea.MouseClickMsg); ok && !image.Pt(click.X, click.Y).In(p.bounds) {
			return ActionClose{}
		}
	}
	return nil
}

// Hover implements [HoverDialog].
func (p *AttachmentPreview) Hover(x, y int) bool { return p.bar.hover(x, y) }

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
	// textRows is the height of the text, if any, and barRows that of its
	// scrollbar, if it shows one.
	textRows, barRows := 0, 0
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
		textRows = height
		scrollbar := 0
		if total > height {
			scrollbar, barRows = 1, height
		}
		width = min(maxWidth, max(width, min(p.textWidth, wrapAt)+2*previewGap+scrollbar))
		p.viewport.SetWidth(width - 2*previewGap - scrollbar)
		p.viewport.SetHeight(height)
		view := lipgloss.NewStyle().Padding(0, previewGap).Render(p.viewport.View())
		body = strings.Repeat("\n", previewGap) + joinScrollbar(t, &p.bar.ScrollBar, view, height, total, p.viewport.YOffset())
	default:
		body = t.Dialog.SecondaryText.Render("No preview for this file.")
	}

	rc.Width = width + frame
	rc.AddPart(body)
	rc.Help = renderDialogHelp(t, &p.help, p, width)
	view := rc.Render()
	w, h := lipgloss.Size(view)
	p.bounds = common.CenterRect(area, min(w, area.Dx()), min(h, area.Dy()))
	// The body sits above the help and the bottom of the frame, with the
	// picture centered in it and the scrollbar at its right.
	bodyLeft := p.bounds.Min.X + t.Dialog.View.GetBorderLeftSize() + t.Dialog.View.GetPaddingLeft()
	bodyBottom := p.bounds.Min.Y + h - t.Dialog.View.GetBorderBottomSize() - t.Dialog.View.GetPaddingBottom() - lipgloss.Height(rc.Help)
	if !p.picture.Empty() {
		p.picture = p.picture.Add(image.Pt(bodyLeft+(width-p.picture.Dx())/2, bodyBottom-p.picture.Dy()))
		p.picture = p.picture.Intersect(p.bounds)
	}
	p.bar.area, p.bar.view = image.Rectangle{}, image.Rectangle{}
	if textRows > 0 {
		p.bar.view = image.Rect(bodyLeft, bodyBottom-textRows, bodyLeft+width, bodyBottom).Intersect(p.bounds)
	}
	if barRows > 0 {
		x := bodyLeft + width - 1
		p.bar.area = image.Rect(x, bodyBottom-barRows, x+1, bodyBottom).Intersect(p.bounds)
	}
	DrawCenter(scr, area, view)
	p.bar.paintGrip(scr, t)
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
