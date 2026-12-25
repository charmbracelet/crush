package model

import (
	"context"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/goal"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/charmbracelet/crush/internal/ui/util"
)

type (
	loadedGoalMsg struct {
		goal     *goal.Goal
		revision uint64
	}
	goalSessionCreatedMsg struct {
		session   session.Session
		objective string
		err       error
	}
)

type goalCreatedMsg struct {
	goal      *goal.Goal
	sessionID string
	revision  uint64
	input     string
	err       error
}

func (m *UI) submitGoal(input string) tea.Cmd {
	if m.modeSwitching || m.isAgentBusy() {
		return util.ReportWarn("Agent is busy, please wait before setting a goal...")
	}
	if strings.TrimSpace(input) == "" {
		return util.ReportWarn("Please provide an objective for the goal.")
	}
	m.modeSwitching = true
	if m.hasSession() {
		return m.createGoal(m.session.ID, input)
	}
	return func() tea.Msg {
		s, err := m.com.Workspace.CreateSession(context.Background(), "New Session")
		return goalSessionCreatedMsg{session: s, objective: input, err: err}
	}
}

func (m *UI) createGoal(sessionID, input string) tea.Cmd {
	revision := m.goalRevision
	return func() tea.Msg {
		if err := m.com.Workspace.AgentReadyErr(); err != nil {
			return goalCreatedMsg{sessionID: sessionID, revision: revision, err: err, input: input}
		}
		g, err := m.com.Workspace.GoalSet(context.Background(), sessionID, strings.TrimSpace(input))
		return goalCreatedMsg{sessionID: sessionID, revision: revision, goal: g, input: input, err: err}
	}
}

// applyLoadedGoal restores active goals only after selecting their session.
func (m *UI) applyLoadedGoal(msg loadedGoalMsg) []tea.Cmd {
	if msg.revision != m.goalRevision || msg.goal == nil || !m.hasSession() || msg.goal.SessionID != m.session.ID {
		return nil
	}
	m.adoptGoalSnapshot(msg.goal)
	m.randomizePlaceholders()
	if m.currentGoal.Status != goal.GoalActive {
		return nil
	}
	return []tea.Cmd{m.goalTimerTickCmd()}
}

func (m *UI) applyGoalCreated(msg goalCreatedMsg) []tea.Cmd {
	m.modeSwitching = false
	if msg.sessionID != m.currentSessionID() || msg.revision != m.goalRevision {
		return nil
	}
	if msg.err != nil {
		if m.currentGoal == nil || m.currentGoal.Status == goal.GoalComplete {
			d := dialog.NewGoal(m.com, nil)
			d.Edit(msg.input, false)
			m.dialog.OpenDialog(d)
		}
		return []tea.Cmd{util.ReportError(msg.err)}
	}
	if msg.goal == nil || !m.hasSession() || msg.goal.SessionID != m.session.ID {
		return nil
	}
	m.adoptGoalSnapshot(msg.goal)
	m.randomizePlaceholders()
	m.invalidateBusyCaches()
	return []tea.Cmd{m.goalTimerTickCmd()}
}

func (m *UI) pauseGoal() tea.Cmd { return m.changeGoal(false) }
func (m *UI) clearGoal() tea.Cmd { return m.changeGoal(true) }

func (m *UI) changeGoal(clear bool) tea.Cmd {
	if !m.hasSession() {
		return util.ReportWarn("No goal for this session.")
	}
	if m.modeSwitching {
		return util.ReportWarn("Please wait for the input mode to finish switching...")
	}
	revision := m.goalRevision
	sessionID := m.session.ID
	goalID := ""
	if m.currentGoal != nil {
		goalID = m.currentGoal.GoalID
	}
	return func() tea.Msg {
		var g *goal.Goal
		var err error
		eventType := pubsub.UpdatedEvent
		if clear {
			g, err = m.com.Workspace.GoalClear(context.Background(), sessionID, goalID)
			eventType = pubsub.DeletedEvent
		} else {
			g, err = m.com.Workspace.GoalPause(context.Background(), sessionID)
		}
		if err != nil {
			return util.ReportError(err)()
		}
		if g == nil {
			return util.NewInfoMsg("No goal for this session.")
		}
		return goalChangeMsg{revision, pubsub.Event[goal.Goal]{Type: eventType, Payload: *g}}
	}
}

