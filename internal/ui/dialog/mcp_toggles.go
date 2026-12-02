package dialog

import (
	"strings"

	"charm.land/bubbles/v2/key"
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

// disabledIn reports the effective disabled state for a scope: the local
// scope honors the repository overrides, the global scope reads the raw
// config flag.
func (i MCPToggleItem) disabledIn(scope MCPToggleScope) bool {
	if scope == MCPToggleScopeGlobal {
		return i.ConfigDisabled
	}
	return i.localDisabled()
}

// setting derives the current tri-state setting for a scope from the
// effective disabled flag and the lazy policy.
func (i MCPToggleItem) setting(scope MCPToggleScope) MCPServerSetting {
	if i.disabledIn(scope) {
		return MCPServerSettingDisabled
	}
	if i.Lazy {
		return MCPServerSettingLazy
	}
	return MCPServerSettingEnabled
}

// settingLabel names the setting for the row. A disabled server has no
// tools to speak of, and its "disabled" status already reads off the
// connection state, so only the two connected settings carry a label.
func (i MCPToggleItem) settingLabel(scope MCPToggleScope) string {
	if i.disabledIn(scope) {
		return ""
	}
	if i.Lazy {
		return "lazy"
	}
	return "enabled"
}

// MCPServerSetting is one of the three per-server settings offered by the
// dialog. It unifies the connection flag and the lazy-context flag into a
// single choice: Enabled keeps the server connected with its tool schemas
// always in the model context, Lazy Load keeps it connected but serves the
// schemas on demand through mcp_search (the default), and Disabled takes it
// offline entirely.
type MCPServerSetting int

const (
	MCPServerSettingEnabled MCPServerSetting = iota
	MCPServerSettingDisabled
	MCPServerSettingLazy
)

// String returns the setting label shown in dialog rows.
func (s MCPServerSetting) String() string {
	switch s {
	case MCPServerSettingDisabled:
		return "disabled"
	case MCPServerSettingLazy:
		return "lazy"
	default:
		return "enabled"
	}
}

// next returns the setting the enter/space cycle advances to: disabled ->
// lazy -> enabled -> disabled, an escalation of how much of the server the
// model sees.
func (s MCPServerSetting) next() MCPServerSetting {
	switch s {
	case MCPServerSettingDisabled:
		return MCPServerSettingLazy
	case MCPServerSettingLazy:
		return MCPServerSettingEnabled
	default:
		return MCPServerSettingDisabled
	}
}

// ActionSetMCPServerSetting persists a tri-state choice for one server. The
// connection half honors Global (repository override vs config), while the
// lazy half always writes the global config: it only decides what the model
// is shown, never which servers connect.
type ActionSetMCPServerSetting struct {
	Name    string
	Setting MCPServerSetting
	Global  bool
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

// MCPToggles lets the user choose between the three per-server settings
// (Enabled, Disabled, and Lazy Load) either for the current repository
// (Local, the default) or in the config (Global). Enter cycles the active
// row through the settings.
type MCPToggles struct {
	toggleDialog
	items []MCPToggleItem
}

var _ Dialog = (*MCPToggles)(nil)

// NewMCPToggles creates a new MCP toggles dialog.
func NewMCPToggles(com *common.Common, items []MCPToggleItem) *MCPToggles {
	m := &MCPToggles{items: items}
	m.init(com, m, "Toggle MCPs", "No MCP servers configured.")
	// Enter cycles three settings here rather than flipping one flag.
	m.keyMap.Toggle = key.NewBinding(
		key.WithKeys("enter", " ", "space"),
		key.WithHelp("enter", "cycle setting"),
	)
	// Replacing the binding resets its enabled state, so the empty list
	// has to be applied again.
	m.syncKeys()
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

func (m *MCPToggles) toggleRows(scope MCPToggleScope) []toggleRow {
	t := m.com.Styles
	rows := make([]toggleRow, len(m.items))
	for i, item := range m.items {
		status := m.itemStatus(item)
		// The dot and its color follow the connection alone; the setting
		// label is appended to the text after they are chosen.
		dot := statusDot(t, status)
		statusStyle := statusTextStyle(t, status)
		if label := item.settingLabel(scope); label != "" {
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

// toggleAt advances one row to the next setting. The change is applied
// optimistically so the row flips immediately; the UI model persists it and
// surfaces failures as toasts.
func (m *MCPToggles) toggleAt(i int, scope MCPToggleScope) Action {
	item := m.items[i]
	next := item.setting(scope).next()
	switch next {
	case MCPServerSettingDisabled:
		if scope == MCPToggleScopeGlobal {
			m.items[i].ConfigDisabled = true
		} else {
			m.items[i].Disabled = true
			m.items[i].EnabledOverride = false
		}
	default:
		if scope == MCPToggleScopeGlobal {
			m.items[i].ConfigDisabled = false
		} else {
			m.items[i].Disabled = false
			// A config-disabled server enabled locally must be started at
			// runtime; surface that immediately instead of waiting for the
			// connection event.
			if item.ConfigDisabled {
				m.items[i].EnabledOverride = true
				m.items[i].Status = "starting"
			}
		}
		m.items[i].Lazy = next == MCPServerSettingLazy
	}
	return ActionSetMCPServerSetting{
		Name:    item.Name,
		Setting: next,
		Global:  scope == MCPToggleScopeGlobal,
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
