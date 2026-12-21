package dialog

import (
	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/list"
	"github.com/charmbracelet/crush/internal/ui/notification"
	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
)

const (
	// NotificationsID is the identifier for the notification style picker dialog.
	NotificationsID = "notifications"
	// VerbosityID is the identifier for the verbosity picker dialog.
	VerbosityID = "verbosity"

	optionPickerMaxWidth  = 50
	optionPickerMaxHeight = 12
)

// Option is one choice in an [OptionPicker].
type Option struct {
	ID          string
	Title       string
	Description string
}

// AllNotificationStyles lists all available notification styles in order.
var AllNotificationStyles = []Option{
	{ID: "auto", Title: "Auto", Description: "Automatically detect the best backend"},
	{ID: "native", Title: "Native", Description: "Use system notifications (macOS/Linux/Windows)"},
	{ID: "osc", Title: "OSC", Description: "Use terminal OSC escape sequences"},
	{ID: "bell", Title: "Bell", Description: "Use terminal bell character"},
	{ID: "disabled", Title: "Disabled", Description: "Turn off notifications"},
}

// AllVerbosityLevels lists the verbosity levels, from quietest to fullest.
var AllVerbosityLevels = []Option{
	{ID: string(config.VerbosityLow), Title: "Low", Description: "Show only your prompts and what the agent writes. Thinking and every tool call fold into an expandable summary"},
	{ID: string(config.VerbosityMedium), Title: "Medium", Description: "Show file edits and commands. Thinking and read-only tools fold into an expandable summary"},
	{ID: string(config.VerbosityMax), Title: "Max", Description: "Show everything the agent does"},
}

// OptionPicker is a dialog for choosing one of a few options.
type OptionPicker struct {
	com     *common.Common
	help    help.Model
	list    *list.FilterableList
	input   textinput.Model
	pointer pickerPointer

	id      string
	title   string
	options []Option
	current string
	// selected builds the action for the chosen option's ID.
	selected func(id string) Action

	keyMap struct {
		Select   key.Binding
		Next     key.Binding
		Previous key.Binding
		UpDown   key.Binding
		Close    key.Binding
	}
}

// OptionItem is a row of an [OptionPicker].
type OptionItem struct {
	pickerRow
	option    Option
	isCurrent bool
	t         *styles.Styles
}

var (
	_ Dialog   = (*OptionPicker)(nil)
	_ ListItem = (*OptionItem)(nil)
)

// NewNotifications creates a new notification style picker dialog.
func NewNotifications(com *common.Common) *OptionPicker {
	current := "auto"
	if cfg := com.Config(); cfg != nil && cfg.Options != nil && cfg.Options.Notifications != "" {
		current = cfg.Options.Notifications
	}
	options := make([]Option, 0, len(AllNotificationStyles))
	for _, style := range AllNotificationStyles {
		// Native OS notifications don't build on every platform
		// (illumos/solaris); hide the option where it can't work.
		if style.ID == "native" && !notification.NativeSupported {
			continue
		}
		options = append(options, style)
	}
	return newOptionPicker(com, NotificationsID, "Notification Style", options, current, func(id string) Action {
		return ActionSelectNotificationStyle{Style: id}
	})
}

// NewVerbosity creates a new verbosity picker dialog.
func NewVerbosity(com *common.Common) *OptionPicker {
	current := string(config.VerbosityMax)
	if cfg := com.Config(); cfg != nil && cfg.Options != nil && cfg.Options.TUI != nil {
		if v, ok := config.ParseVerbosity(string(cfg.Options.TUI.Verbosity)); ok {
			current = string(v)
		}
	}
	return newOptionPicker(com, VerbosityID, "Verbosity", AllVerbosityLevels, current, func(id string) Action {
		return ActionSelectVerbosity{Verbosity: config.Verbosity(id)}
	})
}

