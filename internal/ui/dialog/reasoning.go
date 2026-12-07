package dialog

import (
	"cmp"
	"errors"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/catwalk/v3/pkg/catwalk"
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
	com   *common.Common
	help  help.Model
	list  *list.FilterableList
	input textinput.Model

	// modelType selects which configured model this dialog edits, so the
	// same picker can serve the large model, the small model, or an
	// agent's model. The levels themselves always come from that model's
	// provider declaration.
	modelType config.SelectedModelType
	// preferred is the effort to mark when the target model declares it.
	// It is ignored when it is not one of the provider's levels.
	preferred string

	keyMap struct {
		Select   key.Binding
		Next     key.Binding
		Previous key.Binding
		UpDown   key.Binding
		Close    key.Binding
	}

	// breadcrumb is the trail of dialogs opened to reach this
	// one, shown ahead of the title. Empty at the bottom of the stack.
	breadcrumb string
}

// ReasoningItem represents a reasoning effort list item.
type ReasoningItem struct {
	pickerRow
	effort    string
	title     string
	isCurrent bool
	t         *styles.Styles
}

var (
	_ Dialog   = (*Reasoning)(nil)
	_ ListItem = (*ReasoningItem)(nil)
)

// NewReasoning creates a new reasoning effort dialog for the given model
// type. preferred is marked when the target model declares it; it is never
// used to invent a level the provider does not expose.
func NewReasoning(com *common.Common, modelType config.SelectedModelType, preferred string) (*Reasoning, error) {
	r := &Reasoning{com: com, modelType: modelType, preferred: preferred}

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

// ModelType returns the model type this picker edits.
func (r *Reasoning) ModelType() config.SelectedModelType {
	return r.modelType
}

// HandleMsg implements [Dialog].
func (r *Reasoning) HandleMsg(msg tea.Msg) Action {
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
			return ActionSelectReasoningEffort{Effort: reasoningItem.effort, ModelType: r.modelType}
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
	}
	return nil
}

// Cursor returns the cursor position relative to the dialog.
func (r *Reasoning) Cursor() *tea.Cursor {
	return InputCursor(r.com.Styles, r.input.Cursor())
}

// Draw implements [Dialog].
// SetBreadcrumb implements [BreadcrumbSink]. The overlay sets the trail
// before each draw; an empty trail means this dialog is the bottom of
// the stack.
func (r *Reasoning) SetBreadcrumb(trail string) {
	r.breadcrumb = trail
}

// DialogTitle implements [TitledDialog].
func (r *Reasoning) DialogTitle() string { return "Reasoning effort" }

func (r *Reasoning) Draw(scr uv.Screen, area uv.Rectangle) *tea.Cursor {
	t := r.com.Styles
	f := newPickerFrame(t, area, reasoningDialogMaxWidth, 0, &r.input, &r.help, r)
	f.Breadcrumb = r.breadcrumb
	f.Title = "Select Reasoning Effort"
	f.addInput()
	// Fit the dialog to the list content, within the min/max bounds.
	border := t.Dialog.View.GetVerticalBorderSize()
	desired := f.ChromeHeight() + t.Dialog.List.GetVerticalFrameSize() + r.list.TotalHeight() - border
	f.height = max(reasoningDialogMinHeight, min(reasoningDialogMaxHeight, desired, area.Dy()-border)) + border

	visibleCount := len(r.list.FilteredItems())
	f.addList(r.list, visibleCount == 0, emptyNoMatches, func(int) {
		if r.list.Height() >= visibleCount {
			r.list.ScrollToTop()
		} else {
			r.list.ScrollToSelected()
		}
	})
	view := f.Render()

	cur := r.Cursor()
	DrawCenterCursor(scr, area, view, cur)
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
	selectedModel, ok := cfg.Models[r.modelType]
	if !ok {
		return errors.New("model configuration not found")
	}

	model := cfg.GetModelByType(r.modelType)
	if model == nil {
		return errors.New("model configuration not found")
	}

	// The levels are exactly what the provider declares for this model.
	// Never synthesize a level here: a made-up effort would be sent to the
	// API and rejected.
	levels := model.Reasoning.EffortLevels
	if len(levels) == 0 {
		return errors.New("no reasoning levels available")
	}

	currentEffort := resolveEffort(
		levels,
		r.preferred,
		selectedModel.ReasoningEffort,
		model.Reasoning.DefaultEffortLevel,
	)

	items := make([]list.FilterableItem, 0, len(levels))
	selectedIndex := 0
	for i, level := range levels {
		display := cmp.Or(level.Display, common.FormatReasoningEffort(level.Value))
		item := &ReasoningItem{
			pickerRow: newPickerRow(),
			effort:    level.Value,
			title:     display,
			isCurrent: level.Value == currentEffort,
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

// resolveEffort returns the effort to mark as current, choosing only levels
// the provider declares. It tries the candidates in order (the remembered
// choice, the configured effort, then the declared default) and falls back to
// the first declared level. It never invents a value.
func resolveEffort(levels []catwalk.EffortLevel, candidates ...string) string {
	if len(levels) == 0 {
		return ""
	}
	for _, candidate := range candidates {
		if candidate == "" {
			continue
		}
		for _, level := range levels {
			if level.Value == candidate {
				return candidate
			}
		}
	}
	return levels[0].Value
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
	return r.render(defaultListItemStyles(r.t), r.title, info, width)
}