func (m *UI) resumeGoal() tea.Cmd {
	if m.currentGoal == nil || m.currentGoal.Status != goal.GoalPaused {
		return util.ReportWarn("No paused goal to resume.")
	}
	revision := m.goalRevision
	id := m.currentGoal.SessionID
	return func() tea.Msg {
		g, err := m.com.Workspace.GoalResume(context.Background(), id)
		if err != nil {
			return util.ReportError(err)()
		}
		if g == nil {
			return nil
		}
		return goalChangeMsg{revision, pubsub.Event[goal.Goal]{Type: pubsub.UpdatedEvent, Payload: *g}}
	}
}

// adoptGoalSnapshot never overwrites an event already received for this goal.
// A fast failure can publish its pause before GoalSet returns its active snapshot.
func (m *UI) adoptGoalSnapshot(g *goal.Goal) {
	if m.currentGoal == nil || m.currentGoal.GoalID != g.GoalID {
		m.currentGoal = g
	}
}

type goalEditFailed struct {
	action dialog.ActionGoalSave
	err    error
}

type goalEditReady struct {
	g      *goal.Goal
	resume bool
}

func (m *UI) beginGoalEdit() tea.Cmd {
	g := m.currentGoal
	if g == nil || g.Status == goal.GoalComplete {
		return nil
	}
	if g.Status == goal.GoalPaused {
		d := dialog.NewGoal(m.com, g)
		d.Edit(g.Objective, false)
		m.dialog.OpenDialog(d)
		return nil
	}
	return func() tea.Msg {
		paused, err := m.com.Workspace.GoalPause(context.Background(), g.SessionID)
		if err != nil {
			return util.ReportError(err)()
		}
		if paused == nil || paused.GoalID != g.GoalID || paused.Status != goal.GoalPaused {
			return util.ReportWarn("Goal changed before editing.")()
		}
		return goalEditReady{paused, true}
	}
}

func (m *UI) saveGoalEdit(a dialog.ActionGoalSave) tea.Cmd {
	if m.currentGoal == nil || m.currentGoal.GoalID != a.ID {
		return util.ReportWarn("Goal changed before saving.")
	}
	revision := m.goalRevision
	id := m.currentGoal.SessionID
	return func() tea.Msg {
		g, err := m.com.Workspace.GoalEdit(context.Background(), id, a.ID, a.Objective, a.Resume)
		if err != nil {
			return goalEditFailed{a, err}
		}
		return goalChangeMsg{revision, pubsub.Event[goal.Goal]{Type: pubsub.UpdatedEvent, Payload: *g}}
	}
}

// A mutation response may arrive after a newer event from the server.
type goalChangeMsg struct {
	revision uint64
	event    pubsub.Event[goal.Goal]
}

func (m *UI) applyGoalEvent(msg pubsub.Event[goal.Goal]) tea.Cmd {
	if !m.hasSession() || msg.Payload.SessionID != m.session.ID {
		return nil
	}
	if msg.Type == pubsub.DeletedEvent {
		if m.currentGoal != nil && m.currentGoal.GoalID != msg.Payload.GoalID {
			return nil
		}
		m.currentGoal = nil
	} else {
		m.currentGoal = &msg.Payload
	}
	m.goalRevision++
	if d, ok := m.dialog.Dialog(dialog.GoalID).(*dialog.GoalDialog); ok && !d.Sync(m.currentGoal) {
		m.dialog.CloseDialog(dialog.GoalID)
	}
	m.setEditorPrompt(m.permModeCached())
	m.randomizePlaceholders()
	m.updateLayoutAndSize()
	return m.goalTimerTickCmd()
}
