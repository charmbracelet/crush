package dialog

import (
	"image"
	"strings"
	"time"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/sahilm/fuzzy"

	"github.com/charmbracelet/crush/internal/event"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/list"
	"github.com/charmbracelet/crush/internal/ui/styles"
)

// ProvidersID identifies the first-run provider picker.
const ProvidersID = "providers"

// ProviderChoice is one provider and its sign-in hints, in display order.
type ProviderChoice struct {
	ID, Name, Hint, ShortHint string
	Aliases                   []string
	Found                     bool
}

// ActionChooseProvider asks the UI to connect to the selected provider.
type ActionChooseProvider struct{ ID string }

// Providers presents the featured and remaining providers in a single list.
type Providers struct {
	com      *common.Common
	input    textinput.Model
	help     help.Model
	list     *list.List
	listArea image.Rectangle
	items    []list.Item
	errMsg   string
	status   string

	lastClickID   string
	lastClickTime time.Time
}

// NewProviders creates the first-run picker with the filter focused.
// Two nil slices leave it loading until the first SetChoices call.
func NewProviders(com *common.Common, featured, more []ProviderChoice) *Providers {
	p := &Providers{com: com, input: textinput.New(), help: help.New(), list: list.NewList()}
	p.input.SetVirtualCursor(false)
	p.input.Placeholder = "Find a provider…"
	p.input.Focus()
	p.list.RegisterRenderCallback(list.FocusedRenderCallback(p.list))
	p.list.Focus()
	p.RefreshStyles()
	if featured != nil || more != nil {
		p.SetChoices(featured, more)
	}
	return p
}

// ID implements [Dialog].
func (p *Providers) ID() string { return ProvidersID }

// SetStatus shows progress while a connection is being established.
func (p *Providers) SetStatus(message string) {
	p.status, p.errMsg = message, ""
}

// SetError replaces the prompt until the next keypress, or until the
// catalog refreshes if there are no providers to choose from.
func (p *Providers) SetError(message string) { p.status, p.errMsg = "", message }

// Pick describes a row in the filtered list. Separators and blank lines
// don't affect its position. Only record whether a filter was used.
func (p *Providers) Pick(id string) event.ProviderPick {
	pick := event.ProviderPick{Searched: strings.TrimSpace(p.input.Value()) != ""}
	for i := range p.list.Len() {
		row, ok := p.list.ItemAt(i).(*providerItem)
		if !ok {
			continue
		}
		pick.Position++
		if row.choice.ID == id {
			pick.Found = row.choice.Found
			return pick
		}
	}
	return event.ProviderPick{}
}

// RefreshStyles implements [StyleRefresher].
func (p *Providers) RefreshStyles() {
	p.help.Styles = p.com.Styles.DialogHelpStyles()
	p.input.SetStyles(p.com.Styles.TextInput)
	refreshItems(p.items)
}

// SetChoices refreshes the catalog without losing the filter or selection.
func (p *Providers) SetChoices(featured, more []ProviderChoice) {
	var selectedID string
	if row, ok := p.list.SelectedItem().(*providerItem); ok {
		selectedID = row.choice.ID
	}
	if len(p.items) == 0 {
		p.errMsg = ""
	}
	p.items = make([]list.Item, 0, len(featured)+len(more)+3)
	add := func(choices []ProviderChoice) {
		for _, c := range choices {
			p.items = append(p.items, &providerItem{
				pickerRow: newPickerRow(), t: p.com.Styles, choice: c,
				search: strings.ToLower(c.Name + " " + c.ID + " " + strings.Join(c.Aliases, " ")),
			})
		}
	}
	add(featured)
	if len(featured) > 0 && len(more) > 0 {
		p.items = append(p.items, list.NewSpacerItem(1),
			&providerDivider{Versioned: list.NewVersioned(), t: p.com.Styles},
			list.NewSpacerItem(1))
	}
	add(more)
	p.filter(selectedID)
}

