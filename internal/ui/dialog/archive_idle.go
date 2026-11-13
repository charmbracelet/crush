package dialog

import (
	"fmt"
	"image"
	"slices"
	"strconv"
	"strings"
	"time"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/ui/common"
	uv "github.com/charmbracelet/ultraviolet"
)

// ArchiveIdleID identifies the bulk archive form.
const ArchiveIdleID = "archive_idle"

// ActionArchiveIdle submits a validated age and a fixed cutoff.
type ActionArchiveIdle struct {
	Age    ArchiveAge
	Before int64
}

type archiveFocus uint8

const (
	archiveAmount archiveFocus = iota
	archiveUnit
	archiveSubmit
	archiveCancel
)

// ArchiveIdle uses the standard inputs, radio styling, buttons, and footer.
type ArchiveIdle struct {
	com                    *common.Common
	amount, filter         textinput.Model
	unit                   ArchiveUnit
	focus                  archiveFocus
	pristine               bool
	help                   help.Model
	keys                   struct{ submit, next, adjust, close key.Binding }
	pointer                buttonPointer
	blurred                bool
	tooSmall               bool
	amountArea, filterArea image.Rectangle
	unitAreas              [4]image.Rectangle
	buttonAreas            [4]image.Rectangle // Decrement, increment, archive, cancel.
}

// NewArchiveIdle opens the approved form with a thirty-day threshold.
func NewArchiveIdle(com *common.Common) *ArchiveIdle {
	d := &ArchiveIdle{com: com, unit: ArchiveDays, pristine: true, help: help.New()}
	d.amount = textinput.New()
	d.amount.SetStyles(com.Styles.TextInput)
	d.amount.SetVirtualCursor(true)
	d.amount.Prompt = ""
	d.amount.CharLimit = 6
	d.amount.SetWidth(8)
	d.amount.SetValue("30")
	d.amount.CursorEnd()
	d.filter = textinput.New()
	d.filter.SetStyles(com.Styles.TextInput)
	d.filter.SetVirtualCursor(true)
	d.filter.Placeholder = "Type to filter units"
	d.filter.CharLimit = 16
	d.help.Styles = com.Styles.DialogHelpStyles()
	d.keys.submit = key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "archive"))
	d.keys.next = key.NewBinding(key.WithKeys("tab", "shift+tab"), key.WithHelp("tab", "next"))
	d.keys.adjust = key.NewBinding(key.WithKeys("up", "down"), key.WithHelp("↑/↓", "adjust"))
	d.keys.close = CloseKey
	d.setFocus(archiveAmount)
	return d
}

func (*ArchiveIdle) ID() string { return ArchiveIdleID }

// HandlesHover implements [HoverDialog].
func (*ArchiveIdle) HandlesHover() bool { return true }

func (d *ArchiveIdle) clearHitboxes() {
	d.amountArea = image.Rectangle{}
	d.filterArea = image.Rectangle{}
	d.unitAreas = [4]image.Rectangle{}
	d.buttonAreas = [4]image.Rectangle{}
	d.pointer.hits = nil
}

func (d *ArchiveIdle) ShortHelp() []key.Binding {
	return []key.Binding{d.keys.submit, d.keys.next, d.keys.adjust, d.keys.close}
}
func (d *ArchiveIdle) FullHelp() [][]key.Binding { return [][]key.Binding{d.ShortHelp()} }

func (d *ArchiveIdle) setFocus(focus archiveFocus) {
	d.focus = focus
	d.amount.Blur()
	d.filter.Blur()
	if focus == archiveAmount {
		d.amount.Focus()
	}
	if focus == archiveUnit {
		d.filter.Focus()
	}
}

func (d *ArchiveIdle) age() (ArchiveAge, bool) {
	amount, err := strconv.Atoi(d.amount.Value())
	return ArchiveAge{Amount: amount, Unit: d.unit}, err == nil && amount > 0 && amount <= 999999
}

func (d *ArchiveIdle) units() []ArchiveUnit {
	units := make([]ArchiveUnit, 0, 4)
	for unit := ArchiveHours; unit <= ArchiveMonths; unit++ {
		label := unit.label(2)
		if strings.Contains(label, strings.ToLower(d.filter.Value())) {
			units = append(units, unit)
		}
	}
	return units
}

func (d *ArchiveIdle) submit() Action {
	age, valid := d.age()
	if d.tooSmall || !valid || len(d.units()) == 0 {
		return nil
	}
	cutoff, err := age.Cutoff(time.Now())
	if err != nil {
		return nil
	}
	return ActionArchiveIdle{Age: age, Before: cutoff}
}

func (d *ArchiveIdle) adjust(delta int) {
	age, _ := d.age()
	d.amount.SetValue(strconv.Itoa(max(1, min(999999, age.Amount+delta))))
	d.amount.CursorEnd()
	d.pristine = false
}

