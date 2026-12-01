package model

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/charmbracelet/crush/internal/ui/util"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

func TestCurrentMode(t *testing.T) {
	t.Parallel()
	u, _ := newPlanUI(t, "sess-1")
	for _, tc := range []struct {
		mode uiInputMode
		perm permission.PermissionMode
		want dialog.Mode
	}{
		{uiInputModeCode, permission.PermissionModeNormal, dialog.ModeCode},
		{uiInputModeCode, permission.PermissionModeYolo, dialog.ModeYolo},
		{uiInputModeCode, permission.PermissionModeSysadmin, dialog.ModeSysadmin},
		{uiInputModePlan, permission.PermissionModeSysadmin, dialog.ModePlan},
	} {
		u.mode = tc.mode
		u.permModeCache.set(tc.perm)
		require.Equal(t, tc.want, u.currentMode())
	}
}

// TestSelectMode covers each road through the mode menu: a coding mode
// picked while coding only changes the permission mode, while moving between
// planning and coding switches agents too. Each lands with the banner of the
// mode it reached.
func TestSelectMode(t *testing.T) {
	t.Parallel()
	const (
		code, plan               = uiInputModeCode, uiInputModePlan
		normal, yolo, sysadmin   = permission.PermissionModeNormal, permission.PermissionModeYolo, permission.PermissionModeSysadmin
		noSwitch, coder, planner = "", config.AgentCoder, config.AgentPlan
	)
	for _, tc := range []struct {
		name      string
		fromMode  uiInputMode
		fromPerm  permission.PermissionMode
		target    dialog.Mode
		wantMode  uiInputMode
		wantPerm  permission.PermissionMode
		wantAgent string
		banner    util.InfoType
	}{
		{"code to yolo", code, normal, dialog.ModeYolo, code, yolo, noSwitch, util.InfoTypeYolo},
		{"code to sysadmin", code, normal, dialog.ModeSysadmin, code, sysadmin, noSwitch, util.InfoTypeSysadmin},
		{"yolo to code", code, yolo, dialog.ModeCode, code, normal, noSwitch, util.InfoTypeCode},
		{"yolo to plan keeps the permission mode", code, yolo, dialog.ModePlan, plan, yolo, planner, util.InfoTypePlan},
		{"plan to yolo", plan, normal, dialog.ModeYolo, code, yolo, coder, util.InfoTypeYolo},
		{"plan to code drops a carried mode", plan, sysadmin, dialog.ModeCode, code, normal, coder, util.InfoTypeCode},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			u, ws := newPlanUI(t, "sess-1")
			u.mode = tc.fromMode
			u.setPermissionMode(tc.fromPerm)

			banner := u.selectMode(tc.target)
			require.NotNil(t, banner)
			if tc.wantAgent != noSwitch {
				cmds := applyModeSwitchMsg(u, banner)
				banner = cmds[len(cmds)-1]
			}
			require.Equal(t, tc.wantMode, u.mode)
			require.Equal(t, tc.wantPerm, ws.permMode)
			require.Equal(t, tc.wantAgent, ws.setMainCalledWith)
			info, ok := banner().(util.InfoMsg)
			require.True(t, ok, "a mode switch announces itself")
			require.Equal(t, tc.banner, info.Type)
		})
	}
}

func TestSelectModeKeepsTheCurrentMode(t *testing.T) {
	t.Parallel()
	u, ws := newPlanUI(t, "sess-1")
	seedYolo(u, ws, true)
	require.Nil(t, u.selectMode(dialog.ModePlan), "plan is already the mode")
	require.Empty(t, ws.setMainCalledWith)
	require.Equal(t, permission.PermissionModeYolo, ws.permMode)
}

// The agent cannot switch mid-run, so moving between planning and coding
// waits for it, while a change of permission mode alone does not.
func TestSelectModeWhileAgentBusy(t *testing.T) {
	t.Parallel()
	u, ws := newPlanUI(t, "sess-1")
	u.mode = uiInputModeCode
	ws.agentBusy = true
	u.agentBusyCache.set(true)

	info := u.selectMode(dialog.ModePlan)().(util.InfoMsg)
	require.Equal(t, util.InfoTypeWarn, info.Type)
	require.Equal(t, uiInputModeCode, u.mode)
	require.Empty(t, ws.setMainCalledWith)

	require.NotNil(t, u.selectMode(dialog.ModeYolo))
	require.Equal(t, permission.PermissionModeYolo, ws.permMode)
}

func TestSelectModeWhileSwitching(t *testing.T) {
	t.Parallel()
	u, ws := newPlanUI(t, "sess-1")
	u.mode = uiInputModeCode
	u.modeSwitching = true

	info := u.selectMode(dialog.ModeYolo)().(util.InfoMsg)
	require.Equal(t, util.InfoTypeInfo, info.Type)
	require.Equal(t, permission.PermissionModeNormal, ws.permMode, "nothing changes under a switch in flight")
}

