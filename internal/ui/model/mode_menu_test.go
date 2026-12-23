package model

import (
	"cmp"
	"errors"
	"fmt"
	"image"
	"strings"
	"testing"
	"time"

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
		{uiInputModeCode, permission.PermissionModeNormal, dialog.ModeNormal},
		{uiInputModeCode, permission.PermissionModeAuto, dialog.ModeAuto},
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
		{"code to auto", code, normal, dialog.ModeAuto, code, permission.PermissionModeAuto, noSwitch, util.InfoTypeAuto},
		{"code to yolo", code, normal, dialog.ModeYolo, code, yolo, noSwitch, util.InfoTypeYolo},
		{"code to sysadmin", code, normal, dialog.ModeSysadmin, code, sysadmin, noSwitch, util.InfoTypeSysadmin},
		{"yolo to code", code, yolo, dialog.ModeNormal, code, normal, noSwitch, util.InfoTypeCode},
		{"yolo to plan keeps the permission mode", code, yolo, dialog.ModePlan, plan, yolo, planner, util.InfoTypePlan},
		{"plan to yolo", plan, normal, dialog.ModeYolo, code, yolo, coder, util.InfoTypeYolo},
		{"plan to code drops a carried mode", plan, sysadmin, dialog.ModeNormal, code, normal, coder, util.InfoTypeCode},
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
	require.False(t, u.status.badgeArea.Empty(), "the badge opens the menu, so it shows in normal mode too")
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
	require.Contains(t, ansi.Strip(v.Content), "▲ NORMAL", "the badge points at its open menu")
	require.Contains(t, ansi.Strip(v.Content), "1-5 pick", "the status bar shows the menu's keys")

	u.Update(tea.MouseReleaseMsg(tea.Mouse{X: badge.Min.X, Y: badge.Min.Y, Button: tea.MouseLeft}))
	require.True(t, u.dialog.ContainsDialog(dialog.ModeMenuID), "a click on the badge leaves the menu open")

	u.Update(tea.MouseClickMsg(tea.Mouse{X: badge.Min.X, Y: badge.Min.Y, Button: tea.MouseLeft}))
	require.False(t, u.dialog.ContainsDialog(dialog.ModeMenuID), "clicking the badge again closes the menu")
	require.Contains(t, ansi.Strip(u.View().Content), "▼ NORMAL")
}

// Pressing the badge, dragging onto a mode and letting go picks the mode,
// which takes the UI routing the release to the menu.
func TestModeMenuDragToPickThroughUpdate(t *testing.T) {
	t.Parallel()
	u, ws := newModeMenuTestUI(t)
	badge := u.status.badgeArea

	u.Update(tea.MouseClickMsg(tea.Mouse{X: badge.Min.X, Y: badge.Min.Y, Button: tea.MouseLeft}))
	x, y := screenPos(t, u.View(), "YOLO MODE")
	u.Update(tea.MouseMotionMsg(tea.Mouse{X: x, Y: y, Button: tea.MouseLeft}))
	u.Update(tea.MouseReleaseMsg(tea.Mouse{X: x, Y: y, Button: tea.MouseLeft}))

	require.False(t, u.dialog.ContainsDialog(dialog.ModeMenuID))
	require.Equal(t, permission.PermissionModeYolo, ws.permMode)
}

// A press on the badge whose release went astray while the window was away
// leaves the menu waiting for a drag. The click that focuses the window
// again still picks nothing, release and all.
func TestModeMenuIgnoresClickFocusingWindow(t *testing.T) {
	t.Parallel()
	u, ws := newModeMenuTestUI(t)
	badge := u.status.badgeArea

	u.Update(tea.MouseClickMsg(tea.Mouse{X: badge.Min.X, Y: badge.Min.Y, Button: tea.MouseLeft}))
	x, y := screenPos(t, u.View(), "YOLO MODE")
	u.Update(tea.BlurMsg{})
	u.Update(tea.FocusMsg{})
	yolo := tea.Mouse{X: x, Y: y, Button: tea.MouseLeft}
	u.Update(tea.MouseClickMsg(yolo))
	u.Update(tea.MouseReleaseMsg(yolo))

	require.True(t, u.dialog.ContainsDialog(dialog.ModeMenuID))
	require.NotEqual(t, permission.PermissionModeYolo, ws.permMode)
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
	require.Equal(t, permission.PermissionModeAuto, ws.permMode, "ctrl+y still walks the permission modes")

	u.Update(altM)
	u.Update(tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift})
	require.False(t, u.dialog.ContainsDialog(dialog.ModeMenuID))
	require.Equal(t, permission.PermissionModeAuto, ws.permMode, "shift+tab leaves the permission mode alone")
	require.True(t, u.modeSwitching, "shift+tab still switches to planning")

	u, _ = newModeMenuTestUI(t)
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

