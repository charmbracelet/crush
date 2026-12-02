package dialog

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

func newMCPTogglesForTest(items []MCPToggleItem) *MCPToggles {
	s := styles.CharmtonePantera()
	com := &common.Common{Styles: &s}
	return NewMCPToggles(com, items)
}

// pressEnter advances the active row's setting by one step of the cycle.
func pressEnter(m *MCPToggles) ActionSetMCPServerSetting {
	action := m.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter})
	setting, ok := action.(ActionSetMCPServerSetting)
	if !ok {
		panic("enter must emit ActionSetMCPServerSetting")
	}
	return setting
}

func TestMCPToggles_SettingDerivation(t *testing.T) {
	t.Parallel()

	// Lazy is the default: a connected server with the lazy flag set.
	lazy := MCPToggleItem{Name: "docker", Status: "connected", Lazy: true}
	require.Equal(t, MCPServerSettingLazy, lazy.setting(MCPToggleScopeLocal))

	// Connected and not lazy reads as fully enabled.
	enabled := MCPToggleItem{Name: "docker", Status: "connected"}
	require.Equal(t, MCPServerSettingEnabled, enabled.setting(MCPToggleScopeLocal))

	// A repository override, or a config flag with no override, reads as disabled.
	off := MCPToggleItem{Name: "docker", Status: "offline", Disabled: true}
	require.Equal(t, MCPServerSettingDisabled, off.setting(MCPToggleScopeLocal))

	// A config-disabled server that was locally re-enabled is connected in
	// the local scope but still disabled in the global scope.
	frozen := MCPToggleItem{Name: "docker", ConfigDisabled: true, EnabledOverride: true, Status: "connected"}
	require.Equal(t, MCPServerSettingEnabled, frozen.setting(MCPToggleScopeLocal))
	require.Equal(t, MCPServerSettingDisabled, frozen.setting(MCPToggleScopeGlobal))
}

func TestMCPToggles_CycleOrder(t *testing.T) {
	t.Parallel()

	require.Equal(t, MCPServerSettingLazy, MCPServerSettingDisabled.next())
	require.Equal(t, MCPServerSettingEnabled, MCPServerSettingLazy.next())
	require.Equal(t, MCPServerSettingDisabled, MCPServerSettingEnabled.next())
}

func TestMCPToggles_CycleWalksAllThreeSettings(t *testing.T) {
	t.Parallel()

	// A server that starts lazy cycles lazy -> enabled -> disabled -> lazy,
	// and each step carries the matching connection and lazy writes.
	m := newMCPTogglesForTest([]MCPToggleItem{
		{Name: "docker", Status: "connected", Lazy: true},
	})

	setting := pressEnter(m)
	require.Equal(t, "docker", setting.Name)
	require.Equal(t, MCPServerSettingEnabled, setting.Setting)
	require.False(t, m.Items()[0].Lazy, "enabled clears the lazy flag")
	require.False(t, m.Items()[0].Disabled)

	setting = pressEnter(m)
	require.Equal(t, MCPServerSettingDisabled, setting.Setting)
	require.True(t, m.Items()[0].Disabled)
	require.False(t, setting.Global)

	setting = pressEnter(m)
	require.Equal(t, MCPServerSettingLazy, setting.Setting)
	require.False(t, m.Items()[0].Disabled, "lazy re-enables the connection")
	require.True(t, m.Items()[0].Lazy)
}

func TestMCPToggles_ConfigDisabledStartsOnReEnable(t *testing.T) {
	t.Parallel()

	m := newMCPTogglesForTest([]MCPToggleItem{
		{Name: "frozen", ConfigDisabled: true, Status: "disabled"},
	})

	// A config-disabled server is disabled; cycling re-enables it for the
	// repository and must show immediate starting feedback.
	setting := pressEnter(m)
	require.Equal(t, "frozen", setting.Name)
	require.Equal(t, MCPServerSettingLazy, setting.Setting)
	require.Equal(t, "starting", m.Items()[0].Status, "enabling a config-disabled server must show immediate feedback")
	require.True(t, m.Items()[0].EnabledOverride)
}