func (p *Providers) filter(selectedID string) {
	query := strings.ToLower(strings.TrimSpace(p.input.Value()))
	rows := make([]list.Item, 0, len(p.items))
	selected := 0
	for _, item := range p.items {
		row, ok := item.(*providerItem)
		if query != "" && (!ok || !strings.Contains(row.search, query)) {
			continue
		}
		if ok {
			if row.choice.ID == selectedID {
				selected = len(rows)
			}
			// Alias matches belong in the results without underlining an
			// unrelated part of the displayed name.
			var match fuzzy.Match
			if start := strings.Index(strings.ToLower(row.choice.Name), query); start >= 0 {
				for i := range query {
					match.MatchedIndexes = append(match.MatchedIndexes, start+i)
				}
			}
			row.SetMatch(match)
		}
		rows = append(rows, item)
	}
	p.list.SetItems(rows...)
	p.list.SetSelected(selected)
	if selected == 0 {
		p.list.ScrollToTop()
	} else {
		p.list.ScrollToSelected()
	}
}

// Move past section headers and their blank lines in either direction.
func (p *Providers) move(delta int) {
	n := p.list.Len()
	if n == 0 {
		return
	}
	i := p.list.Selected() + delta
	if delta == -1 || delta == 1 {
		i = (i + n) % n
	}
	i = max(0, min(i, n-1))
	for i >= 0 && i < n {
		if _, ok := p.list.ItemAt(i).(*providerItem); ok {
			p.list.SetSelected(i)
			p.list.ScrollToSelected()
			return
		}
		if delta < 0 {
			i--
		} else {
			i++
		}
	}
}

func (p *Providers) resetInteraction() {
	p.lastClickID = ""
	if len(p.items) > 0 {
		p.errMsg = ""
	}
}

// HandleMsg implements [Dialog].
func (p *Providers) HandleMsg(msg tea.Msg) Action {
	switch msg := msg.(type) {
	case tea.MouseClickMsg:
		return p.click(msg)
	case common.CoalescedWheelMsg:
		if image.Pt(msg.Mouse.X, msg.Mouse.Y).In(p.listArea) {
			p.lastClickID = ""
			p.list.ScrollBy(int(msg.DeltaY))
		}
		return nil
	case tea.KeyPressMsg:
		p.resetInteraction()
		switch msg.String() {
		case "up", "ctrl+p":
			p.move(-1)
			return nil
		case "down", "ctrl+n":
			p.move(1)
			return nil
		case "pgup":
			p.move(-max(1, p.list.Height()-1))
			return nil
		case "pgdown":
			p.move(max(1, p.list.Height()-1))
			return nil
		case "enter", "ctrl+y":
			if row, ok := p.list.SelectedItem().(*providerItem); ok {
				return ActionChooseProvider{ID: row.choice.ID}
			}
			return nil
		case "esc", "alt+esc":
			if p.input.Value() != "" {
				p.input.Reset()
				p.filter("")
			}
			return nil
		}
	}
	before := p.input.Value()
	var cmd tea.Cmd
	p.input, cmd = p.input.Update(msg)
	if p.input.Value() != before {
		p.resetInteraction()
		p.filter("")
	}
	if cmd != nil {
		return ActionCmd{cmd}
	}
	return nil
}

func (p *Providers) click(msg tea.MouseClickMsg) Action {
	previous := p.lastClickID
	p.lastClickID = ""
	point := image.Pt(msg.X, msg.Y)
	if msg.Button != tea.MouseLeft || !point.In(p.listArea) {
		return nil
	}
	local := point.Sub(p.listArea.Min)
	if local.X >= p.list.Width() {
		return nil
	}
	i, _ := p.list.ItemIndexAtPosition(local.X, local.Y)
	row, ok := p.list.ItemAt(i).(*providerItem)
	if !ok {
		return nil
	}
	p.list.SetSelected(i)
	p.errMsg = ""
	if previous == row.choice.ID && time.Since(p.lastClickTime) <= sessionDoubleClickThreshold {
		return ActionChooseProvider{ID: row.choice.ID}
	}
	p.lastClickID, p.lastClickTime = row.choice.ID, time.Now()
	return nil
}