func newOptionPicker(com *common.Common, id, title string, options []Option, current string, selected func(string) Action) *OptionPicker {
	n := &OptionPicker{
		com:      com,
		id:       id,
		title:    title,
		options:  options,
		current:  current,
		selected: selected,
	}

	h := help.New()
	h.Styles = com.Styles.DialogHelpStyles()
	n.help = h

	n.list = list.NewFilterableList()
	n.list.Focus()

	n.input = textinput.New()
	n.input.SetVirtualCursor(false)
	n.input.Placeholder = "Type to filter"
	n.input.SetStyles(com.Styles.TextInput)
	n.input.Focus()

	n.keyMap.Select = key.NewBinding(
		key.WithKeys("enter", "ctrl+y"),
		key.WithHelp("enter", "confirm"),
	)
	n.keyMap.Next = key.NewBinding(
		key.WithKeys("down", "ctrl+n"),
		key.WithHelp("↓", "next item"),
	)
	n.keyMap.Previous = key.NewBinding(
		key.WithKeys("up", "ctrl+p"),
		key.WithHelp("↑", "previous item"),
	)
	n.keyMap.UpDown = upDownKey("choose")
	n.keyMap.Close = CloseKey

	n.setItems()
	return n
}

// ID implements Dialog.
func (n *OptionPicker) ID() string {
	return n.id
}

// HandleMsg implements [Dialog].
func (n *OptionPicker) HandleMsg(msg tea.Msg) Action {
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		switch {
		case key.Matches(msg, n.keyMap.Close):
			return ActionClose{}
		case key.Matches(msg, n.keyMap.Previous):
			n.list.Focus()
			if n.list.IsSelectedFirst() {
				n.list.SelectLast()
				n.list.ScrollToBottom()
				break
			}
			n.list.SelectPrev()
			n.list.ScrollToSelected()
		case key.Matches(msg, n.keyMap.Next):
			n.list.Focus()
			if n.list.IsSelectedLast() {
				n.list.SelectFirst()
				n.list.ScrollToTop()
				break
			}
			n.list.SelectNext()
			n.list.ScrollToSelected()
		case key.Matches(msg, n.keyMap.Select):
			selectedItem := n.list.SelectedItem()
			if selectedItem == nil {
				break
			}
			item, ok := selectedItem.(*OptionItem)
			if !ok {
				break
			}
			return n.selected(item.option.ID)
		default:
			prevValue := n.input.Value()
			var cmd tea.Cmd
			n.input, cmd = n.input.Update(msg)
			value := n.input.Value()
			if value != prevValue {
				n.list.SetFilter(value)
				n.list.ScrollToTop()
				n.list.SetSelected(0)
			}

			return ActionCmd{cmd}
		}
	case tea.MouseClickMsg, tea.MouseMotionMsg, tea.MouseReleaseMsg, common.CoalescedWheelMsg:
		if k, ok := n.pointer.update(n.list, msg); ok {
			return n.HandleMsg(k)
		}
	}
	return nil
}

// Hover implements [HoverDialog].
func (n *OptionPicker) Hover(x, y int) bool {
	return n.pointer.hover(n.list, x, y)
}

// Cursor returns the cursor position relative to the dialog.
func (n *OptionPicker) Cursor() *tea.Cursor {
	return InputCursor(n.com.Styles, n.input.Cursor())
}

