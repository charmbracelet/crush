package dialog

import (
	"image"
	"strings"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
)

// toggleRow is one row of a toggles dialog.
type toggleRow struct {
	// mark is the styled glyph left of the name; plainMark is the same glyph unstyled, for the selected row.
	mark, plainMark string
	name, status    string
	statusStyle     lipgloss.Style
}

// toggleSource supplies a toggles dialog's rows and flips one of them.
type toggleSource interface {
	toggleRows(scope MCPToggleScope) []toggleRow
	toggleAt(i int, scope MCPToggleScope) Action
}

// toggleDialog is a scrolling list of on/off rows with a Local/Global scope switch.
//
// A click toggles the row it lands on or picks the scope it lands on, the
// wheel and the scrollbar scroll the rows without moving the cursor, and
// hover lightens the row under the pointer. The scrollbar's content is the
// painted rows.
type toggleDialog struct {
	toggleWindow
	scrollbar
	pointer hoverPointer
	// scopes are the painted scope radios, in scope order.
	scopes   [2]image.Rectangle
	com      *common.Common
	src      toggleSource
	title    string
	emptyMsg string
	width    int
	scope    MCPToggleScope
	help     help.Model
	keyMap   struct {
		UpDown key.Binding
		Up     key.Binding
		Down   key.Binding
		Toggle key.Binding
		Scope  key.Binding
		Close  key.Binding
	}
}

// init sets up d in place, so src can already reach d's fields.
func (d *toggleDialog) init(com *common.Common, src toggleSource, title, emptyMsg string) {
	*d = toggleDialog{
		toggleWindow: toggleWindow{maxRows: maxVisibleToggleRows},
		com:          com,
		src:          src,
		title:        title,
		emptyMsg:     emptyMsg,
	}
	d.help = help.New()
	d.help.Styles = com.Styles.DialogHelpStyles()
	d.keyMap.UpDown = upDownKey("choose")
	d.keyMap.Up = key.NewBinding(
		key.WithKeys("up", "k"),
		key.WithHelp("↑/k", "up"),
	)
	d.keyMap.Down = key.NewBinding(
		key.WithKeys("down", "j"),
		key.WithHelp("↓/j", "down"),
	)
	d.keyMap.Toggle = key.NewBinding(
		key.WithKeys("enter", " ", "space"),
		key.WithHelp("enter", "toggle"),
	)
	d.keyMap.Scope = key.NewBinding(
		key.WithKeys("tab"),
		key.WithHelp("tab", "switch scope"),
	)
	d.keyMap.Close = CloseKey
	d.syncKeys()
}

// syncKeys disables the row keys while there are no rows.
func (d *toggleDialog) syncKeys() {
	hasRows := len(d.src.toggleRows(d.scope)) > 0
	d.keyMap.Toggle.SetEnabled(hasRows)
	d.keyMap.UpDown.SetEnabled(hasRows)
	d.keyMap.Scope.SetEnabled(hasRows)
}

// Scope returns the selected toggle scope.
func (d *toggleDialog) Scope() MCPToggleScope {
	return d.scope
}

// HandlesHover implements HoverDialog: rows hover even when they all fit.
func (*toggleDialog) HandlesHover() bool { return true }

// HandleMsg implements Dialog.
func (d *toggleDialog) HandleMsg(msg tea.Msg) Action {
	count := len(d.src.toggleRows(d.scope))
	if action, handled := d.handleMouse(msg, count); handled {
		return action
	}
	msgKey, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return nil
	}
	switch {
	case key.Matches(msgKey, d.keyMap.Up):
		d.cursorUp(count)
	case key.Matches(msgKey, d.keyMap.Down):
		d.cursorDown(count)
	case key.Matches(msgKey, d.keyMap.Scope):
		if d.scope == MCPToggleScopeLocal {
			d.scope = MCPToggleScopeGlobal
		} else {
			d.scope = MCPToggleScopeLocal
		}
	case key.Matches(msgKey, d.keyMap.Toggle):
		if d.cursor < 0 || d.cursor >= count {
			return nil
		}
		return d.src.toggleAt(d.cursor, d.scope)
	case key.Matches(msgKey, d.keyMap.Close):
		return ActionClose{}
	}
	return nil
}