// newModeMenuTestUI is a chat UI with mouse support whose first frame is
// drawn, so the mode badge is on screen.
func newModeMenuTestUI(t *testing.T) (*UI, *testWorkspace) {
	t.Helper()
	u := newFrameTestUI(t)
	ws := u.com.Workspace.(*testWorkspace)
	u.mouseEnabled = true
	u.View()
	require.False(t, u.status.badgeArea.Empty(), "the badge opens the menu, so it shows in code mode too")
	return u, ws
}

// screenPos returns where text first appears on a frame's screen.
func screenPos(t *testing.T, v tea.View, text string) (int, int) {
	t.Helper()
	for y, line := range strings.Split(ansi.Strip(v.Content), "\n") {
		if i := strings.Index(line, text); i >= 0 {
			return ansi.StringWidth(line[:i]), y
		}
	}
	t.Fatalf("%q is not on screen", text)
	return 0, 0
}

func TestModeBadgeOpensModeMenu(t *testing.T) {
	t.Parallel()
	u, _ := newModeMenuTestUI(t)
	badge := u.status.badgeArea

	u.Update(tea.MouseClickMsg(tea.Mouse{X: badge.Min.X, Y: badge.Min.Y, Button: tea.MouseLeft}))
	require.True(t, u.dialog.ContainsDialog(dialog.ModeMenuID))
	v := u.View()
	require.Equal(t, tea.MouseModeAllMotion, v.MouseMode, "the menu follows the pointer")
	require.Contains(t, ansi.Strip(v.Content), "CODE MODE ▾", "the badge shows its menu is open")
	require.Contains(t, ansi.Strip(v.Content), "1-4 pick", "the status bar shows the menu's keys")

	u.Update(tea.MouseReleaseMsg(tea.Mouse{X: badge.Min.X, Y: badge.Min.Y, Button: tea.MouseLeft}))
	require.True(t, u.dialog.ContainsDialog(dialog.ModeMenuID), "a click on the badge leaves the menu open")

	u.Update(tea.MouseClickMsg(tea.Mouse{X: badge.Min.X, Y: badge.Min.Y, Button: tea.MouseLeft}))
	require.False(t, u.dialog.ContainsDialog(dialog.ModeMenuID), "clicking the badge again closes the menu")
	require.Contains(t, ansi.Strip(u.View().Content), "CODE MODE ▴")
}

// Pressing the badge, dragging onto a mode and letting go picks the mode,
// which takes the UI routing the release to the menu.
func TestModeMenuDragToPickThroughUpdate(t *testing.T) {
	t.Parallel()
	u, ws := newModeMenuTestUI(t)
	badge := u.status.badgeArea

	u.Update(tea.MouseClickMsg(tea.Mouse{X: badge.Min.X, Y: badge.Min.Y, Button: tea.MouseLeft}))
	x, y := screenPos(t, u.View(), "YOLO")
	u.Update(tea.MouseMotionMsg(tea.Mouse{X: x, Y: y, Button: tea.MouseLeft}))
	u.Update(tea.MouseReleaseMsg(tea.Mouse{X: x, Y: y, Button: tea.MouseLeft}))

	require.False(t, u.dialog.ContainsDialog(dialog.ModeMenuID))
	require.Equal(t, permission.PermissionModeYolo, ws.permMode)
}

// The menu's key toggles it, and the mode keys keep working while it is
// open: they close it and do what they always do.
func TestModeMenuKeysThroughUpdate(t *testing.T) {
	t.Parallel()
	altM := tea.KeyPressMsg{Code: 'm', Mod: tea.ModAlt}

	u, ws := newModeMenuTestUI(t)
	u.Update(altM)
	require.True(t, u.dialog.ContainsDialog(dialog.ModeMenuID))
	u.Update(altM)
	require.False(t, u.dialog.ContainsDialog(dialog.ModeMenuID), "the key that opens the menu closes it")

	u.Update(altM)
	u.Update(tea.KeyPressMsg{Code: 'y', Mod: tea.ModCtrl})
	require.False(t, u.dialog.ContainsDialog(dialog.ModeMenuID))
	require.Equal(t, permission.PermissionModeYolo, ws.permMode, "ctrl+y still toggles YOLO")

	u.Update(altM)
	u.Update(tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift})
	require.False(t, u.dialog.ContainsDialog(dialog.ModeMenuID))
	require.Equal(t, permission.PermissionModeNormal, ws.permMode, "shift+tab still cycles YOLO back to code")

	u.Update(altM)
	u.Update(tea.KeyPressMsg{Code: '2', Text: "2"})
	require.False(t, u.dialog.ContainsDialog(dialog.ModeMenuID))
	require.True(t, u.modeSwitching, "picking plan switches agents")
}

func TestModeMenuOnlyWithAnEditor(t *testing.T) {
	t.Parallel()
	u, _ := newModeMenuTestUI(t)
	u.state = uiInitialize
	u.openModeMenu(false)
	require.False(t, u.dialog.ContainsDialog(dialog.ModeMenuID))
}