func TestMCPToggles_ScopeSwitchAndGlobalSetting(t *testing.T) {
	t.Parallel()

	m := newMCPTogglesForTest([]MCPToggleItem{
		{Name: "docker", Status: "connected", Lazy: true},
	})
	require.Equal(t, MCPToggleScopeLocal, m.Scope(), "local must be the default scope")

	// Tab cycles to global.
	require.Nil(t, m.HandleMsg(tea.KeyPressMsg{Code: tea.KeyTab}))
	require.Equal(t, MCPToggleScopeGlobal, m.Scope())

	// From lazy, the cycle advances to enabled, and the row flips the
	// config flag optimistically when the global scope is active.
	setting := pressEnter(m)
	require.Equal(t, "docker", setting.Name)
	require.Equal(t, MCPServerSettingEnabled, setting.Setting)
	require.True(t, setting.Global, "the action must be flagged global when the global scope is selected")
	require.False(t, m.Items()[0].Lazy)

	// Advancing to disabled in the global scope writes the config flag.
	setting = pressEnter(m)
	require.Equal(t, MCPServerSettingDisabled, setting.Setting)
	require.True(t, setting.Global)
	require.True(t, m.Items()[0].ConfigDisabled, "the config flag must flip optimistically")

	// Tab again returns to local.
	require.Nil(t, m.HandleMsg(tea.KeyPressMsg{Code: tea.KeyTab}))
	require.Equal(t, MCPToggleScopeLocal, m.Scope())
}

func TestMCPToggles_LocalEnableDoesNotAffectGlobalScope(t *testing.T) {
	t.Parallel()

	// A config-disabled server enabled locally for this repository.
	m := newMCPTogglesForTest([]MCPToggleItem{
		{Name: "docker", ConfigDisabled: true, EnabledOverride: true, Status: "connected"},
	})

	// Local scope: the override wins, the server reads as connected.
	require.Equal(t, "connected", m.itemStatus(m.Items()[0]))

	// Global scope: the config still disables it, so it must read disabled
	// even though it is running for this repository.
	m.HandleMsg(tea.KeyPressMsg{Code: tea.KeyTab})
	require.Equal(t, MCPToggleScopeGlobal, m.Scope())
	require.Equal(t, "disabled", m.itemStatus(m.Items()[0]))

	// Advancing the global setting from disabled goes to lazy and clears
	// the config flag; the write is flagged global.
	setting := pressEnter(m)
	require.Equal(t, MCPServerSettingLazy, setting.Setting)
	require.True(t, setting.Global)
	require.False(t, m.Items()[0].ConfigDisabled)
}

func TestMCPToggles_LocalDisableDoesNotAffectGlobalScope(t *testing.T) {
	t.Parallel()

	m := newMCPTogglesForTest([]MCPToggleItem{
		{Name: "docker", Status: "connected"},
	})

	m.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter})
	m.SetItemStatus("docker", "disabled")
	require.Equal(t, "disabled", m.itemStatus(m.Items()[0]))

	m.HandleMsg(tea.KeyPressMsg{Code: tea.KeyTab})
	require.Equal(t, "enabled", m.itemStatus(m.Items()[0]))
	require.False(t, m.Items()[0].ConfigDisabled)
}

func TestMCPToggles_NavigationClamps(t *testing.T) {
	t.Parallel()

	m := newMCPTogglesForTest([]MCPToggleItem{
		{Name: "docker", Status: "connected"},
		{Name: "serena", Status: "offline"},
	})

	m.HandleMsg(tea.KeyPressMsg{Code: tea.KeyUp})
	setting := pressEnter(m)
	require.Equal(t, "docker", setting.Name, "cursor must clamp at the top")

	m.HandleMsg(tea.KeyPressMsg{Code: tea.KeyDown})
	m.HandleMsg(tea.KeyPressMsg{Code: tea.KeyDown})
	setting = pressEnter(m)
	require.Equal(t, "serena", setting.Name, "cursor must clamp at the bottom")

	require.IsType(t, ActionClose{}, m.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEscape}))
}