// Draw implements [Dialog].
func (p *Providers) Draw(scr uv.Screen, area uv.Rectangle) *tea.Cursor {
	f := newPickerFrameForStep(p.com.Styles, area, defaultModelsDialogMaxWidth, defaultDialogHeight, &p.input, &p.help, p, true)
	var cur *tea.Cursor
	title := "To start, let’s choose a provider."
	if p.status != "" {
		title = p.status
	}
	empty := "No matching providers."
	switch {
	case len(p.items) == 0 && p.errMsg != "":
		empty = ""
	case p.items == nil:
		empty = "Loading providers…"
	case len(p.items) == 0:
		empty = "No providers available."
	}
	p.listArea, cur = f.drawOnboarding(scr, area, p.list, title, p.errMsg, empty)
	if p.status != "" {
		return nil
	}
	return cur
}

// drawOnboarding keeps the provider and account model pickers aligned.
func (f *pickerFrame) drawOnboarding(scr uv.Screen, area uv.Rectangle, rows *list.List, title, errMsg, empty string) (image.Rectangle, *tea.Cursor) {
	t := f.Styles
	// The caller reserves the last row of the terminal. Leave one row
	// above the logo and at least one item visible on short screens.
	f.height = max(6, area.Dy()-1-onboardingLogoHeight-onboardingTopGap(area.Dy()+1))
	style := t.Dialog.PrimaryText
	if errMsg != "" {
		title = strings.Join(strings.Fields(errMsg), " ")
		style = style.Foreground(t.Dialog.TitleError.GetForeground())
	}
	f.AddPart(style.Render(ansi.Truncate(title, max(0, f.innerWidth-style.GetHorizontalFrameSize()), "…")))
	f.addInput()
	oldHeight := rows.Height()
	f.addList(rows, rows.Len() == 0, empty, func(int) {
		if oldHeight != rows.Height() {
			rows.ScrollToSelected()
		}
	})
	view := f.Render()
	cur := adjustOnboardingInputCursor(t, InputCursor(t, f.input.Cursor()))
	DrawOnboardingCursor(scr, area, view, cur)
	return f.listArea(area, view), cur
}

// ShortHelp implements [help.KeyMap].
func (p *Providers) ShortHelp() []key.Binding {
	if p.status != "" {
		return nil
	}
	bindings := []key.Binding{
		key.NewBinding(key.WithKeys("enter", "ctrl+y"), key.WithHelp("enter", "confirm")),
		upDownKey("choose"),
	}
	if p.input.Value() != "" {
		bindings = append(bindings, escKey("clear"))
	}
	return bindings
}

// FullHelp implements [help.KeyMap].
func (p *Providers) FullHelp() [][]key.Binding { return [][]key.Binding{p.ShortHelp()} }

type providerItem struct {
	pickerRow
	t      *styles.Styles
	choice ProviderChoice
	search string
}

type providerDivider struct {
	*list.Versioned
	t *styles.Styles
}

func (d *providerDivider) RefreshStyles() { d.Bump() }

func (d *providerDivider) Render(width int) string {
	width = max(0, width-d.t.Dialog.NormalItem.GetPaddingRight())
	return common.Section(d.t, ansi.Truncate(" More Providers ", width, "…"), width)
}

// Render keeps hints in a common column, using shorter copy as space runs out.
func (r *providerItem) Render(width int) string {
	t := defaultListItemStyles(r.t)
	inner := max(0, width-t.ItemBlurred.GetHorizontalFrameSize())
	col := min(22, max(18, inner/2))
	hint := r.choice.Hint
	if ansi.StringWidth(hint) > inner-col && r.choice.ShortHint != "" {
		hint = r.choice.ShortHint
	}
	name := r.choice.Name
	if hint != "" && inner-col >= 5 {
		name = ansi.Truncate(name, col-2, "…")
		name += strings.Repeat(" ", col-ansi.StringWidth(name))
		hint = ansi.Truncate(hint, inner-col, "…")
		if !r.focused {
			style := t.InfoTextBlurred
			if r.choice.Found {
				style = r.t.Dialog.TitleAccent.Bold(false)
			}
			hint = style.Render(hint)
		}
		name += hint
	}
	return r.render(t, name, "", width)
}
