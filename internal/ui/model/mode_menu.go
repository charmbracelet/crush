package model

import (
	"image"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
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
	m.dialog.OpenDialog(dialog.NewModeMenu(m.com, m.currentMode(), m.modeMenuAnchor(), pressed))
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
	case permission.PermissionModeYolo:
		return dialog.ModeYolo
	}
	return dialog.ModeCode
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
	case dialog.ModeYolo:
		return permission.PermissionModeYolo
	case dialog.ModeSysadmin:
		return permission.PermissionModeSysadmin
	}
	return permission.PermissionModeNormal
}