// handleMouse applies pointer input to count rows and reports whether it
// used msg.
func (d *toggleDialog) handleMouse(msg tea.Msg, count int) (Action, bool) {
	first, visible := d.span(count)
	clamp := func(offset int) int { return max(0, min(offset, count-visible)) }
	if next, scroll, handled := d.handleMsg(msg); handled {
		d.pointer.track(msg)
		if scroll {
			d.offset = clamp(next)
		}
		return nil, true
	}
	click := d.pointer.track(msg)
	switch msg := msg.(type) {
	case tea.KeyPressMsg, tea.PasteMsg, tea.BlurMsg, tea.FocusMsg, tea.WindowSizeMsg:
		d.forget()
	case common.CoalescedWheelMsg:
		if d.wheelOver(msg) {
			d.scrolled = true
			d.offset = clamp(first + int(msg.DeltaY))
		}
		return nil, true
	case tea.MouseClickMsg:
		if !click {
			return nil, true
		}
		for i, scope := range d.scopes {
			if d.pointer.at.In(scope) {
				d.forget()
				d.scope = MCPToggleScope(i)
				return nil, true
			}
		}
		if d.pointer.at.In(d.content) {
			d.cursor = first + d.pointer.at.Y - d.content.Min.Y
			return d.src.toggleAt(d.cursor, d.scope), true
		}
		return nil, true
	}
	return nil, false
}

// forget drops the painted rows and radios after input that can move
// them, so clicks wait for the next Draw.
func (d *toggleDialog) forget() {
	d.content, d.scopes = image.Rectangle{}, [2]image.Rectangle{}
}

// Draw implements Dialog.
func (d *toggleDialog) Draw(scr uv.Screen, area uv.Rectangle) *tea.Cursor {
	t := d.com.Styles
	rows := d.src.toggleRows(d.scope)
	d.width = max(0, min(d.requiredWidth(t, rows), area.Dx()-t.Dialog.View.GetHorizontalBorderSize()))
	var rc *RenderContext
	// After the wheel or the scrollbar scrolled the rows, the window stays
	// put until the next key.
	view := d.fit(len(rows), area.Dy(), !d.scrolled, func() string {
		rc = d.renderContext(rows)
		return rc.Render()
	})
	DrawCenter(scr, area, view)
	d.paintMouse(scr, rc, area, view, len(rows))
	return nil
}

// paintMouse draws the scrollbar and the hover over count rows that rc
// rendered as view and DrawCenter drew in area, and records where the rows
// and scope radios landed for the clicks that follow.
func (d *toggleDialog) paintMouse(scr uv.Screen, rc *RenderContext, area uv.Rectangle, view string, count int) {
	width, height := lipgloss.Size(view)
	bounds := common.CenterRect(area, min(width, area.Dx()), min(height, area.Dy()))
	frame, title := rc.ViewStyle, rc.TitleStyle
	x := bounds.Min.X + frame.GetMarginLeft() + frame.GetBorderLeftSize() + frame.GetPaddingLeft()
	y := bounds.Min.Y + frame.GetMarginTop() + frame.GetBorderTopSize() + frame.GetPaddingTop()
	innerWidth := rc.Width - frame.GetHorizontalFrameSize()

	// The title line ends with the radios when they fit beside the title.
	d.scopes = [2]image.Rectangle{}
	titleWidth := innerWidth - title.GetHorizontalFrameSize()
	if infoWidth := lipgloss.Width(rc.TitleInfo); lipgloss.Width(rc.Title)+1+infoWidth <= titleWidth {
		left := x + title.GetMarginLeft() + title.GetBorderLeftSize() + title.GetPaddingLeft() + titleWidth - infoWidth + 1
		top := y + title.GetMarginTop() + title.GetBorderTopSize() + title.GetPaddingTop()
		for i := range d.scopes {
			radio := lipgloss.Width(d.scopeRadio(rc.Styles, MCPToggleScope(i)))
			d.scopes[i] = image.Rect(left, top, left+radio, top+1).Intersect(bounds).Intersect(area)
			left += radio + 1
		}
	}

	// The rows follow the title, the gap and a blank line, and leave the
	// scrollbar column when they overflow.
	first, visible := d.span(count)
	top := y + titleContentHeight + title.GetVerticalFrameSize() + rc.Gap + 1
	rowsWidth := innerWidth
	if count > visible {
		rowsWidth -= scrollbarColumnWidth
	}
	d.content = image.Rectangle{}
	if count > 0 {
		d.content = image.Rect(x, top, x+rowsWidth, top+visible).Intersect(bounds).Intersect(area)
	}
	bar := image.Rect(x+innerWidth-1, top, x+innerWidth, top+visible).Intersect(bounds).Intersect(area)
	d.draw(rc.Styles, scr, bar, count, first)
	if d.pointer.blurred {
		d.forget()
		return
	}

	if at := d.pointer.at; d.pointer.shown && at.In(d.content) {
		row := image.Rect(d.content.Min.X, at.Y, d.content.Max.X, at.Y+1)
		common.PaintHover(scr, rc.Styles, row)
	}
}

