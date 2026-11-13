package dialog

import (
	"cmp"
	"errors"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/list"
	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
)

const (
	// ReasoningID is the identifier for the reasoning effort dialog.
	ReasoningID              = "reasoning"
	reasoningDialogMaxWidth  = 50
	reasoningDialogMinHeight = 8
	reasoningDialogMaxHeight = 16
)

// Reasoning represents a dialog for selecting reasoning effort.
type Reasoning struct {
	scrollbar
	mouse listMouse
	com   *common.Common
	help  help.Model
	list  *list.FilterableList
	input textinput.Model

	keyMap struct {
		Select   key.Binding
		Next     key.Binding
		Previous key.Binding
		UpDown   key.Binding
		Close    key.Binding
	}
}

// ReasoningItem represents a reasoning effort list item.
type ReasoningItem struct {
	pickerRow
	effort    string
	title     string
	isCurrent bool
	hasActive bool
	t         *styles.Styles
}

var (
	_ Dialog   = (*Reasoning)(nil)
	_ ListItem = (*ReasoningItem)(nil)
)

// NewReasoning creates a new reasoning effort dialog.
func NewReasoning(com *common.Common) (*Reasoning, error) {
	r := &Reasoning{com: com}

	help := help.New()
	help.Styles = com.Styles.DialogHelpStyles()
	r.help = help

	r.list = list.NewFilterableList()
	r.list.Focus()

	r.input = textinput.New()
	r.input.SetVirtualCursor(false)
	r.input.Placeholder = "Type to filter"
	r.input.SetStyles(com.Styles.TextInput)
	r.input.Focus()

	r.keyMap.Select = key.NewBinding(
		key.WithKeys("enter", "ctrl+y"),
		key.WithHelp("enter", "confirm"),
	)
	r.keyMap.Next = key.NewBinding(
		key.WithKeys("down", "ctrl+n"),
		key.WithHelp("↓", "next item"),
	)
	r.keyMap.Previous = key.NewBinding(
		key.WithKeys("up", "ctrl+p"),
		key.WithHelp("↑", "previous item"),
	)
	r.keyMap.UpDown = upDownKey("choose")
	r.keyMap.Close = CloseKey

	if err := r.setReasoningItems(); err != nil {
		return nil, err
	}

	return r, nil
}

// ID implements Dialog.
func (r *Reasoning) ID() string {
	return ReasoningID
}

// HandlesHover requests pointer movement even for short lists.
func (r *Reasoning) HandlesHover() bool { return true }

// HandleMsg implements [Dialog].
func (r *Reasoning) HandleMsg(msg tea.Msg) Action {
	if offset, scroll, handled := r.handleMsg(msg); handled {
		r.mouse.track(msg)
		if scroll {
			r.list.ScrollBy(offset - r.list.Offset())
		}
		return nil
	}
	if r.mouse.handle(msg, r.list.List) {
		return r.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter})
	}
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		switch {
		case key.Matches(msg, r.keyMap.Close):
			return ActionClose{}
		case key.Matches(msg, r.keyMap.Previous):
			r.list.Focus()
			if r.list.IsSelectedFirst() {
				r.list.SelectLast()
				r.list.ScrollToBottom()
				break
			}
			r.list.SelectPrev()
			r.list.ScrollToSelected()
		case key.Matches(msg, r.keyMap.Next):
			r.list.Focus()
			if r.list.IsSelectedLast() {
				r.list.SelectFirst()
				r.list.ScrollToTop()
				break
			}
			r.list.SelectNext()
			r.list.ScrollToSelected()
		case key.Matches(msg, r.keyMap.Select):
			selectedItem := r.list.SelectedItem()
			if selectedItem == nil {
				break
			}
			reasoningItem, ok := selectedItem.(*ReasoningItem)
			if !ok {
				break
			}
			return ActionSelectReasoningEffort{Effort: reasoningItem.effort}
		default:
			prevValue := r.input.Value()
			var cmd tea.Cmd
			r.input, cmd = r.input.Update(msg)
			value := r.input.Value()
			if value != prevValue {
				r.list.SetFilter(value)
				r.list.ScrollToTop()
				r.list.SetSelected(0)
			}
			return ActionCmd{cmd}
		}
	case common.CoalescedWheelMsg:
		if msg.DeltaY != 0 && r.wheelOver(msg) {
			r.list.ScrollBy(int(msg.DeltaY))
			r.scrolled = true
		}
	}
	return nil
}