// defaultModeWorkspace applies writes to default_mode the way a reload of
// the config does, where a project's own default wins over the global one.
type defaultModeWorkspace struct {
	*testWorkspace
	project config.DefaultMode
	err     error
	writes  []string
}

func (w *defaultModeWorkspace) SetConfigField(scope config.Scope, key string, value any) error {
	if w.err != nil {
		return w.err
	}
	w.writes = append(w.writes, fmt.Sprintf("%v %s=%v", scope, key, value))
	w.cfg.Options.DefaultMode = cmp.Or(w.project, config.DefaultMode(value.(string)))
	return nil
}

func newDefaultModeTestUI(t *testing.T, def config.DefaultMode) (*UI, *defaultModeWorkspace) {
	t.Helper()
	u, ws := newModeMenuTestUI(t)
	ws.cfg.Options = &config.Options{DefaultMode: def}
	dws := &defaultModeWorkspace{testWorkspace: ws}
	u.com.Workspace = dws
	return u, dws
}

func TestModeMenuTagsTheConfiguredDefault(t *testing.T) {
	t.Parallel()
	u, _ := newDefaultModeTestUI(t, config.DefaultModeSysadmin)
	u.Update(tea.KeyPressMsg{Code: 'm', Mod: tea.ModAlt})
	_, y := screenPos(t, u.View(), "(default)")
	_, sysadminY := screenPos(t, u.View(), "SYSADMIN MODE")
	require.Equal(t, sysadminY, y)
}

// Shift with a number makes that mode the default: it is saved to the
// global config, the menu stays open with the tag moved, and the mode in
// use does not change.
func TestSetDefaultModeThroughUpdate(t *testing.T) {
	t.Parallel()
	u, ws := newDefaultModeTestUI(t, "")
	u.Update(tea.KeyPressMsg{Code: 'm', Mod: tea.ModAlt})

	_, cmd := u.Update(tea.KeyPressMsg{Code: '4', Text: "$", Mod: tea.ModShift})
	require.Equal(t, []string{fmt.Sprintf("%v options.default_mode=yolo", config.ScopeGlobal)}, ws.writes)
	require.True(t, u.dialog.ContainsDialog(dialog.ModeMenuID), "the menu stays open")
	require.Equal(t, dialog.ModeNormal, u.currentMode(), "setting the default does not switch modes")
	_, y := screenPos(t, u.View(), "(default)")
	_, yoloY := screenPos(t, u.View(), "YOLO MODE")
	require.Equal(t, yoloY, y, "the tag moves to the new default")
	require.Contains(t, findInfo(t, cmd).Msg, "starts in YOLO mode")
}

func TestSetDefaultModeOverriddenByProject(t *testing.T) {
	t.Parallel()
	u, ws := newDefaultModeTestUI(t, config.DefaultModePlan)
	ws.project = config.DefaultModePlan

	info := u.setDefaultMode(dialog.ModeYolo)().(util.InfoMsg)
	require.Equal(t, util.InfoTypeWarn, info.Type)
	require.Contains(t, info.Msg, "Plan mode")
	require.Equal(t, dialog.ModePlan, u.defaultMode())
}

func TestSetDefaultModeWriteFails(t *testing.T) {
	t.Parallel()
	u, ws := newDefaultModeTestUI(t, "")
	ws.err = errors.New("read-only config")

	info := u.setDefaultMode(dialog.ModeSysadmin)().(util.InfoMsg)
	require.Equal(t, util.InfoTypeError, info.Type)
	require.Equal(t, dialog.ModeNormal, u.defaultMode())
}

