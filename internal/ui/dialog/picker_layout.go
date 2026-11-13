package dialog

import (
	"image"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/textinput"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/list"
	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

// sizeDialogInput fits input to contentWidth, re-scrolls it and returns its text width.
func sizeDialogInput(t *styles.Styles, input *textinput.Model, contentWidth int) int {
	const cursorPadding = 1
	w := max(0, contentWidth-
		t.Dialog.InputPrompt.GetHorizontalFrameSize()-
		lipgloss.Width(input.Prompt)-
		cursorPadding)
	if w != input.Width() {
		input.SetWidth(w)
		input.SetCursor(input.Position())
	}
	return w
}

// sizer is a list that reports its content height and accepts a viewport size.
type sizer interface {
	TotalHeight() int
	SetSize(width, height int)
}

// pickerList is a list a picker dialog can size, render and scroll.
type pickerList interface {
	sizer
	Render() string
	Offset() int
}

// sizeDialogList sizes l to bodyHeight less the list frame, reserving a scrollbar column only when it overflows.
func sizeDialogList(t *styles.Styles, l sizer, innerWidth, bodyHeight int) (listHeight, listTotalHeight, listWidth int) {
	return sizeStyledList(t.Dialog.List, l, innerWidth, bodyHeight)
}

// sizeStyledList is sizeDialogList for a given list style.
func sizeStyledList(st lipgloss.Style, l sizer, innerWidth, bodyHeight int) (listHeight, listTotalHeight, listWidth int) {
	listHeight = max(0, bodyHeight-st.GetVerticalFrameSize())
	listTotalHeight = l.TotalHeight()
	scrollbarWidth := 0
	if listTotalHeight > listHeight {
		scrollbarWidth = 1
	}
	listWidth = max(0, innerWidth-scrollbarWidth)
	l.SetSize(listWidth, listHeight)
	return listHeight, listTotalHeight, listWidth
}

// renderPickerList sizes l into bodyHeight and renders it with its scrollbar, or emptyMsg when empty; prepare runs once it is sized. It returns "" when there is no room for rows.
// A non-nil sb draws the scrollbar so the pointer can drag it.
func renderPickerList(t *styles.Styles, l pickerList, innerWidth, bodyHeight int, empty bool, emptyMsg string, prepare func(listWidth int), sb *scrollbar) (view string, listWidth, listHeight int) {
	st := t.Dialog.List
	// With a single row left, the bottom margin would leave no room for
	// the list at all; spend the row on a list row instead.
	if bodyHeight == 1 && bodyHeight <= st.GetVerticalFrameSize() {
		st = st.UnsetMarginBottom()
	}
	listHeight, listTotalHeight, listWidth := sizeStyledList(st, l, innerWidth, bodyHeight)
	if prepare != nil {
		prepare(listWidth)
	}
	if listHeight <= 0 {
		if sb != nil {
			sb.render(t, 0, 0, 0, 0) // No list, so nothing to drag.
		}
		return "", listWidth, listHeight
	}
	body := l.Render()
	if empty {
		body = dialogEmptyState(t, emptyMsg, listWidth)
	}
	view = st.Height(listHeight).Render(body)
	if sb != nil {
		return sb.join(t, view, listHeight, listTotalHeight, listHeight, l.Offset()), listWidth, listHeight
	}
	return joinScrollbar(t, view, listHeight, listTotalHeight, listHeight, l.Offset()), listWidth, listHeight
}

// pickerFrame lays out a picker dialog: title, filter input, list and help.
type pickerFrame struct {
	*RenderContext
	input      *textinput.Model
	inputWidth int
	innerWidth int
	// height is the total dialog height, border included.
	height     int
	listView   string
	listHeight int
	// listPart is the index of the list in Parts.
	listPart int
	// scrollbar, when set before addList, makes the list's scrollbar
	// draggable; placeScrollbar then tells it where it was drawn.
	scrollbar *scrollbar
}

// newPickerFrame sizes a picker to area within maxWidth and maxHeight (border excluded), fitting input and rendering the help line.
func newPickerFrame(t *styles.Styles, area uv.Rectangle, maxWidth, maxHeight int, input *textinput.Model, h *help.Model, km help.KeyMap) *pickerFrame {
	width := max(0, min(maxWidth, area.Dx()-t.Dialog.View.GetHorizontalBorderSize()))
	f := &pickerFrame{
		RenderContext: NewRenderContext(t, width),
		input:         input,
		innerWidth:    width - t.Dialog.View.GetHorizontalFrameSize(),
	}
	f.fitHeight(area, maxHeight)
	f.inputWidth = sizeDialogInput(t, input, f.innerWidth)
	f.Help = renderDialogHelp(t, h, km, f.innerWidth)
	return f
}

// fitHeight sets the dialog height to maxHeight (border excluded), clamped to area.
func (f *pickerFrame) fitHeight(area uv.Rectangle, maxHeight int) {
	border := f.Styles.Dialog.View.GetVerticalBorderSize()
	f.height = max(0, min(maxHeight, area.Dy()-border)) + border
}

// addInput adds the filter input.
func (f *pickerFrame) addInput() {
	f.AddPart(f.Styles.Dialog.InputPrompt.Render(f.input.View()))
}

// addList adds l in the height left below the parts so far; see renderPickerList.
func (f *pickerFrame) addList(l pickerList, empty bool, emptyMsg string, prepare func(listWidth int)) {
	f.addListIn(f.height-f.ChromeHeight(), l, empty, emptyMsg, prepare)
}

// addListIn adds l in bodyHeight rows, its frame included, leaving the rest
// for parts added below it; see renderPickerList.
func (f *pickerFrame) addListIn(bodyHeight int, l pickerList, empty bool, emptyMsg string, prepare func(listWidth int)) {
	f.listView, _, f.listHeight = renderPickerList(f.Styles, l, f.innerWidth, bodyHeight, empty, emptyMsg, prepare, f.scrollbar)
	f.listPart = len(f.Parts)
	f.AddPart(f.listView)
}

// listArea returns the screen cell of the first list row in view drawn into area, even when clipped, and the visible area of the list rows, which is empty without a list.
func (f *pickerFrame) listArea(area uv.Rectangle, view string) (image.Point, image.Rectangle) {
	if f.listView == "" {
		return image.Point{}, image.Rectangle{}
	}
	origin, dialogArea := f.listOrigin(area, view)
	bodyStyle := f.Styles.Dialog.List
	minPt := origin.Add(image.Pt(
		bodyStyle.GetMarginLeft()+
			bodyStyle.GetBorderLeftSize()+
			bodyStyle.GetPaddingLeft(),
		bodyStyle.GetMarginTop()+
			bodyStyle.GetBorderTopSize()+
			bodyStyle.GetPaddingTop(),
	))
	return minPt, image.Rect(minPt.X, minPt.Y, minPt.X+f.innerWidth, minPt.Y+f.listHeight).
		Intersect(dialogArea).Intersect(area)
}

// placeScrollbar tells the frame's scrollbar where view, drawn into area, put it: in the last column of the list part, from its top.
func (f *pickerFrame) placeScrollbar(area uv.Rectangle, view string) {
	if f.scrollbar == nil || f.listView == "" {
		return
	}
	origin, _ := f.listOrigin(area, view)
	f.scrollbar.place(origin.X+lipgloss.Width(f.listView)-1, origin.Y)
}

// listOrigin returns the top-left cell of the list part in view drawn into area, and the dialog's screen area.
func (f *pickerFrame) listOrigin(area uv.Rectangle, view string) (image.Point, image.Rectangle) {
	dialogArea, viewStyle := f.dialogArea(area, view)
	top := dialogArea.Max.Y -
		viewStyle.GetMarginBottom() -
		viewStyle.GetBorderBottomSize() -
		viewStyle.GetPaddingBottom() -
		lipgloss.Height(f.Help) -
		lipgloss.Height(f.listView)
	for _, part := range f.Parts[f.listPart+1:] {
		top -= lipgloss.Height(part)
	}
	left := dialogArea.Min.X +
		viewStyle.GetMarginLeft() +
		viewStyle.GetBorderLeftSize() +
		viewStyle.GetPaddingLeft()
	return image.Pt(left, top), dialogArea
}

// dialogArea returns the screen area of view drawn into area, and the frame
// around its content.
func (f *pickerFrame) dialogArea(area uv.Rectangle, view string) (image.Rectangle, lipgloss.Style) {
	viewWidth, viewHeight := lipgloss.Size(view)
	if f.IsOnboarding {
		return common.BottomLeftRect(area, min(viewWidth, area.Dx()), min(viewHeight, area.Dy())), lipgloss.NewStyle()
	}
	return common.CenterRect(area, min(viewWidth, area.Dx()), min(viewHeight, area.Dy())), f.ViewStyle
}

// Empty-state messages for picker lists.
const (
	emptyNoMatches = "No matches."
)

// dialogEmptyState renders msg as one padded, subtle line truncated to width.
func dialogEmptyState(t *styles.Styles, msg string, width int) string {
	st := t.Dialog.SecondaryText
	textWidth := max(0, width-st.GetHorizontalFrameSize())
	return st.Render(ansi.Truncate(msg, textWidth, "…"))
}

// joinScrollbar appends a scrollbar right of view when contentSize overflows viewportSize.
func joinScrollbar(t *styles.Styles, view string, height, contentSize, viewportSize, offset int) string {
	if sb := common.Scrollbar(t, height, contentSize, viewportSize, offset); sb != "" {
		return lipgloss.JoinHorizontal(lipgloss.Top, view, sb)
	}
	return view
}

// infoColumnItem is a list item with a hideable info column, such as a timestamp or shortcut.
type infoColumnItem interface {
	// InfoText returns the info string to display, or "" when there is none.
	InfoText() string
	// SetHideInfo toggles whether the info column is rendered.
	SetHideInfo(bool)
}

// applyInfoColumnVisibility hides every item's info column when the widest would exceed maxPercent of rowWidth.
func applyInfoColumnVisibility(items []list.Item, rowWidth, maxPercent int) {
	widest := 0
	for _, it := range items {
		if ic, ok := it.(infoColumnItem); ok {
			if info := ic.InfoText(); info != "" {
				widest = max(widest, lipgloss.Width(" "+info+" "))
			}
		}
	}
	hide := rowWidth > 0 && widest*100 > rowWidth*maxPercent
	for _, it := range items {
		if ic, ok := it.(infoColumnItem); ok {
			ic.SetHideInfo(hide)
		}
	}
}
