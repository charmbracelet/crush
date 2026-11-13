package dialog

import (
	"fmt"
	"image"
	"strings"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

const (
	ThemeEditorID              = "theme_editor"
	themeEditorDialogMaxWidth  = 74
	themeEditorDialogMaxHeight = 24
)

type paletteSlot struct {
	name string
	get  func(styles.Palette) string
	set  func(*styles.Palette, string)
}

// ThemeEditor edits a theme palette with live preview. name is the theme
// being edited (the key under which it is stored); base is the built-in
// theme its palette is derived from.
type ThemeEditor struct {
	scrollbar
	com     *common.Common
	help    help.Model
	input   textinput.Model
	name    string
	base    string
	palette styles.Palette
	slots   []paletteSlot
	index   int
	scroll  int
	invalid bool

	bodyArea image.Rectangle
	pointer  hoverPointer
	blurred  bool

	keyMap struct {
		Save     key.Binding
		Next     key.Binding
		Previous key.Binding
		Close    key.Binding
	}
}

var _ Dialog = (*ThemeEditor)(nil)

// NewThemeEditor creates an editor for the given theme. When themeName is
// empty the currently active theme is edited.
func NewThemeEditor(com *common.Common, themeName string) *ThemeEditor {
	ed := &ThemeEditor{com: com, name: themeName, base: "charmtone-panther", slots: newPaletteSlots()}

	h := help.New()
	h.Styles = com.Styles.DialogHelpStyles()
	ed.help = h

	ed.input = textinput.New()
	ed.input.SetVirtualCursor(false)
	ed.input.SetStyles(com.Styles.TextInput)
	ed.input.Prompt = ""
	ed.input.Focus()

	ed.keyMap.Save = key.NewBinding(key.WithKeys("enter", "ctrl+s"), key.WithHelp("enter", "save"))
	ed.keyMap.Next = key.NewBinding(key.WithKeys("down", "ctrl+n", "tab"), key.WithHelp("↓", "next"))
	ed.keyMap.Previous = key.NewBinding(key.WithKeys("up", "ctrl+p", "shift+tab"), key.WithHelp("↑", "previous"))
	// Esc reverts the palette edits, so it cancels rather than exits.
	ed.keyMap.Close = cancelKey

	ed.loadTheme()
	ed.syncInput()
	return ed
}

func (ed *ThemeEditor) ID() string {
	return ThemeEditorID
}

func (ed *ThemeEditor) HandleMsg(msg tea.Msg) Action {
	if wheel, ok := msg.(common.CoalescedWheelMsg); ok && !ed.wheelOver(wheel) {
		return nil
	}
	ed.pointer.track(msg)
	switch msg.(type) {
	case tea.BlurMsg:
		ed.blurred = true
	case tea.FocusMsg:
		ed.blurred = false
	}
	switch msg.(type) {
	case tea.BlurMsg, tea.FocusMsg, tea.WindowSizeMsg, tea.KeyPressMsg, tea.PasteMsg, common.CoalescedWheelMsg:
		ed.bodyArea = image.Rectangle{}
	}
	if offset, scroll, handled := ed.handleMsg(msg); handled {
		if scroll {
			ed.scroll = offset
			ed.bodyArea = image.Rectangle{}
		}
		return nil
	}
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		switch {
		case key.Matches(msg, ed.keyMap.Close):
			return ActionRevertThemePalette{}
		case key.Matches(msg, ed.keyMap.Save):
			ed.applyInput()
			if ed.invalid {
				return nil
			}
			return ActionSaveThemePalette{Name: ed.name, Base: ed.base, Palette: ed.palette}
		case key.Matches(msg, ed.keyMap.Previous):
			ed.applyInput()
			if ed.index == 0 {
				ed.index = len(ed.slots) - 1
			} else {
				ed.index--
			}
			ed.syncInput()
			ed.keepSelectedVisible(0)
			return ActionPreviewThemePalette{Base: ed.base, Palette: ed.palette}
		case key.Matches(msg, ed.keyMap.Next):
			ed.applyInput()
			ed.index = (ed.index + 1) % len(ed.slots)
			ed.syncInput()
			ed.keepSelectedVisible(0)
			return ActionPreviewThemePalette{Base: ed.base, Palette: ed.palette}
		default:
			ed.input, _ = ed.input.Update(msg)
			ed.applyInput()
			return ActionPreviewThemePalette{Base: ed.base, Palette: ed.palette}
		}
	case common.CoalescedWheelMsg:
		if msg.DeltaY != 0 && ed.geometry.Height > 0 && ed.wheelOver(msg) {
			maxScroll := max(0, len(ed.slots)-ed.geometry.Height)
			ed.scroll = min(max(0, ed.scroll+int(msg.DeltaY)), maxScroll)
			ed.scrolled = true
		}
	case tea.MouseClickMsg:
		if msg.Button != tea.MouseLeft {
			return nil
		}
		index := ed.slotIndexAt(image.Pt(msg.X, msg.Y))
		if index < 0 || index == ed.index {
			return nil
		}
		ed.applyInput()
		// Keep invalid drafts visible until the user fixes them.
		if ed.invalid {
			return nil
		}
		ed.index = index
		ed.syncInput()
		return ActionPreviewThemePalette{Base: ed.base, Palette: ed.palette}
	}
	return nil
}