func (d *ArchiveIdle) HandleMsg(msg tea.Msg) Action {
	d.pointer.track(msg)
	var cmd tea.Cmd
	switch msg := msg.(type) {
	case tea.BlurMsg:
		d.blurred = true
		d.clearHitboxes()
		return nil
	case tea.FocusMsg:
		d.blurred = false
		d.clearHitboxes()
		return nil
	case tea.WindowSizeMsg:
		d.clearHitboxes()
		return nil
	case tea.MouseClickMsg:
		if d.blurred || msg.Button != tea.MouseLeft {
			return nil
		}
		point := image.Pt(msg.X, msg.Y)
		if point.In(d.amountArea) {
			d.setFocus(archiveAmount)
		}
		if point.In(d.filterArea) {
			d.setFocus(archiveUnit)
		}
		for unit, area := range d.unitAreas {
			if point.In(area) {
				d.unit = ArchiveUnit(unit)
				d.setFocus(archiveUnit)
			}
		}
		// Buttons act on release; see [buttonPointer].
		d.pointer.press(msg.X, msg.Y)
	case tea.MouseReleaseMsg:
		switch d.pointer.release(msg.X, msg.Y) {
		case 0:
			d.adjust(-1)
		case 1:
			d.adjust(1)
		case 2:
			return d.submit()
		case 3:
			return ActionClose{}
		}
	case tea.KeyPressMsg:
		switch {
		case key.Matches(msg, d.keys.close):
			return ActionClose{}
		case key.Matches(msg, d.keys.submit):
			if d.focus == archiveCancel {
				return ActionClose{}
			}
			return d.submit()
		case key.Matches(msg, d.keys.next):
			delta := 1
			if msg.Mod.Contains(tea.ModShift) {
				delta = 3
			}
			d.setFocus(archiveFocus((int(d.focus) + delta) % 4))
			return nil
		case key.Matches(msg, d.keys.adjust):
			delta := 1
			if msg.Code == tea.KeyDown {
				delta = -1
			}
			if d.focus == archiveAmount {
				d.adjust(delta)
				return nil
			}
			if d.focus != archiveUnit {
				return nil
			}
			units := d.units()
			for i, unit := range units {
				if unit == d.unit {
					d.unit = units[(i-delta+len(units))%len(units)]
					break
				}
			}
			return nil
		}
		switch d.focus {
		case archiveAmount:
			if d.pristine && ((msg.Text != "" && strings.Trim(msg.Text, "0123456789") == "") || key.Matches(msg, d.amount.KeyMap.Paste)) {
				d.amount.SetValue("")
			}
			d.pristine = false
			d.amount, cmd = d.amount.Update(msg)
		case archiveUnit:
			d.filter, cmd = d.filter.Update(msg)
		}
	case tea.PasteMsg:
		switch d.focus {
		case archiveAmount:
			d.pristine = false
			value := strings.TrimSpace(msg.Content)
			if len(value) > 6 || strings.Trim(value, "0123456789") != "" {
				value = ""
			}
			d.amount.SetValue(value)
		case archiveUnit:
			d.filter, cmd = d.filter.Update(msg)
		}
	default:
		switch d.focus {
		case archiveAmount:
			d.amount, cmd = d.amount.Update(msg)
		case archiveUnit:
			d.filter, cmd = d.filter.Update(msg)
		}
	}
	if d.focus == archiveUnit {
		if units := d.units(); len(units) > 0 && !slices.Contains(units, d.unit) {
			d.unit = units[0]
		}
	}
	if cmd != nil {
		return ActionCmd{Cmd: cmd}
	}
	return nil
}