// Cursor returns the cursor position relative to the dialog.
func (r *Reasoning) Cursor() *tea.Cursor {
	return InputCursor(r.com.Styles, r.input.Cursor())
}

// Draw implements [Dialog].
func (r *Reasoning) Draw(scr uv.Screen, area uv.Rectangle) *tea.Cursor {
	t := r.com.Styles
	f := newPickerFrame(t, area, reasoningDialogMaxWidth, 0, &r.input, &r.help, r)
	f.Title = "Select Reasoning Effort"
	f.addInput()
	// Fit the dialog to the list content, within the min/max bounds, and
	// then to the area: the minimum must not push the border off-screen.
	border := t.Dialog.View.GetVerticalBorderSize()
	desired := f.ChromeHeight() + t.Dialog.List.GetVerticalFrameSize() + r.list.TotalHeight() - border
	f.height = max(0, min(max(reasoningDialogMinHeight, min(reasoningDialogMaxHeight, desired)), area.Dy()-border)) + border
	visibleCount := r.list.Len()
	previousWidth, previousHeight := r.list.Width(), r.list.Height()
	f.scrollbar = &r.scrollbar
	f.addList(r.list, visibleCount == 0, emptyNoMatches, func(int) {
		if r.list.Height() >= visibleCount {
			r.list.ScrollToTop()
		} else if !r.scrolled && (previousWidth != r.list.Width() || previousHeight != r.list.Height()) {
			r.list.ScrollToSelected()
		}
	})
	view := f.Render()
	r.mouse.place(f, area, view, r.list.List)
	r.content = r.mouse.bounds
	f.placeScrollbar(area, view)

	cur := r.Cursor()
	DrawCenterCursor(scr, area, view, cur)
	r.mouse.paint(scr, r.com.Styles, r.list.List)
	return cur
}

// ShortHelp implements [help.KeyMap].
func (r *Reasoning) ShortHelp() []key.Binding {
	return dialogHelp(r.keyMap.Select, r.keyMap.Close, r.keyMap.UpDown)
}

// FullHelp implements [help.KeyMap].
func (r *Reasoning) FullHelp() [][]key.Binding {
	m := [][]key.Binding{}
	slice := []key.Binding{
		r.keyMap.Select,
		r.keyMap.Next,
		r.keyMap.Previous,
		r.keyMap.Close,
	}
	for i := 0; i < len(slice); i += 4 {
		end := min(i+4, len(slice))
		m = append(m, slice[i:end])
	}
	return m
}

func (r *Reasoning) setReasoningItems() error {
	cfg := r.com.Config()
	agentCfg, ok := cfg.Agents[config.AgentCoder]
	if !ok {
		return errors.New("agent configuration not found")
	}

	selectedModel := cfg.Models[agentCfg.Model]
	model := cfg.GetModelByType(agentCfg.Model)
	if model == nil {
		return errors.New("model configuration not found")
	}

	levels := model.Reasoning.EffortLevels
	if len(levels) == 0 {
		return errors.New("no reasoning levels available")
	}

	currentEffort := selectedModel.ReasoningEffort
	if currentEffort == "" {
		currentEffort = model.Reasoning.DefaultEffortLevel
	}

	items := make([]list.FilterableItem, 0, len(levels))
	selectedIndex := 0
	for i, level := range levels {
		display := cmp.Or(level.Display, common.FormatReasoningEffort(level.Value))
		item := &ReasoningItem{
			pickerRow: newPickerRow(),
			effort:    level.Value,
			title:     display,
			isCurrent: currentEffort != "" && level.Value == currentEffort,
			hasActive: currentEffort != "",
			t:         r.com.Styles,
		}
		items = append(items, item)
		if level.Value == currentEffort {
			selectedIndex = i
		}
	}

	r.list.SetItems(items...)
	r.list.SetSelected(selectedIndex)
	r.list.ScrollToSelected()
	return nil
}

// Filter returns the filter value for the reasoning item.
func (r *ReasoningItem) Filter() string {
	return r.title
}

// ID returns the unique identifier for the reasoning effort.
func (r *ReasoningItem) ID() string {
	return r.effort
}

// Render returns the string representation of the reasoning item.
func (r *ReasoningItem) Render(width int) string {
	info := ""
	if r.isCurrent {
		info = "current"
	}
	return r.render(modalItemStyles(r.t, r.isCurrent, r.hasActive), r.title, info, width)
}
