package model

import (
	"image"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/charmbracelet/crush/internal/ui/util"
)

// modeMenuAvailable reports whether the mode menu can open: modes only
// switch once there is an editor to work in.
func (m *UI) modeMenuAvailable() bool {
	return m.state == uiLanding || m.state == uiChat
}

// frontModeMenu returns the mode menu when it is the front dialog.
func (m *UI) frontModeMenu() *dialog.ModeMenu {
	if m.dialog == nil {
		return nil
	}
	menu, _ := m.dialog.DialogLast().(*dialog.ModeMenu)
	return menu
}

// modeMenuAnchor is the top-left cell of the mode badge, which the mode
// menu opens up from. The badge sits after the vim or Helix badge when the
// prompt shows one.
func (m *UI) modeMenuAnchor() image.Point {
	if !m.status.badgeArea.Empty() {
		return m.status.badgeArea.Min
	}
	return image.Pt(m.layout.status.Min.X+badgeLeftInset, m.layout.status.Min.Y)
}

// openModeMenu opens the mode menu. pressed reports whether the mouse button
// that opened it is still down, so releasing it over a mode picks that mode.
func (m *UI) openModeMenu(pressed bool) {
	if !m.modeMenuAvailable() {
		return
	}
	if m.dialog.ContainsDialog(dialog.ModeMenuID) {
		m.dialog.BringToFront(dialog.ModeMenuID)
		return
	}
	menu := dialog.NewModeMenu(m.com, m.currentMode(), m.defaultMode(), m.modeMenuAnchor(), pressed)
	menu.SetKeyPositions(m.keyenh.SupportsKeyDisambiguation())
	m.dialog.OpenDialog(menu)
}

// defaultModes pairs each mode with the default_mode option that starts
// Crush in it.
var defaultModes = map[dialog.Mode]config.DefaultMode{
	dialog.ModeNormal:   config.DefaultModeNormal,
	dialog.ModePlan:     config.DefaultModePlan,
	dialog.ModeAuto:     config.DefaultModeAuto,
	dialog.ModeYolo:     config.DefaultModeYolo,
	dialog.ModeSysadmin: config.DefaultModeSysadmin,
}

// defaultMode is the mode Crush starts in, which the mode menu tags.
func (m *UI) defaultMode() dialog.Mode {
	if cfg := m.com.Config(); cfg != nil && cfg.Options != nil {
		for mode, opt := range defaultModes {
			if opt == cfg.Options.DefaultMode {
				return mode
			}
		}
	}
	return dialog.ModeNormal
}

// setDefaultMode makes mode the one Crush starts in, saved to the global
// config. A project config that sets its own default still wins there, so
// the menu tags whichever mode the config ends up with.
func (m *UI) setDefaultMode(mode dialog.Mode) tea.Cmd {
	if err := m.com.Workspace.SetConfigField(config.ScopeGlobal, "options.default_mode", string(defaultModes[mode])); err != nil {
		return util.ReportError(err)
	}
	effective := m.defaultMode()
	if menu, ok := m.dialog.Dialog(dialog.ModeMenuID).(*dialog.ModeMenu); ok {
		menu.SetDefaultMode(effective)
	}
	if effective != mode {
		return util.ReportWarn("Saved, but this project's config starts Crush in " + effective.String() + " mode")
	}
	return util.ReportInfo("Crush now starts in " + mode.String() + " mode")
}

// handleModeMenuKey handles the keys the mode menu leaves to the UI while it
// is the front dialog: the key that opens it closes it again, and the mode
// keys close it and then do what they always do. It reports whether msg is
// fully handled.
func (m *UI) handleModeMenuKey(msg tea.KeyPressMsg) bool {
	if m.frontModeMenu() == nil {
		return false
	}
	switch {
	case key.Matches(msg, m.keyMap.ModeMenu):
		m.dialog.CloseDialog(dialog.ModeMenuID)
		return true
	case key.Matches(msg, m.keyMap.ShiftTab, m.keyMap.ToggleYolo):
		m.dialog.CloseDialog(dialog.ModeMenuID)
	}
	return false
}

// currentMode is the mode the mode menu checks. Planning wins over the
// permission mode, as on the badge.
func (m *UI) currentMode() dialog.Mode {
	if m.mode == uiInputModePlan {
		return dialog.ModePlan
	}
	switch m.permModeCached() {
	case permission.PermissionModeSysadmin:
		return dialog.ModeSysadmin
	case permission.PermissionModeAuto:
		return dialog.ModeAuto
	case permission.PermissionModeYolo:
		return dialog.ModeYolo
	}
	return dialog.ModeNormal
}

// selectMode switches to the mode picked in the mode menu. Plan keeps the
// permission mode, as the Shift+Tab cycle does, while each coding mode codes
// with exactly its own. Only moving between planning and coding switches
// agents, so only that waits for the agent to finish.
func (m *UI) selectMode(target dialog.Mode) tea.Cmd {
	if target == m.currentMode() {
		return nil
	}
	if m.modeSwitching {
		return util.ReportInfo("Switching input mode, one moment...")
	}
	planning := m.mode == uiInputModePlan
	if (target == dialog.ModePlan) != planning && m.isAgentBusy() {
		return util.ReportWarn("Agent is busy, please wait before switching input mode...")
	}
	if target == dialog.ModePlan {
		return m.setInputMode(uiInputModePlan)
	}
	m.setPermissionMode(modePermission(target))
	if planning {
		return m.setInputMode(uiInputModeCode)
	}
	return modeBanner(uiInputModeCode, m.permModeCached())
}

// modePermission is the permission mode a coding mode runs with.
func modePermission(mode dialog.Mode) permission.PermissionMode {
	switch mode {
	case dialog.ModeAuto:
		return permission.PermissionModeAuto
	case dialog.ModeYolo:
		return permission.PermissionModeYolo
	case dialog.ModeSysadmin:
		return permission.PermissionModeSysadmin
	}
	return permission.PermissionModeNormal
}
