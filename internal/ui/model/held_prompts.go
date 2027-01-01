package model

import (
	"context"
	"maps"
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/question"
	"github.com/charmbracelet/crush/internal/terminal"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/charmbracelet/crush/internal/ui/notification"
	"github.com/charmbracelet/crush/internal/ui/util"
)

// pendingQuestionsTimeout bounds how long a check of the open questions
// waits for a server that never answers.
const pendingQuestionsTimeout = 10 * time.Second

// pendingQuestionsMsg says which of the question batches in asked still wait
// for an answer.
type pendingQuestionsMsg struct {
	asked, pending []string
}

// onScreen reports whether what a run in sessionID asks of the user belongs
// on screen now. It does not while the user is on the way to another
// session, whose prompt they may be typing already.
func (m *UI) onScreen(sessionID string) bool {
	if sessionID == "" {
		return true
	}
	target := m.sessionLoad.target
	return sessionID == m.currentSessionID() && (target == "" || target == sessionID)
}

// sessionsNeedingYou returns the sessions off screen that wait for the user.
func (m *UI) sessionsNeedingYou() []string {
	ids := slices.Collect(maps.Keys(m.heldQuestions))
	if t := m.detachedTerminal; t != nil && !t.agentDriven && !t.session.Exited() {
		ids = append(ids, t.chatSessionID)
	}
	return ids
}

// holdTerminal keeps a terminal that opened for a session that is not on
// screen, as if the user had left that session with it open.
func (m *UI) holdTerminal(req terminal.Request) tea.Cmd {
	m.detachedTerminal = &activeTerminalSession{
		session:       req.Session,
		agentDriven:   req.AgentDriven,
		userCommand:   req.Command,
		chatSessionID: req.SessionID,
	}
	if req.AgentDriven {
		return nil
	}
	return m.tellTerminalNeedsYou("The agent opened a terminal for you to act in")
}

// tellTerminalNeedsYou says that a hidden terminal waits for the user. The
// desktop notification has room for the note on what for.
func (m *UI) tellTerminalNeedsYou(note string) tea.Cmd {
	return tea.Batch(
		util.ReportInfo("Another session needs you in a terminal. ctrl+s to open it."),
		m.sendNotification(notification.Notification{
			Title:   "Interactive terminal",
			Message: note,
		}),
	)
}

// questionShown returns the question form on screen, or nil.
func (m *UI) questionShown() *dialog.QuestionForm {
	form, _ := m.activeInline.(*dialog.QuestionForm)
	return form
}

// holdQuestion keeps form until its session is on screen. The run that asked
// waits for the answer and does not ask again, so the form must not be lost.
func (m *UI) holdQuestion(form *dialog.QuestionForm) {
	if m.heldQuestions == nil {
		m.heldQuestions = make(map[string]*dialog.QuestionForm)
	}
	m.heldQuestions[form.SessionID] = form
}

// parkQuestion takes the open question off the screen as its session leaves
// it, with the answers given so far.
func (m *UI) parkQuestion() tea.Cmd {
	form := m.questionShown()
	if form == nil || form.SessionID == "" {
		return nil
	}
	form.SetFocused(false)
	m.holdQuestion(form)
	m.activeInline = nil
	var cmd tea.Cmd
	if m.focus == uiFocusEditor {
		cmd = m.textarea.Focus()
	}
	m.updateLayoutAndSize()
	return cmd
}

// showHeldPrompts brings back what was held for the session now on screen.
func (m *UI) showHeldPrompts() tea.Cmd {
	id := m.currentSessionID()
	cmd := m.restoreDetachedTerminal(id)
	if form, ok := m.heldQuestions[id]; ok {
		delete(m.heldQuestions, id)
		// The user may be typing a prompt by the time the session is up.
		form.StartGrace()
		m.activeInline = form
		m.focusActiveInline(uiFocusEditor)
	}
	return cmd
}

// dropQuestions removes the questions gone accepts, on screen or held.
func (m *UI) dropQuestions(gone func(*dialog.QuestionForm) bool) {
	maps.DeleteFunc(m.heldQuestions, func(_ string, form *dialog.QuestionForm) bool {
		return gone(form)
	})
	if form := m.questionShown(); form != nil && gone(form) {
		m.activeInline = nil
		m.textarea.Focus()
		m.updateLayoutAndSize()
	}
}

// handleQuestionNotification drops the question form of the batch that was
// resolved: answered or cancelled by any client, or abandoned by the run
// that asked it. Another batch resolving leaves the form alone. A server
// that names no batch means the one on screen.
func (m *UI) handleQuestionNotification(n question.Notification) {
	shown := m.questionShown()
	m.dropQuestions(func(form *dialog.QuestionForm) bool {
		return form.BatchID == n.BatchID || n.BatchID == "" && form == shown
	})
}

// checkQuestions asks the workspace which of the questions this UI has still
// wait. A server does not tell a client how the questions of a session it
// does not view were resolved.
func (m *UI) checkQuestions() tea.Cmd {
	var asked []string
	for _, form := range m.heldQuestions {
		asked = append(asked, form.BatchID)
	}
	if form := m.questionShown(); form != nil {
		asked = append(asked, form.BatchID)
	}
	if len(asked) == 0 {
		return nil
	}
	ws := m.com.Workspace
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), pendingQuestionsTimeout)
		defer cancel()
		pending, err := ws.PendingQuestions(ctx)
		if err != nil {
			// Keep them all: losing one would leave its run waiting.
			return nil
		}
		return pendingQuestionsMsg{asked: asked, pending: pending}
	}
}

// applyPendingQuestions drops the questions that no longer wait. One that
// came up since the check was made is not in asked, so it stays.
func (m *UI) applyPendingQuestions(msg pendingQuestionsMsg) {
	m.dropQuestions(func(form *dialog.QuestionForm) bool {
		return slices.Contains(msg.asked, form.BatchID) && !slices.Contains(msg.pending, form.BatchID)
	})
}
