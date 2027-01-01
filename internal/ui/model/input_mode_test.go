package model

import (
	"errors"
	"fmt"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/charmbracelet/crush/internal/ui/util"
	"github.com/charmbracelet/crush/internal/workspace"
	"github.com/stretchr/testify/require"
)

func TestModeSwitchKeepsPermissionChangedMeanwhile(t *testing.T) {
	t.Parallel()
	u, ws := newPlanUI(t, "sess-1")
	u.mode = uiInputModeCode
	seedYolo(u, ws, true)

	cmd := u.selectMode(dialog.ModePlan)
	// As when another client changes the shared mode.
	u.setPermissionMode(permission.PermissionModeNormal)
	applyModeSwitchMsg(u, cmd)
	require.Equal(t, uiInputModePlan, u.mode)
	require.Equal(t, permission.PermissionModeNormal, ws.permMode)
}

func TestPermissionTogglesWaitForModeSwitch(t *testing.T) {
	t.Parallel()
	for _, toggle := range []func(*UI) tea.Cmd{
		(*UI).toggleYolo,
		func(u *UI) tea.Cmd { return u.togglePermissionMode(permission.PermissionModeSysadmin) },
	} {
		u, ws := newPlanUI(t, "sess-1")
		u.mode = uiInputModeCode
		seedYolo(u, ws, true)
		u.modeSwitching = true

		info, ok := toggle(u)().(util.InfoMsg)
		require.True(t, ok)
		require.Equal(t, util.InfoTypeInfo, info.Type)
		require.Equal(t, permission.PermissionModeYolo, ws.permMode)
	}
}

// Declining a permissive mode holds however the switch fails. An error can
// also mean the reply was lost after the agent switched, and the next busy
// probe would then follow it into coding with the mode the user declined.
func TestFailedModeSwitchStillLowersPermission(t *testing.T) {
	t.Parallel()
	boom := errors.New("boom")
	for name, start := range map[string]func(*UI) tea.Cmd{
		"menu": func(u *UI) tea.Cmd { return u.selectMode(dialog.ModeNormal) },
		"handoff": func(u *UI) tea.Cmd {
			u.openPlanHandoff()
			return u.activeInline.(*dialog.PlanHandoffInline).OnConfirm(false)
		},
	} {
		for _, landed := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s landed=%v", name, landed), func(t *testing.T) {
				t.Parallel()
				u, ws := newPlanUI(t, "sess-1")
				ws.agentReady = true
				u.setPermissionMode(permission.PermissionModeSysadmin)
				wantMode, wantPerm := uiInputModePlan, permission.PermissionModeNormal
				if landed {
					ws.updateErr = boom
					wantMode = uiInputModeCode
				} else {
					ws.setMainErr = boom
				}

				cmds := applyModeSwitchMsg(u, start(u))
				require.Len(t, cmds, 1, "only the error is reported, and no plan is started")
				info, ok := cmds[0]().(util.InfoMsg)
				require.True(t, ok)
				require.Equal(t, util.InfoTypeError, info.Type)
				require.Equal(t, wantMode, u.mode)
				require.Equal(t, wantPerm, ws.permMode)
				require.Equal(t, wantPerm, u.permModeCached())
			})
		}
	}
}

func TestSecondModeSwitchWaitsForTheFirst(t *testing.T) {
	t.Parallel()
	u, ws := newPlanUI(t, "sess-1")
	u.setPlanReadyPending("sess-1")
	u.openPlanHandoff()
	u.modeSwitching = true

	info, ok := u.activeInline.(*dialog.PlanHandoffInline).OnConfirm(true)().(util.InfoMsg)
	require.True(t, ok)
	require.Equal(t, util.InfoTypeInfo, info.Type)
	require.Empty(t, ws.setMainCalledWith)
	require.Equal(t, "sess-1", u.planReadySessionID, "the handoff can be reopened")
}

func TestPlanHandoffYoloKeepsSysadmin(t *testing.T) {
	t.Parallel()
	u, ws := newPlanUI(t, "sess-1")
	u.setPermissionMode(permission.PermissionModeSysadmin)
	u.openPlanHandoff()
	applyModeSwitchMsg(u, u.activeInline.(*dialog.PlanHandoffInline).OnConfirm(true))
	require.Equal(t, permission.PermissionModeSysadmin, ws.permMode)
}

