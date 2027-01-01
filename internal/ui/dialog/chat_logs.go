package dialog

import (
	"strings"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/list"
	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
)

const (
	// ChatLogsID is the identifier for the chat logs dialog.
	ChatLogsID              = "chat_logs"
	chatLogsDialogMaxWidth  = 64
	chatLogsDialogMaxHeight = 12
)

// ChatLogEntry describes one selectable chat log for the chat logs dialog.
type ChatLogEntry struct {
	// SessionID is empty for the main chat.
	SessionID string
	Label     string
	Current   bool
}

// ChatLogs lists the main chat and its subagent logs so the user can pick
// which one the chat pane shows.
type ChatLogs struct {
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

// ChatLogItem is a chat log row in the chat logs dialog.
type ChatLogItem struct {
	pickerRow
	entry ChatLogEntry
	t     *styles.Styles
}

var (
	_ Dialog         = (*ChatLogs)(nil)
	_ ListItem       = (*ChatLogItem)(nil)
	_ StyleRefresher = (*ChatLogs)(nil)
)

// NewChatLogs creates the chat logs dialog listing entries.
func NewChatLogs(com *common.Common, entries []ChatLogEntry) *ChatLogs {
	d := &ChatLogs{com: com}

	h := help.New()
	h.Styles = com.Styles.DialogHelpStyles()
	d.help = h

	d.list = list.NewFilterableList()
	d.list.Focus()

	d.input = textinput.New()
	d.input.SetVirtualCursor(false)
	d.input.Placeholder = "Type to filter"
	d.input.SetStyles(com.Styles.TextInput)
	d.input.Focus()

	d.keyMap.Select = key.NewBinding(
		key.WithKeys("enter", "ctrl+y"),
		key.WithHelp("enter", "switch"),
	)
	d.keyMap.Next = key.NewBinding(
		key.WithKeys("down", "ctrl+n"),
		key.WithHelp("↓", "next item"),
	)
	d.keyMap.Previous = key.NewBinding(
		key.WithKeys("up", "ctrl+p"),
		key.WithHelp("↑", "previous item"),
	)
	d.keyMap.UpDown = upDownKey("choose")
	d.keyMap.Close = CloseKey

	items := make([]list.FilterableItem, 0, len(entries))
	for _, entry := range entries {
		items = append(items, &ChatLogItem{pickerRow: newPickerRow(), entry: entry, t: com.Styles})
	}
	d.list.SetItems(items...)
	d.list.SetSelected(0)
	return d
}

// ID implements Dialog.
func (d *ChatLogs) ID() string {
	return ChatLogsID
}

// HandleMsg implements [Dialog].
func (d *ChatLogs) HandleMsg(msg tea.Msg) Action {
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		switch {
		case key.Matches(msg, d.keyMap.Close):
			return ActionClose{}
		case key.Matches(msg, d.keyMap.Previous):
			d.list.Focus()
			if d.list.IsSelectedFirst() {
				d.list.SelectLast()
				d.list.ScrollToBottom()
				break
			}
			d.list.SelectPrev()
			d.list.ScrollToSelected()
		case key.Matches(msg, d.keyMap.Next):
			d.list.Focus()
			if d.list.IsSelectedLast() {
				d.list.SelectFirst()
				d.list.ScrollToTop()
				break
			}
			d.list.SelectNext()
			d.list.ScrollToSelected()
		case key.Matches(msg, d.keyMap.Select):
			if item, ok := d.list.SelectedItem().(*ChatLogItem); ok {
				return ActionSelectChatLog{SessionID: item.entry.SessionID}
			}
		default:
			prevValue := d.input.Value()
			var cmd tea.Cmd
			d.input, cmd = d.input.Update(msg)
			if value := d.input.Value(); value != prevValue {
				d.list.SetFilter(value)
				d.list.ScrollToTop()
				d.list.SetSelected(0)
			}
			return ActionCmd{cmd}
		}
	}
	return nil
}

// Cursor returns the cursor position relative to the dialog.
func (d *ChatLogs) Cursor() *tea.Cursor {
	return InputCursor(d.com.Styles, d.input.Cursor())
}

// Draw implements [Dialog].
func (d *ChatLogs) Draw(scr uv.Screen, area uv.Rectangle) *tea.Cursor {
	f := newPickerFrame(d.com.Styles, area, chatLogsDialogMaxWidth, chatLogsDialogMaxHeight, &d.input, &d.help, d)
	f.Title = "Chat Logs"
	f.addInput()

	visibleCount := len(d.list.FilteredItems())
	emptyMsg := emptyNoMatches
	if len(d.list.Items()) == 0 {
		emptyMsg = "No chat logs."
	}
	f.addList(d.list, visibleCount == 0, emptyMsg, func(int) {
		if d.list.Height() >= visibleCount {
			d.list.ScrollToTop()
		} else {
			d.list.ScrollToSelected()
		}
	})

	cur := d.Cursor()
	DrawCenterCursor(scr, area, f.Render(), cur)
	return cur
}

// RefreshStyles implements [StyleRefresher].
func (d *ChatLogs) RefreshStyles() {
	d.help.Styles = d.com.Styles.DialogHelpStyles()
	d.input.SetStyles(d.com.Styles.TextInput)
	refreshItems(d.list.Items())
}

// ShortHelp implements [help.KeyMap].
func (d *ChatLogs) ShortHelp() []key.Binding {
	return []key.Binding{d.keyMap.UpDown, d.keyMap.Select, d.keyMap.Close}
}

// FullHelp implements [help.KeyMap].
func (d *ChatLogs) FullHelp() [][]key.Binding {
	return [][]key.Binding{{d.keyMap.Select, d.keyMap.Next, d.keyMap.Previous}, {d.keyMap.Close}}
}

func (i *ChatLogItem) title() string {
	if i.entry.SessionID == "" {
		return "Main"
	}
	if strings.TrimSpace(i.entry.Label) == "" {
		return "Subagent"
	}
	return i.entry.Label
}

// Filter implements [list.FilterableItem].
func (i *ChatLogItem) Filter() string {
	return i.title()
}

// ID returns the chat log session ID.
func (i *ChatLogItem) ID() string {
	if i.entry.SessionID == "" {
		return "main"
	}
	return i.entry.SessionID
}

// Render returns the string representation of the item.
func (i *ChatLogItem) Render(width int) string {
	info := "main chat"
	if i.entry.SessionID != "" {
		info = "subagent log"
	}
	if i.entry.Current {
		info += " · current"
	}
	return i.render(defaultListItemStyles(i.t), i.title(), info, width)
}
