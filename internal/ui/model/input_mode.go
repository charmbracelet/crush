package model

import (
	"context"
	"errors"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/charmbracelet/crush/internal/ui/util"
)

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
	return dialog.ModeNormal
}

// selectMode switches to target. Plan keeps the permission mode, while each
// coding mode codes with exactly its own. Only moving between planning and
// coding switches agents, so only that waits for the agent to finish.
func (m *UI) selectMode(target dialog.Mode) tea.Cmd {
	if target == m.currentMode() {
		return nil
	}
	if target == dialog.ModePlan {
		return m.setInputMode(modeSwitch{mode: uiInputModePlan})
	}
	perm := modePermission(target)
	if m.mode == uiInputModePlan {
		return m.setInputMode(modeSwitch{mode: uiInputModeCode, perm: &perm})
	}
	if m.modeSwitching {
		return reportModeSwitching()
	}
	m.setPermissionMode(perm)
	return modeBanner(uiInputModeCode, perm)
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

// toggleInputMode advances the Shift+Tab cycle: code, plan, YOLO, code.
// Sysadmin is not a stop, but leaves for code as YOLO does.
func (m *UI) toggleInputMode() tea.Cmd {
	switch m.currentMode() {
	case dialog.ModePlan:
		return m.switchPlanToYolo()
	case dialog.ModeNormal:
		return m.selectMode(dialog.ModePlan)
	default:
		return m.selectMode(dialog.ModeNormal)
	}
}

// carriedYolo is the permission mode to set when leaving plan mode to code
// with YOLO: nil when a permissive mode was carried into the plan, as that
// one, sysadmin included, is kept.
func (m *UI) carriedYolo() *permission.PermissionMode {
	if m.permModeCached() != permission.PermissionModeNormal {
		return nil
	}
	return new(permission.PermissionModeYolo)
}

// switchPlanToYolo leaves plan mode for coding with YOLO.
func (m *UI) switchPlanToYolo() tea.Cmd {
	return m.setInputMode(modeSwitch{mode: uiInputModeCode, perm: m.carriedYolo()})
}

// toggleYolo flips YOLO. It only exists while coding, so turning it on from
// plan mode leaves plan mode.
func (m *UI) toggleYolo() tea.Cmd {
	if m.mode == uiInputModePlan {
		return m.switchPlanToYolo()
	}
	return m.togglePermissionMode(permission.PermissionModeYolo)
}

// togglePermissionMode flips the permission mode between target and normal
// and announces it, with the same banner as the Shift+Tab cycle when target
// turns on.
func (m *UI) togglePermissionMode(target permission.PermissionMode) tea.Cmd {
	if m.modeSwitching {
		return reportModeSwitching()
	}
	if m.com.Workspace.PermissionMode() == target {
		m.setPermissionMode(permission.PermissionModeNormal)
		if target == permission.PermissionModeSysadmin {
			return util.ReportInfo("Sysadmin mode disabled")
		}
		return util.ReportInfo("Yolo mode disabled")
	}
	m.setPermissionMode(target)
	return modeBanner(uiInputModeCode, target)
}

// Mode banner copy shown in the status bar after switching modes.
const (
	planModeBannerMsg     = "Plan with Crush before generating any code."
	yoloModeBannerMsg     = "System level commands stay blocked. The rest run unprompted."
	sysadminModeBannerMsg = "All commands are unblocked. Use wisely."
	codeModeBannerMsg     = "Back to coding. Tools that need permission ask first."
)

// modeBanner announces the mode the UI just landed in.
func modeBanner(mode uiInputMode, perm permission.PermissionMode) tea.Cmd {
	switch {
	case mode == uiInputModePlan:
		return util.CmdHandler(util.InfoMsg{Type: util.InfoTypePlan, Msg: planModeBannerMsg})
	case perm == permission.PermissionModeSysadmin:
		return util.CmdHandler(util.InfoMsg{Type: util.InfoTypeSysadmin, Msg: sysadminModeBannerMsg})
	case perm == permission.PermissionModeYolo:
		return util.CmdHandler(util.InfoMsg{Type: util.InfoTypeYolo, Msg: yoloModeBannerMsg})
	default:
		return util.CmdHandler(util.InfoMsg{Type: util.InfoTypeCode, Msg: codeModeBannerMsg})
	}
}

// reportModeSwitching says a mode switch is still in flight.
func reportModeSwitching() tea.Cmd {
	return util.ReportInfo("Switching input mode, one moment...")
}

// modeSwitch asks for a switch of the main agent.
type modeSwitch struct {
	mode uiInputMode
	// perm is the permission mode to switch to; nil leaves it alone.
	perm *permission.PermissionMode
	// continueSessionID is the session to implement its plan in afterwards.
	continueSessionID string
}

// modeSwitchedMsg reports that the switch started by setInputMode finished.
type modeSwitchedMsg struct {
	mode              uiInputMode
	continueSessionID string
	// perm is the permission mode the switch wrote, if any.
	perm *permission.PermissionMode
	// landed is set once the main agent changed, even if err is not nil
	// because refreshing its model failed after that.
	landed bool
	err    error
}

var errSwitchWhileBusy = errors.New("agent is busy")

func reportSwitchWhileBusy() tea.Cmd {
	return util.ReportWarn("Agent is busy, please wait before switching input mode...")
}

// setInputMode switches the main agent, unless a run or another switch is
// active. The switch runs in a command, as it is an HTTP round trip in
// client/server mode.
func (m *UI) setInputMode(sw modeSwitch) tea.Cmd {
	if m.modeSwitching {
		return reportModeSwitching()
	}
	// A run that just ended leaves the cache busy but invalidated until the
	// next probe, so then only the workspace knows. It does not know yet of
	// a prompt still being submitted.
	cachedBusy := m.agentBusyCache.val && !m.agentBusyCache.invalidated()
	if m.bang.busy() || m.pending.submitting || cachedBusy {
		return reportSwitchWhileBusy()
	}
	agentID := config.AgentPlan
	if sw.mode == uiInputModeCode {
		agentID = config.AgentCoder
	}

	m.modeSwitching = true
	ws := m.com.Workspace
	current := m.permModeCached()
	return func() tea.Msg {
		msg := modeSwitchedMsg{mode: sw.mode, continueSessionID: sw.continueSessionID}
		if ws.AgentIsBusy() {
			msg.err = errSwitchWhileBusy
			return msg
		}
		// The new agent can start a turn as soon as it is the main one, so
		// a stricter mode goes first and a more permissive one last. Either
		// of the two known modes can trail the real one.
		if sw.perm != nil && *sw.perm < max(current, ws.PermissionMode()) {
			ws.PermissionSetMode(*sw.perm)
			msg.perm = sw.perm
		}
		if msg.err = ws.AgentSetMain(agentID); msg.err != nil {
			return msg
		}
		msg.landed = true
		if sw.perm != nil && msg.perm == nil {
			ws.PermissionSetMode(*sw.perm)
			msg.perm = sw.perm
		}
		msg.err = ws.UpdateAgentModel(context.Background())
		return msg
	}
}

// applyModeSwitch finalizes an input-mode switch once the backend has
// settled. The mode only changes if the main agent did, so the editor never
// claims a mode the agent is not in.
func (m *UI) applyModeSwitch(msg modeSwitchedMsg) []tea.Cmd {
	m.modeSwitching = false
	if msg.landed {
		m.mode = msg.mode
		m.modeAdopted = false
	}
	if msg.perm != nil {
		m.permModeCache.set(*msg.perm)
	}
	// A probe from before the switch would undo both.
	m.busyFetchGen++
	m.setEditorPrompt(m.permModeCached())

	cmds := m.modeSwitchOutcome(msg)
	if m.resetModeAfterSwitch {
		m.resetModeAfterSwitch = false
		cmds = append(cmds, m.resetPlanModeState())
	}
	return cmds
}

// modeSwitchOutcome announces a finished switch and starts the work that
// waited for it.
func (m *UI) modeSwitchOutcome(msg modeSwitchedMsg) []tea.Cmd {
	if errors.Is(msg.err, errSwitchWhileBusy) {
		return []tea.Cmd{reportSwitchWhileBusy()}
	}
	if msg.err != nil {
		return []tea.Cmd{util.ReportError(msg.err)}
	}
	var cmds []tea.Cmd
	if msg.continueSessionID != "" && m.session != nil && m.session.ID == msg.continueSessionID {
		cmds = append(cmds, m.sendMessageInternal("Implement the plan.", true))
	}
	return append(cmds, modeBanner(msg.mode, m.permModeCached()))
}

// followMainAgent adopts the input mode of the workspace's main agent and
// reports whether the mode changed. Every client of a server workspace
// shares that agent, so this is how a switch another client made shows
// here. It never switches the agent itself, and it leaves the mode alone
// while this client's own switch is in flight or when the agent is unknown,
// as with a server too old to report it.
func (m *UI) followMainAgent(agent string) bool {
	if m.modeSwitching {
		return false
	}
	mode := m.mode
	switch agent {
	case config.AgentCoder:
		mode = uiInputModeCode
	case config.AgentPlan:
		mode = uiInputModePlan
	}
	if mode == m.mode {
		return false
	}
	m.mode = mode
	m.modeAdopted = true
	return true
}