// Unlike YOLO, sysadmin toggles in place while planning.
func TestToggleSysadminStaysInPlanMode(t *testing.T) {
	t.Parallel()
	u, ws := newPlanUI(t, "sess-1")
	u.handleDialogAction(dialog.ActionToggleSysadminMode{})
	require.Equal(t, uiInputModePlan, u.mode)
	require.Equal(t, permission.PermissionModeSysadmin, ws.permMode)
	require.Empty(t, ws.setMainCalledWith)
}

func TestBlockedPlanHandoffCanBeReopened(t *testing.T) {
	t.Parallel()
	u, ws := newPlanUI(t, "sess-1")
	u.setPlanReadyPending("sess-1")
	u.agentBusyCache.set(true)
	u.openPlanHandoff()

	info, ok := u.activeInline.(*dialog.PlanHandoffInline).OnConfirm(true)().(util.InfoMsg)
	require.True(t, ok)
	require.Equal(t, util.InfoTypeWarn, info.Type)
	require.Equal(t, "sess-1", u.planReadySessionID)
	require.Equal(t, permission.PermissionModeNormal, ws.permMode)
	require.Empty(t, ws.setMainCalledWith)
}

// The new main agent can start a turn before this client hears back, so it
// must never do so with more permission than was asked for.
func TestModeSwitchOrdersPermissionAroundTheAgent(t *testing.T) {
	t.Parallel()
	const (
		normal   = permission.PermissionModeNormal
		yolo     = permission.PermissionModeYolo
		sysadmin = permission.PermissionModeSysadmin
	)
	for _, tc := range []struct {
		name         string
		from         permission.PermissionMode
		target       dialog.Mode
		atSwitch, to permission.PermissionMode
	}{
		{"lowered first", sysadmin, dialog.ModeNormal, normal, normal},
		{"lowered to yolo first", sysadmin, dialog.ModeYolo, yolo, yolo},
		{"raised after", normal, dialog.ModeSysadmin, normal, sysadmin},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			u, ws := newPlanUI(t, "sess-1")
			u.setPermissionMode(tc.from)
			applyModeSwitchMsg(u, u.selectMode(tc.target))
			require.Equal(t, tc.atSwitch, ws.permAtSetMain)
			require.Equal(t, tc.to, ws.permMode)
		})
	}
}

func TestFailedModeSwitchNeverRaisesPermission(t *testing.T) {
	t.Parallel()
	u, ws := newPlanUI(t, "sess-1")
	ws.setMainErr = errors.New("boom")
	applyModeSwitchMsg(u, u.selectMode(dialog.ModeSysadmin))
	require.Equal(t, uiInputModePlan, u.mode)
	require.Equal(t, permission.PermissionModeNormal, ws.permMode)
}

// The busy cache still says busy when a finished plan opens the handoff, so
// answering before the next probe must ask the workspace.
func TestPlanHandoffRightAfterTheRun(t *testing.T) {
	t.Parallel()
	for _, stillBusy := range []bool{false, true} {
		t.Run(fmt.Sprintf("stillBusy=%v", stillBusy), func(t *testing.T) {
			t.Parallel()
			u, ws := newPlanUI(t, "sess-1")
			ws.agentReady = true
			ws.agentBusy = stillBusy
			u.setPermissionMode(permission.PermissionModeSysadmin)
			u.agentBusyCache.set(true)
			u.endPendingTurn("sess-1")
			u.setPlanReadyPending("sess-1")
			u.openPlanHandoff()
			require.True(t, u.isAgentBusy(), "no probe has landed yet")

			cmds := applyModeSwitchMsg(u, u.activeInline.(*dialog.PlanHandoffInline).OnConfirm(false))
			if !stillBusy {
				require.Equal(t, uiInputModeCode, u.mode)
				require.Empty(t, u.planReadySessionID, "the plan is being implemented")
				return
			}
			require.Len(t, cmds, 1)
			info, ok := cmds[0]().(util.InfoMsg)
			require.True(t, ok)
			require.Equal(t, util.InfoTypeWarn, info.Type)
			require.Equal(t, uiInputModePlan, u.mode)
			require.Equal(t, permission.PermissionModeSysadmin, ws.permMode, "a refused switch changes nothing")
			require.Equal(t, "sess-1", u.planReadySessionID)
			require.Empty(t, ws.setMainCalledWith)
		})
	}
}