// Draw implements [Dialog].
func (n *OptionPicker) Draw(scr uv.Screen, area uv.Rectangle) *tea.Cursor {
	t := n.com.Styles
	f := newPickerFrame(t, area, optionPickerMaxWidth, optionPickerMaxHeight, &n.input, &n.help, n)
	// Reserve the tallest description so moving between options doesn't resize the dialog.
	descHeight := n.descriptionHeight(f.innerWidth)
	f.fitHeight(area, optionPickerMaxHeight+descHeight)
	f.Title = n.title
	f.addInput()

	var descView string
	bodyHeight := f.height - f.ChromeHeight() - t.Dialog.List.GetVerticalFrameSize()
	if descHeight > 0 {
		// The list keeps at least one row: on a short screen the
		// description is cut to the rows left, ending in an ellipsis,
		// and left out once not even one line fits.
		const descMargin = 1
		lines := min(descHeight, bodyHeight-1-descMargin)
		if lines >= 1 {
			st := n.descriptionStyle(f.innerWidth)
			desc := clampDialogLines(st.Render(n.selectedDescription()), lines)
			descView = lipgloss.NewStyle().Height(lines).MarginBottom(descMargin).Render(desc)
			bodyHeight -= lipgloss.Height(descView)
		}
	}
	// Size the list to its options so no blank rows pile up before the help line.
	if rows := min(max(0, bodyHeight), len(n.list.Items())); rows > 0 {
		listView, _, listHeight := renderPickerList(t, n.list, &n.pointer, f.innerWidth, rows+t.Dialog.List.GetVerticalFrameSize(), false, "", func(int) {
			if n.list.Height() >= len(n.list.FilteredItems()) {
				n.list.ScrollToTop()
			} else if !n.pointer.scrolled {
				n.list.ScrollToSelected()
			}
		})
		f.addListView(listView, listHeight)
	}
	f.AddPart(descView)
	view := f.Render()
	n.pointer.place(f, area, view)

	cur := n.Cursor()
	DrawCenterCursor(scr, area, view, cur)
	n.pointer.paint(scr, t, n.list)
	return cur
}

// descriptionStyle is the subtle, wrapped style of the highlighted
// option's description, inset to line up with the list items.
func (n *OptionPicker) descriptionStyle(width int) lipgloss.Style {
	return n.com.Styles.Dialog.ListItem.InfoBlurred.Padding(0, 1).Width(max(0, width))
}

// descriptionHeight returns the rows of the tallest option
// description wrapped at width.
func (n *OptionPicker) descriptionHeight(width int) int {
	st := n.descriptionStyle(width)
	h := 0
	for _, option := range n.options {
		h = max(h, lipgloss.Height(st.Render(option.Description)))
	}
	return h
}

// selectedDescription returns the description of the highlighted
// option, or "" when nothing matches the filter.
func (n *OptionPicker) selectedDescription() string {
	if item, ok := n.list.SelectedItem().(*OptionItem); ok {
		return item.option.Description
	}
	return ""
}

// ShortHelp implements [help.KeyMap].
func (n *OptionPicker) ShortHelp() []key.Binding {
	return dialogHelp(n.keyMap.Select, n.keyMap.Close, n.keyMap.UpDown)
}

// FullHelp implements [help.KeyMap].
func (n *OptionPicker) FullHelp() [][]key.Binding {
	m := [][]key.Binding{}
	slice := []key.Binding{
		n.keyMap.Select,
		n.keyMap.Next,
		n.keyMap.Previous,
		n.keyMap.Close,
	}
	for i := 0; i < len(slice); i += 4 {
		end := min(i+4, len(slice))
		m = append(m, slice[i:end])
	}
	return m
}

func (n *OptionPicker) setItems() {
	items := make([]list.FilterableItem, 0, len(n.options))
	selectedIndex := 0
	for _, option := range n.options {
		if option.ID == n.current {
			selectedIndex = len(items)
		}
		items = append(items, &OptionItem{
			pickerRow: newPickerRow(),
			option:    option,
			isCurrent: option.ID == n.current,
			t:         n.com.Styles,
		})
	}

	n.list.SetItems(items...)
	n.list.SetSelected(selectedIndex)
	n.list.ScrollToSelected()
}

// Filter returns the filter value for the option.
func (n *OptionItem) Filter() string {
	return n.option.Title
}

// ID returns the unique identifier for the option.
func (n *OptionItem) ID() string {
	return n.option.ID
}

// Render returns the string representation of the option.
func (n *OptionItem) Render(width int) string {
	info := ""
	if n.isCurrent {
		info = "current"
	}
	return n.render(defaultListItemStyles(n.t), n.option.Title, info, width)
}
