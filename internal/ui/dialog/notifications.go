package dialog

import (
	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/list"
	"github.com/charmbracelet/crush/internal/ui/notification"
	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
)

const (
	// NotificationsID is the identifier for the notification style picker dialog.
	NotificationsID              = "notifications"
	notificationsDialogMaxWidth  = 50
	notificationsDialogMaxHeight = 12
)

// NotificationStyle represents a notification backend option.
type NotificationStyle struct {
	ID          string
	Title       string
	Description string
}

// AllNotificationStyles lists all available notification styles in order.
var AllNotificationStyles = []NotificationStyle{
	{ID: "auto", Title: "Auto", Description: "Automatically detect the best backend"},
	{ID: "native", Title: "Native", Description: "Use system notifications (macOS/Linux/Windows)"},
	{ID: "osc", Title: "OSC", Description: "Use terminal OSC escape sequences"},
	{ID: "bell", Title: "Bell", Description: "Use terminal bell character"},
	{ID: "disabled", Title: "Disabled", Description: "Turn off notifications"},
}

// Notifications represents a dialog for selecting notification style.
type Notifications struct {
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

// NotificationItem represents a notification style list item.
type NotificationItem struct {
	pickerRow
	style     NotificationStyle
	isCurrent bool
	hasActive bool
	t         *styles.Styles
}

var (
	_ Dialog   = (*Notifications)(nil)
	_ ListItem = (*NotificationItem)(nil)
)

// NewNotifications creates a new notification style picker dialog.
func NewNotifications(com *common.Common) *Notifications {
	n := &Notifications{com: com}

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
func (n *Notifications) ID() string {
	return NotificationsID
}

// HandlesHover requests pointer movement even for short lists.
func (n *Notifications) HandlesHover() bool { return true }

// HandleMsg implements [Dialog].
func (n *Notifications) HandleMsg(msg tea.Msg) Action {
	if offset, scroll, handled := n.handleMsg(msg); handled {
		n.mouse.track(msg)
		if scroll {
			n.list.ScrollBy(offset - n.list.Offset())
		}
		return nil
	}
	if n.mouse.handle(msg, n.list.List) {
		return n.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter})
	}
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
			notifItem, ok := selectedItem.(*NotificationItem)
			if !ok {
				break
			}
			return ActionSelectNotificationStyle{Style: notifItem.style.ID}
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
	case common.CoalescedWheelMsg:
		if n.wheelOver(msg) {
			n.list.ScrollBy(int(msg.DeltaY))
			n.scrolled = true
		}
	}
	return nil
}

// Cursor returns the cursor position relative to the dialog.
func (n *Notifications) Cursor() *tea.Cursor {
	return InputCursor(n.com.Styles, n.input.Cursor())
}

// Draw implements [Dialog].
func (n *Notifications) Draw(scr uv.Screen, area uv.Rectangle) *tea.Cursor {
	t := n.com.Styles
	f := newPickerFrame(t, area, notificationsDialogMaxWidth, notificationsDialogMaxHeight, &n.input, &n.help, n)
	// Reserve the tallest description so moving between options doesn't resize the dialog.
	descHeight := n.descriptionHeight(f.innerWidth)
	f.fitHeight(area, notificationsDialogMaxHeight+descHeight)
	f.Title = "Notification Style"
	f.addInput()

	var descView string
	listFrame := t.Dialog.List.GetVerticalFrameSize()
	bodyHeight := f.height - f.ChromeHeight() - listFrame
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
		previousWidth, previousHeight := n.list.Width(), n.list.Height()
		f.scrollbar = &n.scrollbar
		f.addListIn(rows+listFrame, n.list, false, "", func(int) {
			if n.list.Height() >= n.list.Len() {
				n.list.ScrollToTop()
			} else if !n.scrolled && (previousWidth != n.list.Width() || previousHeight != n.list.Height()) {
				n.list.ScrollToSelected()
			}
		})
	}
	f.AddPart(descView)
	view := f.Render()
	n.mouse.place(f, area, view, n.list.List)
	n.content = n.mouse.bounds
	f.placeScrollbar(area, view)

	cur := n.Cursor()
	DrawCenterCursor(scr, area, view, cur)
	n.mouse.paint(scr, n.com.Styles, n.list.List)
	return cur
}

// descriptionStyle is the subtle, wrapped style of the highlighted
// option's description, inset to line up with the list items.
func (n *Notifications) descriptionStyle(width int) lipgloss.Style {
	return n.com.Styles.Dialog.ListItem.InfoBlurred.Padding(0, 1).Width(max(0, width))
}

// descriptionHeight returns the rows of the tallest option
// description wrapped at width.
func (n *Notifications) descriptionHeight(width int) int {
	st := n.descriptionStyle(width)
	h := 0
	for _, style := range AllNotificationStyles {
		h = max(h, lipgloss.Height(st.Render(style.Description)))
	}
	return h
}

// selectedDescription returns the description of the highlighted
// option, or "" when nothing matches the filter.
func (n *Notifications) selectedDescription() string {
	if item, ok := n.list.SelectedItem().(*NotificationItem); ok {
		return item.style.Description
	}
	return ""
}

// ShortHelp implements [help.KeyMap].
func (n *Notifications) ShortHelp() []key.Binding {
	return dialogHelp(n.keyMap.Select, n.keyMap.Close, n.keyMap.UpDown)
}

// FullHelp implements [help.KeyMap].
func (n *Notifications) FullHelp() [][]key.Binding {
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

func (n *Notifications) setItems() {
	cfg := n.com.Config()
	currentStyle := "auto"
	if cfg != nil && cfg.Options != nil && cfg.Options.Notifications != "" {
		currentStyle = cfg.Options.Notifications
	}

	items := make([]list.FilterableItem, 0, len(AllNotificationStyles))
	selectedIndex := 0
	for _, style := range AllNotificationStyles {
		// Native OS notifications don't build on every platform
		// (illumos/solaris); hide the option where it can't work.
		if style.ID == "native" && !notification.NativeSupported {
			continue
		}
		item := &NotificationItem{
			pickerRow: newPickerRow(),
			style:     style,
			isCurrent: style.ID == currentStyle,
			hasActive: currentStyle != "",
			t:         n.com.Styles,
		}
		if style.ID == currentStyle {
			selectedIndex = len(items)
		}
		items = append(items, item)
	}

	n.list.SetItems(items...)
	n.list.SetSelected(selectedIndex)
	n.list.ScrollToSelected()
}

// Filter returns the filter value for the notification item.
func (n *NotificationItem) Filter() string {
	return n.style.Title
}

// ID returns the unique identifier for the notification style.
func (n *NotificationItem) ID() string {
	return n.style.ID
}

// Render returns the string representation of the notification item.
func (n *NotificationItem) Render(width int) string {
	info := ""
	if n.isCurrent {
		info = "current"
	}
	return n.render(modalItemStyles(n.t, n.isCurrent, n.hasActive), n.style.Title, info, width)
}