// findInfo runs cmd and returns the status message it reports.
func findInfo(t *testing.T, cmd tea.Cmd) util.InfoMsg {
	t.Helper()
	require.NotNil(t, cmd)
	var found []util.InfoMsg
	var walk func(tea.Msg)
	walk = func(msg tea.Msg) {
		switch msg := msg.(type) {
		case util.InfoMsg:
			found = append(found, msg)
		case tea.BatchMsg:
			for _, c := range msg {
				if c != nil {
					walk(c())
				}
			}
		}
	}
	walk(cmd())
	require.Len(t, found, 1)
	return found[0]
}

func TestSetDefaultModeByShiftClick(t *testing.T) {
	t.Parallel()
	u, ws := newDefaultModeTestUI(t, "")
	u.Update(tea.KeyPressMsg{Code: 'm', Mod: tea.ModAlt})
	x, y := screenPos(t, u.View(), "SYSADMIN MODE")

	click := tea.MouseClickMsg(tea.Mouse{X: x, Y: y, Button: tea.MouseLeft, Mod: tea.ModShift})
	u.Update(click)
	require.Empty(t, ws.writes, "Sysadmin waits for a second request")
	require.Contains(t, ansi.Strip(u.View().Content), "(again to confirm)")
	require.Equal(t, image.Pt(x, y), u.lastActivation.cell)
	require.False(t, u.lastActivation.at.IsZero())
	// Keep the second click within the double-click time on a slow machine.
	u.lastActivation.at = time.Now().Add(time.Hour)
	u.Update(click)
	require.Empty(t, ws.writes, "a habitual double-click does not confirm it")
	u.lastActivation = clickActivation{}
	u.Update(click)
	require.Equal(t, config.DefaultModeSysadmin, ws.cfg.Options.DefaultMode)
	require.True(t, u.dialog.ContainsDialog(dialog.ModeMenuID))
	require.Equal(t, dialog.ModeNormal, u.currentMode())
}

// Terminals keep shift+click for their own selection, so a right-click is
// the mouse way to set the default that reliably reaches Crush.
func TestSetDefaultModeByRightClick(t *testing.T) {
	t.Parallel()
	u, ws := newDefaultModeTestUI(t, "")
	u.Update(tea.KeyPressMsg{Code: 'm', Mod: tea.ModAlt})
	x, y := screenPos(t, u.View(), "PLAN MODE")

	u.Update(tea.MouseClickMsg(tea.Mouse{X: x, Y: y, Button: tea.MouseRight}))
	require.Equal(t, config.DefaultModePlan, ws.cfg.Options.DefaultMode)
	require.True(t, u.dialog.ContainsDialog(dialog.ModeMenuID))
	require.Equal(t, dialog.ModeNormal, u.currentMode())
}

// While the menu is open it asks the terminal to report every key by where
// it sits, which makes its number keys work on any layout, and stops when it
// closes.
func TestModeMenuAsksForKeyPositions(t *testing.T) {
	t.Parallel()
	u, _ := newModeMenuTestUI(t)
	require.Equal(t, tea.KeyboardEnhancements{}, u.View().KeyboardEnhancements)
	u.Update(tea.KeyPressMsg{Code: 'm', Mod: tea.ModAlt})
	ke := u.View().KeyboardEnhancements
	require.True(t, ke.ReportAlternateKeys && ke.ReportAllKeysAsEscapeCodes && ke.ReportAssociatedText)
	u.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	require.Equal(t, tea.KeyboardEnhancements{}, u.View().KeyboardEnhancements)
}

// Shift and a number reaches Crush as a plain symbol where the terminal does
// not speak the kitty keyboard protocol, as in tmux, so only there is that
// symbol read as on a US keyboard.
func TestModeMenuShiftNumberWithoutKeyPositions(t *testing.T) {
	t.Parallel()
	u, ws := newDefaultModeTestUI(t, "")
	u.Update(tea.KeyPressMsg{Code: 'm', Mod: tea.ModAlt})
	u.Update(tea.KeyPressMsg{Code: '@', Text: "@"})
	require.Equal(t, config.DefaultModePlan, ws.cfg.Options.DefaultMode)

	u.Update(tea.KeyboardEnhancementsMsg{Flags: 1})
	u.Update(tea.KeyPressMsg{Code: '#', Text: "#"})
	require.Equal(t, config.DefaultModePlan, ws.cfg.Options.DefaultMode, "a terminal that reports positions types # with AltGr on some layouts")
}
