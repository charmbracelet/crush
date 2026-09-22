package dialog

import (
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/styles"
)

// MCPTogglesID is the identifier for the MCP toggles dialog.
const MCPTogglesID = "mcp_toggles"

// MCPToggleItem describes one configured MCP server in the toggles dialog.
type MCPToggleItem struct {
	Name string
	// Disabled is the repository-scoped override: when true the server's
	// tools are hidden from every session in this repository.
	Disabled bool
	// ConfigDisabled is the server's disabled flag in the config, before
	// any repository-scoped override. The Global scope reads and writes
	// this flag.
	ConfigDisabled bool
	// EnabledOverride is the repository-scoped enabled override: a config
	// server enabled locally for this repository. Only the Local scope
	// considers it.
	EnabledOverride bool
	// Status is the human-readable connection status.
	Status string
	// Lazy is the effective lazy state: the server's tool schemas stay out
	// of the model context until mcp_search loads them.
	Lazy bool
}

// localDisabled returns the effective local state: a config-disabled
// server stays disabled locally unless the repository enabled override
// turned it on.
func (i MCPToggleItem) localDisabled() bool {
	return i.Disabled || (i.ConfigDisabled && !i.EnabledOverride)
}

// lazyLabel names the lazy state for the row. A disabled server has no
// tools to hide, so it carries no label at all.
func (i MCPToggleItem) lazyLabel() string {
	if i.localDisabled() {
		return ""
	}
	if i.Lazy {
		return "lazy"
	}
	return "pinned"
}

// ActionToggleMCP is sent when the user toggles an MCP server. Local
// toggles persist a repository-scoped override; global toggles write the
// disabled flag to the global config.
type ActionToggleMCP struct {
	Name     string
	Disabled bool
	Global   bool
}

// ActionToggleMCPLazy is sent when the user pins or unpins one server's
// tools. Lazy is the new state, which the dialog has already applied to its
// row. This writes the config and never reconnects the server.
type ActionToggleMCPLazy struct {
	Name string
	Lazy bool
}

// MCPToggleScope selects which store a toggle affects.
type MCPToggleScope int

const (
	// MCPToggleScopeLocal persists repository-scoped overrides.
	MCPToggleScopeLocal MCPToggleScope = iota
	// MCPToggleScopeGlobal writes the disabled flag to the config.
	MCPToggleScopeGlobal
)

// String returns the radio label for the scope.
func (s MCPToggleScope) String() string {
	if s == MCPToggleScopeGlobal {
		return "Global"
	}
	return "Local"
}

// MCPToggles lets the user enable and disable MCP servers, either for
// the current repository (Local, the default) or in the config (Global),
// and pin or unpin individual servers' tools in the model context.
type MCPToggles struct {
	toggleDialog
	items []MCPToggleItem
	// lazyKey pins or unpins the selected server. It belongs to MCP alone,
	// so it stays out of the shared toggles key map.
	lazyKey key.Binding
}

var _ Dialog = (*MCPToggles)(nil)

// NewMCPToggles creates a new MCP toggles dialog.
func NewMCPToggles(com *common.Common, items []MCPToggleItem) *MCPToggles {
	m := &MCPToggles{items: items}
	m.init(com, m, "Toggle MCPs", "No MCP servers configured.")
	m.lazyKey = key.NewBinding(
		key.WithKeys("l"),
		key.WithHelp("l", "lazy"),
	)
	return m
}

// ID implements Dialog.
func (m *MCPToggles) ID() string {
	return MCPTogglesID
}

// Items returns the current items.
func (m *MCPToggles) Items() []MCPToggleItem {
	return m.items
}

// HandleMsg implements Dialog: l pins or unpins the selected server, and
// every other key belongs to the shared toggles dialog.
func (m *MCPToggles) HandleMsg(msg tea.Msg) Action {
	if keyMsg, ok := msg.(tea.KeyPressMsg); ok && key.Matches(keyMsg, m.lazyKey) {
		if m.cursor < 0 || m.cursor >= len(m.items) {
			return nil
		}
		newLazy := !m.items[m.cursor].Lazy
		m.items[m.cursor].Lazy = newLazy
		return ActionToggleMCPLazy{Name: m.items[m.cursor].Name, Lazy: newLazy}
	}
	return m.toggleDialog.HandleMsg(msg)
}