func (d *ArchiveIdle) Draw(scr uv.Screen, area uv.Rectangle) *tea.Cursor {
	t := d.com.Styles
	width := max(0, min(56, area.Dx()-t.Dialog.View.GetHorizontalBorderSize()))
	inner := max(0, width-t.Dialog.View.GetHorizontalFrameSize())
	rc := NewRenderContext(t, width)
	rc.Title = "Archive idle sessions…"
	age, valid := d.age()
	units := d.units()
	explanation := "Enter a positive whole number."
	if valid && len(units) == 0 {
		explanation = "Choose a matching time unit."
	} else if valid {
		explanation = fmt.Sprintf("Archive sessions whose last activity was more than %s ago.", age)
	}
	rc.AddPart(t.Dialog.NormalItem.Width(inner).Render("\n" + explanation + "\n"))
	amountY := 1 + t.Dialog.Title.GetVerticalFrameSize() + lipgloss.Height(rc.Parts[0])
	buttonOpts := [4]common.ButtonOpts{
		{Text: "−", Padding: 1, UnderlineIndex: -1},
		{Text: "+", Padding: 1, UnderlineIndex: -1},
		{Text: "Archive", Selected: d.focus == archiveSubmit, Padding: 2, UnderlineIndex: -1},
		{Text: "Cancel", Selected: d.focus == archiveCancel, Padding: 2, UnderlineIndex: -1},
	}
	minus := common.Button(t, buttonOpts[0])
	plus := common.Button(t, buttonOpts[1])
	prefix := "Age   " + d.amount.View() + "  "
	rc.AddPart(t.Dialog.NormalItem.Width(inner).Render(prefix + minus + " " + plus))
	filterY := amountY + lipgloss.Height(rc.Parts[1])
	sizeDialogInput(t, &d.filter, inner)
	rc.AddPart(t.Dialog.InputPrompt.Render(d.filter.View()))
	unitsY := filterY + lipgloss.Height(rc.Parts[2])
	rows := make([]string, 0, 4)
	for _, unit := range units {
		label := unit.label(age.Amount)
		mark, style := "○ ", t.Dialog.NormalItem
		if unit == d.unit {
			mark = "● "
			if d.focus == archiveUnit {
				style = t.Dialog.SelectedItem
			}
		}
		rows = append(rows, style.Width(inner).Render(mark+label))
	}
	if len(rows) == 0 {
		rows = append(rows, t.Dialog.NormalItem.Width(inner).Render("No matching units"))
	}
	for len(rows) < 4 {
		rows = append(rows, t.Dialog.NormalItem.Width(inner).Render(""))
	}
	rc.AddPart(strings.Join(rows, "\n"))
	rc.AddPart(" ")
	archive := common.Button(t, buttonOpts[2])
	cancel := common.Button(t, buttonOpts[3])
	buttons := archive + "  " + cancel
	rc.AddPart(t.Dialog.NormalItem.Width(inner).Align(lipgloss.Right).Render(buttons))
	rc.AddPart(" ")
	rc.Help = renderDialogHelp(t, &d.help, d, inner)
	view := rc.Render()
	d.clearHitboxes()
	if lipgloss.Height(view) > area.Dy() || inner < 28 {
		d.tooSmall = true
		view = t.Dialog.View.Width(width).Render("Enlarge the terminal to archive sessions.")
		DrawCenterCursor(scr, area, view, nil)
		return nil
	}
	d.tooSmall = false
	box := common.CenterRect(area, lipgloss.Width(view), lipgloss.Height(view))
	x := box.Min.X + t.Dialog.View.GetBorderLeftSize() + t.Dialog.View.GetPaddingLeft()
	y := box.Min.Y + t.Dialog.View.GetBorderTopSize() + t.Dialog.View.GetPaddingTop()
	amountX := x + t.Dialog.NormalItem.GetPaddingLeft()
	d.amountArea = image.Rect(amountX, y+amountY, amountX+lipgloss.Width(prefix), y+amountY+1)
	d.filterArea = image.Rect(x, y+filterY, x+inner, y+unitsY)
	for i, unit := range units {
		d.unitAreas[unit] = image.Rect(x, y+unitsY+i, x+inner, y+unitsY+i+1)
	}
	stepX := amountX + lipgloss.Width(prefix)
	d.buttonAreas[0] = image.Rect(stepX, y+amountY, stepX+lipgloss.Width(minus), y+amountY+1)
	d.buttonAreas[1] = d.buttonAreas[0].Add(image.Pt(lipgloss.Width(minus)+1, 0))
	buttonX := x + inner - t.Dialog.NormalItem.GetPaddingRight() - lipgloss.Width(buttons)
	buttonY := y + unitsY + 5
	d.buttonAreas[2] = image.Rect(buttonX, buttonY, buttonX+lipgloss.Width(archive), buttonY+1)
	d.buttonAreas[3] = image.Rect(buttonX+lipgloss.Width(archive)+2, buttonY, buttonX+lipgloss.Width(buttons), buttonY+1)
	layers := make([]*lipgloss.Layer, len(d.buttonAreas))
	for i, rect := range d.buttonAreas {
		layers[i] = lipgloss.NewLayer(strings.Repeat(" ", rect.Dx())).X(rect.Min.X).Y(rect.Min.Y).ID(fmt.Sprintf("btn_%d", i))
	}
	d.pointer.hits = lipgloss.NewCompositor(layers...)
	DrawCenterCursor(scr, area, view, nil)
	if d.blurred {
		d.clearHitboxes()
		return nil
	}
	if d.pointer.shown {
		for i, rect := range d.buttonAreas {
			if d.pointer.at.In(rect) {
				hovered := buttonOpts[i]
				hovered.Hovered = true
				uv.NewStyledString(common.Button(t, hovered)).Draw(scr, rect.Intersect(box))
				return nil
			}
		}
		for _, unit := range units {
			if rect := d.unitAreas[unit]; d.pointer.at.In(rect) {
				common.PaintHover(scr, t, rect)
				return nil
			}
		}
	}
	return nil
}