// HandlesHover requests motion reports even when every slot fits.
func (ed *ThemeEditor) HandlesHover() bool { return true }

func (ed *ThemeEditor) slotIndexAt(point image.Point) int {
	if !point.In(ed.bodyArea) {
		return -1
	}
	index := ed.scroll + point.Y - ed.bodyArea.Min.Y
	if index >= len(ed.slots) {
		return -1
	}
	return index
}

func (ed *ThemeEditor) Cursor() *tea.Cursor {
	return ed.input.Cursor()
}

func (ed *ThemeEditor) Draw(scr uv.Screen, area uv.Rectangle) *tea.Cursor {
	t := ed.com.Styles
	width := max(0, min(themeEditorDialogMaxWidth, area.Dx()))
	height := max(0, min(themeEditorDialogMaxHeight, area.Dy()))
	innerWidth := width - t.Dialog.View.GetHorizontalFrameSize()
	rc := NewRenderContext(t, width)
	rc.Title = fmt.Sprintf("Edit Theme: %s", ed.name)
	rc.Gap = 1
	rc.Help = renderDialogHelp(t, &ed.help, ed, innerWidth)
	listHeight := max(1, height-rc.ChromeHeight())
	if !ed.scrolled {
		ed.keepSelectedVisible(listHeight)
	}
	ed.scroll = min(ed.scroll, max(0, len(ed.slots)-listHeight))

	// Reserve the scrollbar column only when the slots overflow, so the
	// scrollbar sits against the border like in the other pickers.
	scrollbarWidth := 0
	if len(ed.slots) > listHeight {
		scrollbarWidth = 1
	}
	listWidth := max(0, innerWidth-scrollbarWidth)
	// Each slot is one line: the name column, the swatch and the value.
	// On a narrow screen the name column shrinks so the value keeps
	// some room.
	textWidth := max(0, listWidth-t.Dialog.NormalItem.GetHorizontalFrameSize())
	nameWidth := themeEditorNameWidth(textWidth)
	inputPrefixWidth := lipgloss.Width(themeEditorLabel("", nameWidth, styles.ColorSwatchIcon))
	inputWidth := textWidth - inputPrefixWidth - themeEditorCursorWidth
	ed.input.SetWidth(max(1, inputWidth))

	listView := t.Dialog.List.MarginBottom(0).Height(listHeight).Render(ed.renderSlots(listWidth, listHeight, nameWidth))
	listView = ed.join(t, listView, listHeight, len(ed.slots), listHeight, ed.scroll)
	rc.AddPart(listView)

	view := rc.Render()
	rc.placeScrollbar(&ed.scrollbar, area, view)
	x := ed.position.X - lipgloss.Width(listView) + 1
	x += t.Dialog.List.GetMarginLeft() + t.Dialog.List.GetBorderLeftSize() + t.Dialog.List.GetPaddingLeft()
	y := ed.position.Y + t.Dialog.List.GetMarginTop() + t.Dialog.List.GetBorderTopSize() + t.Dialog.List.GetPaddingTop()
	viewWidth, viewHeight := lipgloss.Size(view)
	visible := common.CenterRect(area, min(viewWidth, area.Dx()), min(viewHeight, area.Dy()))
	ed.bodyArea = image.Rect(x, y, x+listWidth, y+min(listHeight, len(ed.slots)-ed.scroll)).Intersect(visible)
	if ed.blurred || listWidth <= t.Dialog.NormalItem.GetHorizontalFrameSize() || t.Dialog.NormalItem.GetVerticalFrameSize() != 0 {
		ed.bodyArea = image.Rectangle{}
	}
	ed.content = ed.bodyArea

	// Position cursor at the inline input within the selected slot.
	cur := ed.Cursor()
	if ed.index < ed.scroll || ed.index >= ed.scroll+listHeight {
		cur = nil
	}
	if cur != nil {
		selectedRow := ed.index - ed.scroll
		cur.Y += t.Dialog.View.GetBorderTopSize() +
			t.Dialog.View.GetPaddingTop() +
			t.Dialog.View.GetMarginTop() +
			titleContentHeight +
			rc.Gap +
			t.Dialog.List.GetBorderTopSize() +
			t.Dialog.List.GetPaddingTop() +
			t.Dialog.List.GetMarginTop() +
			selectedRow
		cur.X += t.Dialog.View.GetBorderLeftSize() +
			t.Dialog.View.GetPaddingLeft() +
			t.Dialog.View.GetMarginLeft() +
			t.Dialog.List.GetBorderLeftSize() +
			t.Dialog.List.GetPaddingLeft() +
			t.Dialog.List.GetMarginLeft() +
			t.Dialog.NormalItem.GetBorderLeftSize() +
			t.Dialog.NormalItem.GetPaddingLeft() +
			t.Dialog.NormalItem.GetMarginLeft() +
			inputPrefixWidth
	}

	DrawCenterCursor(scr, area, view, cur)
	if cur != nil {
		// A slot line is cut to the list width, so keep the cursor on
		// screen even when the input has no room left.
		cur.X = max(area.Min.X, min(cur.X, area.Max.X-1))
	}
	if index := ed.slotIndexAt(ed.pointer.at); ed.pointer.shown && index >= 0 {
		row := image.Rect(ed.bodyArea.Min.X, ed.pointer.at.Y, ed.bodyArea.Max.X, ed.pointer.at.Y+1)
		common.PaintHover(scr, t, row)
	}
	return cur
}