// A session switched to during a mode switch still starts in the default
// mode, whichever way the mode switch was heading.
func TestSessionChangeDuringModeSwitchResetsMode(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		defaultMode config.DefaultMode
		from, want  uiInputMode
		target      dialog.Mode
	}{
		{"default code", config.DefaultModeNormal, uiInputModeCode, uiInputModeCode, dialog.ModePlan},
		{"default plan", config.DefaultModePlan, uiInputModePlan, uiInputModePlan, dialog.ModeYolo},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			u, ws := newPlanUI(t, "sess-1")
			ws.cfg.Options = &config.Options{DefaultMode: tc.defaultMode}
			u.mode = tc.from

			first := u.selectMode(tc.target)
			require.Nil(t, u.resetPlanModeState(), "the switch in flight goes first")
			cmds := applyModeSwitchMsg(u, first)
			require.True(t, u.modeSwitching, "the reset follows")
			applyModeSwitchMsg(u, cmds[len(cmds)-1])
			require.Equal(t, tc.want, u.mode)
			require.False(t, u.resetModeAfterSwitch)
		})
	}
}

// In client/server mode the workspace's permission mode trails a write until
// the server's event arrives.
type trailingPermWorkspace struct{ *testWorkspace }

func (trailingPermWorkspace) PermissionMode() permission.PermissionMode {
	return permission.PermissionModeNormal
}

func TestModeSwitchLowersFirstWhenTheWorkspaceTrails(t *testing.T) {
	t.Parallel()
	u, ws := newPlanUI(t, "sess-1")
	u.com.Workspace = trailingPermWorkspace{ws}
	u.setPermissionMode(permission.PermissionModeSysadmin)
	applyModeSwitchMsg(u, u.selectMode(dialog.ModeNormal))
	require.Equal(t, config.AgentCoder, ws.setMainCalledWith)
	require.Equal(t, permission.PermissionModeNormal, ws.permAtSetMain)
}

// Keeping the carried mode must not bring it back after another client
// lowered it.
func TestLeavingPlanKeepsAnotherClientsLowering(t *testing.T) {
	t.Parallel()
	u, ws := newPlanUI(t, "sess-1")
	u.setPermissionMode(permission.PermissionModeSysadmin)
	cmd := u.toggleInputMode()
	ws.PermissionSetMode(permission.PermissionModeNormal)
	applyModeSwitchMsg(u, cmd)
	require.Equal(t, uiInputModeCode, u.mode)
	require.Equal(t, permission.PermissionModeNormal, ws.permMode)
}

// The workspace may not report a prompt as busy until it is submitted, and
// events in between, a reconnect among them, invalidate the cache. After
// that the workspace decides, so a turn whose completion never arrives does
// not keep the mode from switching.
func TestModeSwitchWaitsForAPromptBeingSubmitted(t *testing.T) {
	t.Parallel()
	u, ws := newPlanUI(t, "sess-1")
	ws.agentReady = true
	require.NotNil(t, u.sendMessage("plan this"))
	u.handleConnectionEvent(workspace.ConnectionEvent{State: workspace.ConnectionRecovered})

	info, ok := u.toggleInputMode()().(util.InfoMsg)
	require.True(t, ok)
	require.Equal(t, util.InfoTypeWarn, info.Type)
	require.Empty(t, ws.setMainCalledWith)

	u.Update(agentRunSubmittedMsg{sessionID: "sess-1"})
	require.Equal(t, "sess-1", u.pending.sessionID, "no completion arrived")
	applyModeSwitchMsg(u, u.toggleInputMode())
	require.Equal(t, uiInputModeCode, u.mode)
	require.Equal(t, config.AgentCoder, ws.setMainCalledWith)
}

// Another client can raise the mode without this client's cache knowing.
func TestModeSwitchLowersFirstWhenTheCacheTrails(t *testing.T) {
	t.Parallel()
	u, ws := newPlanUI(t, "sess-1")
	ws.PermissionSetMode(permission.PermissionModeSysadmin)
	applyModeSwitchMsg(u, u.selectMode(dialog.ModeNormal))
	require.Equal(t, config.AgentCoder, ws.setMainCalledWith)
	require.Equal(t, permission.PermissionModeNormal, ws.permAtSetMain)
}