// TestMCPToggles_FitsSmallTerminal verifies that long server names are
// truncated instead of wrapping inside the frame, and that the visible rows
// shrink to the screen height while keeping the cursor in view. Previously
// each long row wrapped onto two lines and the 12-row window ran past the
// bottom of a short terminal.
func TestMCPToggles_FitsSmallTerminal(t *testing.T) {
	t.Parallel()

	var items []MCPToggleItem
	for i := range 20 {
		items = append(items, MCPToggleItem{Name: fmt.Sprintf("server-with-a-really-long-name-number-%02d", i), Status: "connected"})
	}
	m := newMCPTogglesForTest(items)
	drawFits(t, m, 40, 12)

	for range 15 {
		m.HandleMsg(tea.KeyPressMsg{Code: tea.KeyDown})
	}
	drawFits(t, m, 40, 12)
	require.Less(t, m.maxRows, maxVisibleToggleRows)
	require.GreaterOrEqual(t, m.cursor, m.offset, "the cursor row stays visible")
	require.Less(t, m.cursor, m.offset+m.maxRows, "the cursor row stays visible")
}

// TestMCPTogglesLongStatusKeepsName verifies a long error status gives
// way before the server name, so the row still says which server failed.
func TestMCPTogglesLongStatusKeepsName(t *testing.T) {
	t.Parallel()

	m := newMCPTogglesForTest([]MCPToggleItem{
		{Name: "linear", Status: "connected"},
		{Name: "context7", Status: "error: connection refused by the remote host after three attempts"},
	})
	scr := uv.NewScreenBuffer(40, 20)
	m.Draw(scr, scr.Bounds())
	out := scr.String()
	require.Contains(t, out, "context7")
	require.Contains(t, out, "error: conn")
}

func TestFitToggleRow(t *testing.T) {
	t.Parallel()

	name, status := fitToggleRow("linear", "connected", 30)
	require.Equal(t, "linear", name)
	require.Equal(t, "connected", status)

	name, status = fitToggleRow("a-very-long-server-name-indeed", "connected", 30)
	require.Equal(t, "connected", status, "a short status stays whole")
	require.Equal(t, 30-2-1, ansi.StringWidth(name+status))

	name, status = fitToggleRow("context7", strings.Repeat("x", 80), 30)
	require.Equal(t, "context7", name, "a short name stays whole")
	require.Equal(t, 30-2-1, ansi.StringWidth(name+status))

	name, status = fitToggleRow(strings.Repeat("n", 80), strings.Repeat("s", 80), 30)
	require.Equal(t, 13, ansi.StringWidth(status), "a long status keeps only half the row")
	require.Equal(t, 30-2-1, ansi.StringWidth(name+status))
}

// TestMCPTogglesStatusColors verifies each status label shares its dot's
// meaning: errors are not drawn in the connected green.
func TestMCPTogglesStatusColors(t *testing.T) {
	t.Parallel()

	s := styles.CharmtonePantera()
	online := statusTextStyle(&s, "connected").GetForeground()
	require.NotEqual(t, online, statusTextStyle(&s, "error: boom").GetForeground())
	require.Equal(t, s.Resource.ErrorIcon.GetForeground(), statusTextStyle(&s, "error: boom").GetForeground())
	require.Equal(t, s.Resource.NeedsAuthIcon.GetForeground(), statusTextStyle(&s, "needs authentication").GetForeground())
	require.NotEqual(t, online, statusTextStyle(&s, "offline").GetForeground())
	require.Equal(t, "error", ansi.Strip(statusTextStyle(&s, "error").Render("error")), "no glyph leaks into the label")
}

func TestMCPToggles_SettingLabel(t *testing.T) {
	t.Parallel()

	connected := MCPToggleScopeLocal
	require.Equal(t, "lazy", MCPToggleItem{Status: "connected", Lazy: true}.settingLabel(connected))
	require.Equal(t, "enabled", MCPToggleItem{Status: "connected"}.settingLabel(connected))
	// A disabled server has no tools to speak of, so it carries no label.
	require.Empty(t, MCPToggleItem{Status: "disabled", ConfigDisabled: true, Lazy: true}.settingLabel(MCPToggleScopeGlobal))
}

func TestMCPToggles_SetItemLazy(t *testing.T) {
	t.Parallel()

	m := newMCPTogglesForTest([]MCPToggleItem{
		{Name: "docker", Status: "connected", Lazy: true},
	})

	m.SetItemLazy("docker", false)
	require.False(t, m.Items()[0].Lazy)
	require.Equal(t, "connected", m.Items()[0].Status, "status must survive")

	// Unknown names are ignored rather than panicking.
	m.SetItemLazy("nope", true)
	require.Len(t, m.Items(), 1)
}