const (
	// themeEditorNameMaxWidth is the widest the slot name column gets.
	themeEditorNameMaxWidth = 22
	// themeEditorValueMinWidth is the room the value keeps beside the
	// name column before the column shrinks.
	themeEditorValueMinWidth = 8
	// themeEditorCursorWidth is the cell the input cursor takes past
	// the end of its text.
	themeEditorCursorWidth = 1
)

// themeEditorNameWidth is the slot name column's width for slot lines
// textWidth cells wide.
func themeEditorNameWidth(textWidth int) int {
	prefix := lipgloss.Width(themeEditorLabel("", 0, styles.ColorSwatchIcon))
	return max(1, min(themeEditorNameMaxWidth, textWidth-prefix-themeEditorValueMinWidth))
}

// themeEditorLabel is a slot line up to its value: the name padded or
// cut to nameWidth, then the swatch.
func themeEditorLabel(name string, nameWidth int, swatch string) string {
	if ansi.StringWidth(name) > nameWidth {
		name = ansi.Truncate(name, nameWidth, "…")
	}
	return name + strings.Repeat(" ", max(0, nameWidth-ansi.StringWidth(name))) + " " + swatch + " "
}

func (ed *ThemeEditor) ShortHelp() []key.Binding {
	return dialogHelp(ed.keyMap.Save, ed.keyMap.Close, ed.keyMap.Previous, ed.keyMap.Next)
}

func (ed *ThemeEditor) FullHelp() [][]key.Binding {
	return [][]key.Binding{{ed.keyMap.Previous, ed.keyMap.Next, ed.keyMap.Save, ed.keyMap.Close}}
}