// FullHelp implements help.KeyMap.
func (m *MCPToggles) FullHelp() [][]key.Binding {
	return [][]key.Binding{m.ShortHelp()}
}

// ShortHelp implements help.KeyMap.
func (m *MCPToggles) ShortHelp() []key.Binding {
	return append(m.toggleDialog.ShortHelp(), m.lazyKey)
}

func (m *MCPToggles) toggleRows(scope MCPToggleScope) []toggleRow {
	t := m.com.Styles
	rows := make([]toggleRow, len(m.items))
	for i, item := range m.items {
		status := m.itemStatus(item)
		// The dot and color follow the connection status alone; the lazy
		// label is appended to the text after they are chosen.
		dot := statusDot(t, status)
		statusStyle := statusTextStyle(t, status)
		if label := item.lazyLabel(); label != "" {
			status += " · " + label
		}
		// The dot mirrors the sidebar's status icons.
		rows[i] = toggleRow{
			mark:        dot.Render(),
			plainMark:   "●",
			name:        item.Name,
			status:      status,
			statusStyle: statusStyle,
		}
	}
	return rows
}

func (m *MCPToggles) toggleAt(i int, scope MCPToggleScope) Action {
	item := m.items[i]
	// Local reads the repository overrides, global the config flag.
	currentlyDisabled := item.localDisabled()
	if scope == MCPToggleScopeGlobal {
		currentlyDisabled = item.ConfigDisabled
	}
	newState := !currentlyDisabled
	if scope == MCPToggleScopeGlobal {
		m.items[i].ConfigDisabled = newState
	} else {
		m.items[i].Disabled = newState
		// A server enabled locally starts at runtime; show it right away.
		if !newState {
			m.items[i].EnabledOverride = true
			m.items[i].Status = "starting"
		}
	}
	return ActionToggleMCP{
		Name:     item.Name,
		Disabled: newState,
		Global:   scope == MCPToggleScopeGlobal,
	}
}

// statusDot maps a status label to the sidebar's status icon style.
func statusDot(t *styles.Styles, status string) lipgloss.Style {
	switch {
	case status == "connected" || status == "active":
		return t.Resource.OnlineIcon
	case status == "starting":
		return t.Resource.BusyIcon
	case status == "error" || strings.HasPrefix(status, "error:"):
		return t.Resource.ErrorIcon
	case status == "needs authentication":
		return t.Resource.NeedsAuthIcon
	default:
		// disabled, offline
		return t.Resource.DisabledIcon
	}
}

// statusTextStyle colors a status label to match its dot, so an error
// reads as an error rather than in the connected green.
func statusTextStyle(t *styles.Styles, status string) lipgloss.Style {
	switch {
	case status == "error" || strings.HasPrefix(status, "error:"):
		return t.Resource.ErrorIcon.UnsetString()
	case status == "needs authentication":
		return t.Resource.NeedsAuthIcon.UnsetString()
	case status == "disabled" || status == "starting" || status == "offline":
		// UnsetPadding: SecondaryText carries its own Padding(0, 1),
		// which would widen the row one column past every other row.
		return t.Dialog.SecondaryText.UnsetPadding()
	default:
		return t.Resource.OnlineText
	}
}

// itemStatus is the live status, unless the scope's own setting disables the server.
func (m *MCPToggles) itemStatus(item MCPToggleItem) string {
	if m.scope == MCPToggleScopeGlobal {
		if item.ConfigDisabled {
			return "disabled"
		}
		// The live connection reflects the local override, which takes
		// precedence; the global setting itself is still enabled.
		if item.localDisabled() {
			return "enabled"
		}
		return item.Status
	}
	if item.localDisabled() {
		return "disabled"
	}
	return item.Status
}

// SetItemStatus updates one server's live status, leaving its overrides alone.
func (m *MCPToggles) SetItemStatus(name, status string) {
	for i, item := range m.items {
		if item.Name == name {
			m.items[i].Status = status
			return
		}
	}
}

// SetItemLazy refreshes one item's lazy state without disturbing anything
// else, so an open dialog reflects a config reload or a global flip.
func (m *MCPToggles) SetItemLazy(name string, lazy bool) {
	for i, item := range m.items {
		if item.Name == name {
			m.items[i].Lazy = lazy
			return
		}
	}
}
