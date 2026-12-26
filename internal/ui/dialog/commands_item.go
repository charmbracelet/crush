package dialog

import (
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/ui/keyhint"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/x/ansi"
)

// CommandItem wraps a uicmd.Command to implement the ListItem interface.
type CommandItem struct {
	pickerRow
	id          string
	title       string
	shortcut    string
	description string
	action      Action
	aliases     []string
	t           *styles.Styles
	hideInfo    bool
	// note is shown after the title, and plugin where the shortcut goes if
	// there is none. Commands of Lua plugins have them.
	note, plugin string
}

var _ ListItem = &CommandItem{pickerRow: newPickerRow()}

// NewCommandItem creates a new CommandItem.
func NewCommandItem(t *styles.Styles, id, title, shortcut string, action Action) *CommandItem {
	return &CommandItem{
		pickerRow: newPickerRow(),
		id:        id,
		t:         t,
		title:     title,
		shortcut:  shortcut,
		action:    action,
	}
}

// WithAliases returns the CommandItem with the given aliases for filtering.
func (c *CommandItem) WithAliases(aliases ...string) *CommandItem {
	c.aliases = aliases
	return c
}

// WithDescription returns the CommandItem with a description displayed below
// the title.
func (c *CommandItem) WithDescription(desc string) *CommandItem {
	c.description = desc
	return c
}

// Filter implements ListItem.
func (c *CommandItem) Filter() string {
	base := c.title
	if len(c.aliases) > 0 {
		base = c.title + " " + strings.Join(c.aliases, " ")
	}
	if c.description != "" {
		base = base + " " + c.description
	}
	if c.note != "" {
		base = base + " " + c.note
	}
	return base
}

// ID implements ListItem.
func (c *CommandItem) ID() string {
	return c.id
}

// Action returns the action associated with the command item.
func (c *CommandItem) Action() Action {
	return c.action
}

// Shortcut returns the shortcut associated with the command item.
func (c *CommandItem) Shortcut() string {
	return c.shortcut
}

// InfoText implements infoColumnItem; the command shortcut is its info.
func (c *CommandItem) InfoText() string {
	if c.plugin != "" {
		// However long a plugin's key is, Crush's stay visible.
		return ""
	}
	return keyhint.Label(c.shortcut)
}

// SetHideInfo controls whether the shortcut hint column is shown. The
// dialog hides it uniformly when it would crowd the command names.
func (c *CommandItem) SetHideInfo(v bool) {
	if c.hideInfo == v {
		return
	}
	c.hideInfo = v
	c.invalidate()
}

// Render implements ListItem.
func (c *CommandItem) Render(width int) string {
	shortcut := keyhint.Label(c.shortcut)
	if c.hideInfo {
		shortcut = ""
	}
	if c.plugin != "" {
		return c.renderPlugin(shortcut, width)
	}
	rendered := c.render(defaultListItemStyles(c.t), c.title, shortcut, width)
	if c.description != "" {
		descStyle := c.t.Dialog.SecondaryText
		if c.focused {
			descStyle = c.t.Dialog.SelectedItem
		}
		contentWidth := max(0, width-descStyle.GetHorizontalFrameSize())
		description := ansi.Truncate(strings.TrimSpace(c.description), contentWidth, "...")
		if description == "" {
			description = " "
		}
		descVisWidth := lipgloss.Width(description)
		gap := strings.Repeat(" ", max(0, contentWidth-descVisWidth))
		rendered = lipgloss.JoinVertical(lipgloss.Left, rendered, descStyle.Render(description+gap))
	}
	return rendered
}