// requiredWidth fits the widest row (mark, name, a space and status) on one line, plus row padding and the frame.
func (d *toggleDialog) requiredWidth(t *styles.Styles, rows []toggleRow) int {
	widest := minToggleDialogWidth
	for _, r := range rows {
		w := 2 + lipgloss.Width(r.name)
		if r.status != "" {
			w += 1 + lipgloss.Width(r.status)
		}
		widest = max(widest, w)
	}
	return widest + 2 + t.Dialog.View.GetHorizontalFrameSize()
}

func (d *toggleDialog) renderContext(rows []toggleRow) *RenderContext {
	t := d.com.Styles
	rc := NewRenderContext(t, d.width)
	rc.Title = d.title
	rc.TitleInfo = d.scopeRadioView(t)
	rc.AddPart(d.innerContent(rows))
	rc.Help = renderDialogHelp(t, &d.help, d, d.width-t.Dialog.View.GetHorizontalFrameSize())
	return rc
}

// scopeRadioView renders the Local/Global radio selector for the title line.
func (d *toggleDialog) scopeRadioView(t *styles.Styles) string {
	return " " + d.scopeRadio(t, MCPToggleScopeLocal) + " " + d.scopeRadio(t, MCPToggleScopeGlobal)
}

// scopeRadio renders the radio of scope s.
func (d *toggleDialog) scopeRadio(t *styles.Styles, s MCPToggleScope) string {
	bullet := t.Radio.Off
	if s == d.scope {
		bullet = t.Radio.On
	}
	return bullet.Render() + t.Radio.Label.Padding(0, 1).Render(s.String())
}

// innerContent renders the visible window of rows with a scrollbar, or the empty message.
func (d *toggleDialog) innerContent(rows []toggleRow) string {
	t := d.com.Styles
	innerWidth := d.width - t.Dialog.View.GetHorizontalFrameSize()
	if len(rows) == 0 {
		return toggleEmptyState(t, d.emptyMsg, innerWidth)
	}

	first, visible := d.span(len(rows))
	last := min(len(rows), first+visible)
	// Rows are padded one column each side; reserve the scrollbar column when scrolling.
	rowWidth := max(0, innerWidth-2)
	if len(rows) > visible {
		rowWidth = max(0, rowWidth-scrollbarColumnWidth)
	}

	lines := make([]string, 0, visible)
	for i := first; i < last; i++ {
		r := rows[i]
		name, status := fitToggleRow(r.name, r.status, rowWidth)
		gap := strings.Repeat(" ", max(1, rowWidth-2-lipgloss.Width(name)-lipgloss.Width(status)))
		if i == d.cursor {
			// Plain text: styled parts would reset the selection background mid-row.
			lines = append(lines, t.Dialog.SelectedItem.Render(r.plainMark+" "+name+gap+status))
			continue
		}
		line := r.mark + " " + t.Dialog.NormalItem.UnsetPadding().Render(name) + gap + r.statusStyle.Render(status)
		lines = append(lines, lipgloss.NewStyle().Padding(0, 1).Render(line))
	}
	// Draw paints the scrollbar into the column reserved beside the rows.
	return lipgloss.JoinVertical(lipgloss.Left, "", strings.Join(lines, "\n"), "")
}

// FullHelp implements help.KeyMap.
func (d *toggleDialog) FullHelp() [][]key.Binding {
	return [][]key.Binding{d.ShortHelp()}
}

// ShortHelp implements help.KeyMap.
func (d *toggleDialog) ShortHelp() []key.Binding {
	return dialogHelp(d.keyMap.Toggle, d.keyMap.Close, d.keyMap.UpDown, d.keyMap.Scope)
}
