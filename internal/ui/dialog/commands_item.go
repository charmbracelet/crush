package dialog

import (
	"strings"

	"charm.land/lipgloss/v2"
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
	// value is the on/off state shown in the info column instead of a
	// shortcut; valueWarn renders a permissive mode's "on" in the
	// warning color. drill marks a row that opens another dialog, shown
	// as a "›" in the info column.
	value     string
	valueWarn bool
	drill     bool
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

// WithValue returns the item with v shown in its info column instead of a
// shortcut, so a toggle's current state is readable without invoking it.
// warn renders the value in the warning color, for the permissive modes.
func (c *CommandItem) WithValue(v string, warn bool) *CommandItem {
	if c.value == v && c.valueWarn == warn {
		return c
	}
	c.value = v
	c.valueWarn = warn
	c.invalidate()
	return c
}

// WithDrill returns the item marked as opening another dialog: its info
// column shows "›" instead of a shortcut or value.
func (c *CommandItem) WithDrill() *CommandItem {
	if c.drill {
		return c
	}
	c.drill = true
	c.invalidate()
	return c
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

// InfoText implements infoColumnItem; the command shortcut is its info,
// or its value or drill marker when it has no shortcut.
func (c *CommandItem) InfoText() string {
	if c.shortcut != "" {
		return c.shortcut
	}
	if c.value != "" {
		return c.value
	}
	if c.drill {
		return "›"
	}
	return ""
}

// infoColumn returns the info string rendered at the row's right edge:
// the shortcut, else the on/off value, else the drill marker. A shortcut
// wins over both: keys are the most scannable column.
func (c *CommandItem) infoColumn() string {
	if c.shortcut != "" {
		return c.shortcut
	}
	switch {
	case c.valueWarn:
		return c.t.Dialog.ValueWarn.Render(c.value)
	case c.value == "on":
		return c.t.Dialog.ValueOn.Render(c.value)
	case c.value != "":
		return c.value
	case c.drill:
		return "›"
	}
	return ""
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
	info := c.infoColumn()
	if c.hideInfo {
		info = ""
	}
	rendered := c.render(defaultListItemStyles(c.t), c.title, info, width)
	if c.description != "" {
		descStyle := c.t.Dialog.SecondaryText
		if c.focused {
			descStyle = c.t.Dialog.SelectedItem
		}
		contentWidth := max(0, width-descStyle.GetHorizontalFrameSize()+1)
		description := ansi.Truncate(strings.TrimSpace(c.description), contentWidth, "...")
		descVisWidth := lipgloss.Width(description)
		gap := strings.Repeat(" ", max(0, contentWidth-descVisWidth))
		if description == "" {
			description = " "
		}
		rendered = lipgloss.JoinVertical(lipgloss.Left, rendered, descStyle.Render(description+gap))
	}
	return rendered
}
