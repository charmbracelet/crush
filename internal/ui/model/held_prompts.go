package model

import (
	"context"
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/question"
	"github.com/charmbracelet/crush/internal/shell"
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

// views reports whether the user is in the session with the given ID, or on
// the landing screen for "". They are not while on the way to another one,
// whose prompt they may be typing already.
func (m *UI) views(sessionID string) bool {
	target := m.sessionLoad.target
	return sessionID == m.currentSessionID() && (target == "" || target == sessionID)
}

// onScreen reports whether what a run in sessionID asks of the user belongs
// on screen now. A request that names no session belongs anywhere.
func (m *UI) onScreen(sessionID string) bool {
	return sessionID == "" || m.views(sessionID)
}

// tellNeedsYou says that a session off screen waits for the user, unless
// they are on the way there already.
func (m *UI) tellNeedsYou(sessionID, notice string) tea.Cmd {
	if sessionID != "" && sessionID == m.sessionLoad.target {
		return nil
	}
	return util.ReportInfo(notice)
}

// sessionsNeedingYou returns the sessions off screen that wait for the user.
func (m *UI) sessionsNeedingYou() []string {
	var ids []string
	for _, form := range m.heldQuestions {
		if !m.onScreen(form.SessionID) {
			ids = append(ids, form.SessionID)
		}
	}
	// Nothing waits for a terminal without an owner: the user opened it.
	if t := m.detachedTerminal; t != nil && !t.agentDriven && t.session.Owner() != "" && !t.session.Exited() {
		ids = append(ids, t.chatSessionID)
	}
	return ids
}

// holdTerminal keeps a terminal that opened for a session that is not on
// screen, as if the user had left that session with it open.
func (m *UI) holdTerminal(session *shell.InteractiveSession, command string, agentDriven bool, chatSessionID string) {
	m.detachedTerminal = &activeTerminalSession{
		session:       session,
		agentDriven:   agentDriven,
		userCommand:   command,
		chatSessionID: chatSessionID,
	}
}

// tellTerminalNeedsYou says that the hidden terminal waits for the user. The
// desktop notification has room for the note on what for.
func (m *UI) tellTerminalNeedsYou(note string) tea.Cmd {
	return tea.Batch(
		m.tellNeedsYou(m.detachedTerminal.chatSessionID, "Another session needs you in a terminal. ctrl+s to open it."),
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

// showQuestion puts form on screen. A form it takes the place of is held:
// its run waits for the answer and does not ask again.
func (m *UI) showQuestion(form *dialog.QuestionForm) {
	m.holdShownQuestion()
	// The user may be typing something else as the form appears.
	form.StartGrace()
	m.activeInline = form
	m.focusActiveInline(uiFocusEditor)
}

// holdShownQuestion moves the form on screen, if any, to the front of the
// held ones, so the user comes back to the one they left.
func (m *UI) holdShownQuestion() {
	if form := m.questionShown(); form != nil {
		form.SetFocused(false)
		m.heldQuestions = slices.Insert(m.heldQuestions, 0, form)
		m.activeInline = nil
	}
}

// parkQuestion takes the open question off the screen as its session leaves
// it, with the answers given so far.
func (m *UI) parkQuestion() tea.Cmd {
	form := m.questionShown()
	if form == nil || form.SessionID == "" {
		return nil
	}
	m.holdShownQuestion()
	var cmd tea.Cmd
	if m.focus == uiFocusEditor {
		cmd = m.textarea.Focus()
	}
	m.updateLayoutAndSize()
	return cmd
}

// showHeldQuestion shows the next question held for the session on screen,
// unless one is shown already.
func (m *UI) showHeldQuestion() {
	if m.questionShown() != nil {
		return
	}
	i := slices.IndexFunc(m.heldQuestions, func(form *dialog.QuestionForm) bool {
		return m.onScreen(form.SessionID)
	})
	if i < 0 {
		return
	}
	form := m.heldQuestions[i]
	m.heldQuestions = slices.Delete(m.heldQuestions, i, i+1)
	m.showQuestion(form)
}

// showHeldPrompts brings back what was held for the session now on screen.
func (m *UI) showHeldPrompts() tea.Cmd {
	cmd := m.restoreDetachedTerminal(m.currentSessionID())
	m.showHeldQuestion()
	return cmd
}

// closeInline takes a finished inline editor off the screen and shows the
// next question that waits there, if any.
func (m *UI) closeInline() {
	m.activeInline = nil
	m.textarea.Focus()
	m.updateLayoutAndSize()
	m.showHeldQuestion()
}

// dropQuestions removes the questions gone accepts, on screen or held.
func (m *UI) dropQuestions(gone func(*dialog.QuestionForm) bool) {
	m.heldQuestions = slices.DeleteFunc(m.heldQuestions, gone)
	if form := m.questionShown(); form != nil && gone(form) {
		m.closeInline()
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