func (ed *ThemeEditor) loadTheme() {
	cfg := ed.com.Config()
	if cfg == nil || cfg.Options == nil || cfg.Options.TUI == nil {
		if ed.name == "" {
			ed.name = "charmtone-panther"
		}
		ed.loadBuiltin(ed.name)
		return
	}
	// Fall back to the active theme when no specific theme was requested.
	if ed.name == "" {
		ed.name = cfg.Options.TUI.ActiveTheme
	}
	if ed.name == "" {
		ed.name = "charmtone-panther"
	}

	// Check for a user theme file first.
	if path, err := styles.FindThemeFile(ed.name); err == nil {
		if tf, terr := styles.LoadThemeFile(path); terr == nil {
			base := tf.Base
			if base == "" {
				base = "charmtone-panther"
			}
			merged, merr := styles.MergePalette(base, tf.Palette)
			if merr == nil {
				ed.base = base
				ed.palette = merged
				return
			}
		}
	}

	ed.loadBuiltin(ed.name)
}

func (ed *ThemeEditor) loadBuiltin(name string) {
	p, err := styles.ThemePalette(name)
	if err != nil {
		name = "charmtone-panther"
		p, _ = styles.ThemePalette(name)
	}
	ed.base = name
	ed.palette = p
}

func (ed *ThemeEditor) selectedSlot() paletteSlot {
	return ed.slots[ed.index]
}

func (ed *ThemeEditor) applyInput() {
	raw := strings.TrimSpace(ed.input.Value())
	if raw == "" {
		ed.invalid = false
		return
	}
	resolved := styles.ParseColor(raw)
	if resolved == "" {
		// Keep the existing color but flag the input so the user gets
		// feedback instead of the value being silently dropped.
		ed.invalid = true
		return
	}
	ed.invalid = false
	ed.selectedSlot().set(&ed.palette, resolved)
}

func (ed *ThemeEditor) syncInput() {
	ed.invalid = false
	ed.input.SetValue(ed.selectedSlot().get(ed.palette))
	ed.input.CursorEnd()
}

func (ed *ThemeEditor) keepSelectedVisible(height int) {
	if height <= 0 {
		height = themeEditorDialogMaxHeight
	}
	if ed.index < ed.scroll {
		ed.scroll = ed.index
	}
	if ed.index >= ed.scroll+height {
		ed.scroll = ed.index - height + 1
	}
	// A taller window must not stay scrolled past the last slot.
	ed.scroll = max(0, min(ed.scroll, len(ed.slots)-height))
}

func (ed *ThemeEditor) renderSlots(width, height, nameWidth int) string {
	item := ed.com.Styles.Dialog.NormalItem
	textWidth := max(0, width-item.GetHorizontalFrameSize())
	end := min(len(ed.slots), ed.scroll+height)
	lines := make([]string, 0, end-ed.scroll)
	for i := ed.scroll; i < end; i++ {
		slot := ed.slots[i]
		selected := i == ed.index

		var swatch string
		{
			value := slot.get(ed.palette)
			colorStr := styles.ColorString(value)
			swatchColor := colorStr
			if selected && ed.invalid {
				// Signal that the typed value is not a valid color and
				// will not be applied, rather than dropping it silently.
				swatchColor = styles.ColorString(ed.palette.Error)
			}
			swatch = lipgloss.NewStyle().Foreground(lipgloss.Color(swatchColor)).Render(styles.ColorSwatchIcon)
		}

		rowStyle := ed.com.Styles.DialogItemStyle(selected, false, false).Width(width)
		label := themeEditorLabel(slot.name, nameWidth, swatch)
		if selected {
			// Render input inline at the value position.
			inputStyles := ed.com.Styles.TextInput
			inputStyles.Focused.Text = inputStyles.Focused.Text.
				Foreground(rowStyle.GetForeground()).Background(rowStyle.GetBackground())
			inputStyles.Blurred.Text = inputStyles.Blurred.Text.
				Foreground(rowStyle.GetForeground()).Background(rowStyle.GetBackground())
			ed.input.SetStyles(inputStyles)
			label += ed.input.View()
		} else {
			label += slot.get(ed.palette)
		}
		// Cut rather than wrap, so each slot stays one line.
		lines = append(lines, rowStyle.Render(ansi.Truncate(label, textWidth, "")))
	}
	return strings.Join(lines, "\n")
}

func newPaletteSlots() []paletteSlot {
	fields := styles.PaletteFields()
	slots := make([]paletteSlot, len(fields))
	for i, f := range fields {
		slots[i] = paletteSlot{name: f.Name, get: f.Get, set: f.Set}
	}
	return slots
}

var _ help.KeyMap = (*ThemeEditor)(nil)
