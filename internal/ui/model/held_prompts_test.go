package model

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/stretchr/testify/require"

	"github.com/charmbracelet/crush/internal/agent/notify"
	"github.com/charmbracelet/crush/internal/compaction"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/question"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/terminal"
	"github.com/charmbracelet/crush/internal/ui/attachments"
	"github.com/charmbracelet/crush/internal/ui/completions"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/crush/internal/ui/util"
	"github.com/charmbracelet/crush/internal/workspace"
)

// yesNoEvent is a question that a single y or n would answer.
func yesNoEvent(id, sessionID string) pubsub.Event[question.Request] {
	ask := questionEvent(id)
	ask.Payload.SessionID = sessionID
	ask.Payload.Questions[0].Type = question.TypeYesNo
	return ask
}

func resolvedEvent(id, sessionID string) pubsub.Event[question.Notification] {
	return pubsub.Event[question.Notification]{
		Type:    pubsub.CreatedEvent,
		Payload: question.Notification{BatchID: id, SessionID: sessionID},
	}
}

// notices returns the status messages cmd reports.
func notices(cmd tea.Cmd) []util.InfoMsg {
	var infos []util.InfoMsg
	for _, msg := range runCmdSync(cmd) {
		if info, ok := msg.(util.InfoMsg); ok {
			infos = append(infos, info)
		}
	}
	return infos
}

// openSession puts the session with the given ID on screen, as the end of a
// load does, and returns the command of that.
func openSession(m *UI, id string) tea.Cmd {
	m.loadSession(id)
	return landSession(m, id)
}

// landSession ends the load in flight.
func landSession(m *UI, id string) tea.Cmd {
	_, cmd := m.Update(loadSessionMsg{seq: m.sessionLoad.seq, session: &session.Session{ID: id}})
	return cmd
}

// inFormGrace stops the clock of the form on screen within its input grace.
func inFormGrace(m *UI) {
	m.questionShown().SetClock(func() time.Time { return time.Unix(0, 0) })
}

// endFormGrace moves the clock of the form on screen past its input grace.
func endFormGrace(m *UI) {
	m.questionShown().SetClock(func() time.Time { return time.Now().Add(time.Hour) })
}

// holds reports whether a question of the session with the given ID is held.
func holds(m *UI, sessionID string) bool {
	return slices.ContainsFunc(m.heldQuestions, func(form *dialog.QuestionForm) bool {
		return form.SessionID == sessionID
	})
}

func typeKeys(m *UI, text string) {
	for _, r := range text {
		m.handleKeyPressMsg(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
}

// A question from a session off screen leaves the draft, the keyboard and
// the scroll position alone, and shows once its session is opened.
func TestQuestionOffScreenIsHeld(t *testing.T) {
	for name, leave := range map[string]func(*UI){
		"new session":   func(m *UI) { m.newSession() },
		"other session": func(m *UI) { openSession(m, "s2") },
	} {
		t.Run(name, func(t *testing.T) {
			m, ws, notifier := newQuestionUI(t, "")
			leave(m)
			m.focus = uiFocusEditor
			m.textarea.Focus()
			typeKeys(m, "wh")
			m.chat.ScrollToTop()
			atBottom := m.chat.AtBottom()

			_, cmd := m.Update(yesNoEvent("b1", "s1"))
			require.Nil(t, m.activeInline)
			require.Equal(t, uiFocusEditor, m.focus)
			require.Equal(t, atBottom, m.chat.AtBottom())
			require.True(t, m.hasPendingQuestion())
			require.Len(t, notifier.sent, 1)
			told := notices(cmd)
			require.Len(t, told, 1)
			require.Contains(t, told[0].Msg, "ctrl+s")
			requireFitsStatus(t, m, told[0])

			_, cmd = m.Update(yesNoEvent("b1", "s1"))
			require.Empty(t, notices(cmd), "the same batch again is no news")
			require.Len(t, notifier.sent, 1)

			typeKeys(m, "y")
			require.Equal(t, "why", m.textarea.Value())
			// Tab used to lead to the form.
			m.handleKeyPressMsg(tea.KeyPressMsg{Code: tea.KeyTab})
			typeKeys(m, "y")
			require.Empty(t, ws.answers)
			m.textarea.SetValue("why")

			openSession(m, "s1")
			require.Equal(t, "b1", m.questionShown().BatchID)
			require.Equal(t, uiFocusEditor, m.focus)
			require.Empty(t, m.heldQuestions)
			inFormGrace(m)
			typeKeys(m, "y")
			require.Empty(t, ws.answers, "a key typed as the form appears is no answer")
			endFormGrace(m)
			typeKeys(m, "y")
			require.Len(t, ws.answers, 1)
			require.Equal(t, "why", m.textarea.Value())
		})
	}
}

// Leaving with ctrl+s or ctrl+n parks the form with what was typed in it.
func TestParkedQuestionKeepsItsAnswer(t *testing.T) {
	for name, leave := range map[string]func(*UI){
		"new session":   func(m *UI) { m.handleKeyPressMsg(ctrlN) },
		"other session": func(m *UI) { openSession(m, "s2") },
	} {
		t.Run(name, func(t *testing.T) {
			m, ws, _ := newQuestionUI(t, "")
			m.textarea.SetValue("draft")
			m.Update(questionEvent("b1"))
			endFormGrace(m)
			typeKeys(m, "half")
			m.questionShown().SetClock(time.Now)

			leave(m)
			require.Nil(t, m.activeInline)
			typeKeys(m, "!")
			require.Equal(t, "draft!", m.textarea.Value())

			openSession(m, "s1")
			endFormGrace(m)
			typeKeys(m, " done")
			m.handleKeyPressMsg(tea.KeyPressMsg{Code: tea.KeyEnter})
			require.Equal(t, [][]question.Answer{{{QuestionID: "b1-q1", FillInText: "half done"}}}, ws.answers)
			require.Empty(t, ws.cancelled)
		})
	}
}

// ctrl+s reaches the sessions dialog while the form has the keyboard.
func TestSessionsDialogOpensOverAQuestion(t *testing.T) {
	m, _, _ := newQuestionUI(t, "")
	m.Update(questionEvent("b1"))
	m.handleKeyPressMsg(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	require.True(t, m.dialog.ContainsDialog(dialog.SessionsID))
	require.NotNil(t, m.questionShown(), "nothing is left yet")
}

// Between choosing a session and its load the user may type already.
func TestQuestionsWhileASessionLoads(t *testing.T) {
	t.Run("from the session being left", func(t *testing.T) {
		m, ws, _ := newQuestionUI(t, "")
		m.loadSession("s2")
		m.Update(yesNoEvent("b1", "s1"))
		typeKeys(m, "y")
		require.Empty(t, ws.answers)
		require.Nil(t, m.activeInline)

		m.Update(sessionLoadFailedMsg{seq: m.sessionLoad.seq, err: errors.New("gone")})
		require.NotNil(t, m.questionShown(), "its session stayed on screen")
	})

	t.Run("from the session being opened", func(t *testing.T) {
		m, _, _ := newQuestionUI(t, "")
		m.loadSession("s2")
		_, cmd := m.Update(yesNoEvent("b2", "s2"))
		require.Empty(t, notices(cmd), "the user is on the way there")
		require.Nil(t, m.activeInline)
		landSession(m, "s2")
		require.Equal(t, "b2", m.questionShown().BatchID)
	})
}

// Questions of several sessions wait side by side.
func TestSeveralSessionsAskAtOnce(t *testing.T) {
	m, ws, _ := newQuestionUI(t, "")
	for _, id := range []string{"s1", "s2", "s3"} {
		m.Update(yesNoEvent("b-"+id, id))
	}
	require.Equal(t, "b-s1", m.questionShown().BatchID)
	require.ElementsMatch(t, []string{"s2", "s3"}, m.sessionsNeedingYou())

	openSession(m, "s3")
	require.Equal(t, "b-s3", m.questionShown().BatchID)
	require.ElementsMatch(t, []string{"s1", "s2"}, m.sessionsNeedingYou())

	endFormGrace(m)
	typeKeys(m, "y")
	require.Equal(t, "b-s3-q1", ws.answers[0][0].QuestionID)
	openSession(m, "s2")
	require.Equal(t, "b-s2", m.questionShown().BatchID)
}

// A held question goes once nobody waits for it, and only then.
func TestHeldQuestionGoesWithItsRun(t *testing.T) {
	deleted := func(id string) tea.Msg {
		return pubsub.Event[session.Session]{Type: pubsub.DeletedEvent, Payload: session.Session{ID: id}}
	}
	for _, tc := range []struct {
		name string
		msg  tea.Msg
		held bool
	}{
		{"resolved elsewhere", resolvedEvent("b1", "s1"), false},
		{"another batch resolved", resolvedEvent("b2", "s1"), true},
		{"session deleted", deleted("s1"), false},
		{"another session deleted", deleted("s3"), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, _, _ := newQuestionUI(t, "")
			m.Update(yesNoEvent("b1", "s1"))
			openSession(m, "s2")
			require.True(t, holds(m, "s1"))

			m.Update(tc.msg)
			require.Equal(t, tc.held, holds(m, "s1"))
			openSession(m, "s1")
			require.Equal(t, tc.held, m.questionShown() != nil)
		})
	}

	t.Run("session on screen deleted", func(t *testing.T) {
		m, _, _ := newQuestionUI(t, "")
		m.Update(yesNoEvent("b1", "s1"))
		m.Update(deleted("s1"))
		require.False(t, m.hasPendingQuestion())
	})
}

// A server does not tell a client how the questions of a session it left were
// resolved, so the client asks whenever it may have missed that.
func TestHeldQuestionsAreCheckedWithTheWorkspace(t *testing.T) {
	recovered := workspace.ConnectionEvent{State: workspace.ConnectionRecovered}
	for _, trigger := range []struct {
		name string
		do   func(*UI) tea.Cmd
	}{
		{"session opened", func(m *UI) tea.Cmd { return openSession(m, "s1") }},
		{"run over", func(m *UI) tea.Cmd {
			_, cmd := m.Update(runCompleteMsg(notify.RunComplete{SessionID: "s1", Cancelled: true}))
			return cmd
		}},
		{"reconnected", func(m *UI) tea.Cmd {
			_, cmd := m.Update(recovered)
			return cmd
		}},
	} {
		for _, answer := range []struct {
			name    string
			pending []string
			err     error
			kept    bool
		}{
			{"resolved", nil, nil, false},
			{"still waits", []string{"b1"}, nil, true},
			{"unknown", nil, errors.New("not found"), true},
		} {
			t.Run(trigger.name+"/"+answer.name, func(t *testing.T) {
				m, ws, _ := newQuestionUI(t, "")
				m.Update(yesNoEvent("b1", "s1"))
				m.newSession()
				ws.pending, ws.pendingErr = answer.pending, answer.err

				var checked []tea.Msg
				for _, msg := range runCmdSync(trigger.do(m)) {
					if _, ok := msg.(pendingQuestionsMsg); ok {
						checked = append(checked, msg)
					}
				}
				// A question that came up since the check is no part of it.
				m.Update(yesNoEvent("b3", "s3"))
				for _, msg := range checked {
					m.Update(msg)
				}
				require.Equal(t, answer.kept, holds(m, "s1") || m.questionShown() != nil)
				require.True(t, holds(m, "s3"))
			})
		}
	}
}

// A terminal the user should act in waits for its session like a question.
func TestTerminalOffScreenIsHeld(t *testing.T) {
	needsPOSIXShell(t)

	for name, agentDriven := range map[string]bool{"user": false, "agent": true} {
		t.Run(name, func(t *testing.T) {
			u, _ := newTerminalTestUI(t)
			u.keyMap = DefaultKeyMap()
			u.header = newHeader(u.com)
			u.session = &session.Session{ID: "sess-B"}
			u.textarea.SetValue("dra")

			term := newAgentSession(t, "sh -c 'sleep 30'")
			term.HandToAgent("sess-A")
			if !agentDriven {
				term.HandToUser()
			}
			_, cmd := u.Update(pubsubEventTerminalRequest(terminal.Request{
				SessionID: "sess-A", Command: "sh -c 'sleep 30'", AgentDriven: agentDriven, Session: term,
			}))
			require.Nil(t, u.activeTerminal)
			require.Equal(t, uiFocusEditor, u.focus)
			typeKeys(u, "ft")
			require.Equal(t, "draft", u.textarea.Value())

			told := notices(cmd)
			if agentDriven {
				require.Empty(t, told, "nothing for the user to do")
				require.Empty(t, u.sessionsNeedingYou())
			} else {
				require.Len(t, told, 1)
				require.Contains(t, told[0].Msg, "ctrl+s")
				requireFitsStatus(t, u, told[0])
				require.Equal(t, []string{"sess-A"}, u.sessionsNeedingYou())
			}

			_, _ = u.Update(loadSessionMsg{session: &session.Session{ID: "sess-A"}})
			require.NotNil(t, u.activeTerminal)
			require.Same(t, term, u.activeTerminal.session)
			require.Equal(t, agentDriven, u.activeTerminal.agentDriven)
			require.Equal(t, !agentDriven, u.focus == uiFocusTerminal)
			require.Equal(t, "draft", u.textarea.Value())
		})
	}
}

// The sessions dialog marks the sessions that wait for the user.
func TestSessionsDialogMarksWaitingSessions(t *testing.T) {
	m, _, _ := newQuestionUI(t, "")
	m.Update(yesNoEvent("b2", "s2"))
	picker := dialog.NewSessionsLoading(m.com)
	m.dialog.OpenDialog(picker)
	m.Update(sessionsLoadedMsg{picker: picker, list: workspace.SessionList{Sessions: []session.Session{
		{ID: "s1", Title: "Open"}, {ID: "s2", Title: "Asking"},
	}}})
	screen := drawDialogs(m)
	require.Regexp(t, `● Asking\s+needs you`, screen)
	require.NotRegexp(t, `Open\s+needs you`, screen)
}

// However a question comes on screen, what the user was typing is no answer.
func TestQuestionOnScreenStartsWithGrace(t *testing.T) {
	m, ws, _ := newQuestionUI(t, "")
	m.textarea.Focus()
	typeKeys(m, "wh")
	m.Update(yesNoEvent("b1", "s1"))
	inFormGrace(m)
	typeKeys(m, "y")
	require.Empty(t, ws.answers)
	endFormGrace(m)
	typeKeys(m, "y")
	require.Len(t, ws.answers, 1)
	require.Equal(t, "wh", m.textarea.Value())
}

// No form is lost when another takes its place. Each comes back once the one
// before it is done.
func TestQuestionsOfOneSessionQueue(t *testing.T) {
	shown := func(m *UI) string {
		if form := m.questionShown(); form != nil {
			return form.BatchID
		}
		return ""
	}
	answer := func(m *UI) {
		endFormGrace(m)
		typeKeys(m, "y")
	}

	t.Run("newer batch on screen", func(t *testing.T) {
		m, ws, _ := newQuestionUI(t, "")
		m.Update(yesNoEvent("b1", "s1"))
		m.Update(yesNoEvent("b2", "s1"))
		require.Equal(t, "b2", shown(m))
		m.Update(yesNoEvent("b1", "s1"))
		require.Len(t, m.heldQuestions, 1, "the same batch again is no news")
		answer(m)
		require.Equal(t, "b1", shown(m))
		answer(m)
		require.Empty(t, shown(m))
		require.Len(t, ws.answers, 2)
	})

	t.Run("newer batch during a reload", func(t *testing.T) {
		m, _, _ := newQuestionUI(t, "")
		m.loadSession("s1")
		m.Update(yesNoEvent("b1", "s1"))
		m.Update(yesNoEvent("b2", "s1"))
		landSession(m, "s1")
		require.Equal(t, "b2", shown(m))
		m.Update(resolvedEvent("b2", "s1"))
		require.Equal(t, "b1", shown(m))
	})

	t.Run("two batches off screen", func(t *testing.T) {
		m, _, _ := newQuestionUI(t, "")
		openSession(m, "s2")
		m.Update(yesNoEvent("b1", "s1"))
		m.Update(yesNoEvent("b2", "s1"))
		openSession(m, "s1")
		require.Equal(t, "b1", shown(m))
		answer(m)
		require.Equal(t, "b2", shown(m))
	})

	t.Run("no session named", func(t *testing.T) {
		m, _, _ := newQuestionUI(t, "")
		openSession(m, "s2")
		m.Update(yesNoEvent("b1", "s1"))
		m.Update(yesNoEvent("b0", ""))
		openSession(m, "s1")
		require.Equal(t, "b0", shown(m))
		answer(m)
		require.Equal(t, "b1", shown(m))
	})

	t.Run("plan handoff", func(t *testing.T) {
		m, _, _ := newQuestionUI(t, "")
		m.Update(yesNoEvent("b1", "s1"))
		m.openPlanHandoff()
		require.Empty(t, shown(m))
		m.closeInline()
		require.Equal(t, "b1", shown(m))
	})

	t.Run("checkpoint handoff", func(t *testing.T) {
		m, _, _ := newQuestionUI(t, "")
		m.Update(yesNoEvent("b1", "s1"))
		m.pendingPreview = &compaction.Preview{}
		m.openCheckpointHandoff()
		require.Empty(t, shown(m))
		m.closeInline()
		require.Equal(t, "b1", shown(m))
	})
}

// reportingWorkspace records the sessions reported as the one in view.
type reportingWorkspace struct {
	*questionWorkspace
	reported []string
}

func (w *reportingWorkspace) SetCurrentSession(_ context.Context, id string) error {
	w.reported = append(w.reported, id)
	return nil
}

// A load tells the server which session is in view. When it fails the server
// has to hear of the old one again, or it withholds that one's questions.
func TestFailedLoadReportsTheSessionOnScreen(t *testing.T) {
	m, qws, _ := newQuestionUI(t, "")
	ws := &reportingWorkspace{questionWorkspace: qws}
	m.com.Workspace = ws
	m.Update(yesNoEvent("b1", "s1"))
	m.loadSession("s2")

	_, cmd := m.Update(sessionLoadFailedMsg{seq: m.sessionLoad.seq, err: errors.New("gone")})
	msgs := runCmdSync(cmd)
	require.Equal(t, []string{"s1"}, ws.reported)
	require.Contains(t, msgs, pendingQuestionsMsg{asked: []string{"b1"}}, "it may have been resolved meanwhile")
}

// A terminal the user asked for opens in the chat they asked in.
func TestUserTerminalStaysWithItsChat(t *testing.T) {
	needsPOSIXShell(t)

	u, _ := newTerminalTestUI(t)
	u.header = newHeader(u.com)
	u.session = &session.Session{ID: "sess-A"}
	start := u.openInteractiveShell("sleep 30", false)
	_, _ = u.Update(loadSessionMsg{session: &session.Session{ID: "sess-B"}})
	started := start().(terminalSessionMsg)
	t.Cleanup(func() { stopInteractiveSession(started.Session) })

	_, cmd := u.Update(started)
	require.Empty(t, notices(cmd))
	require.Nil(t, u.activeTerminal)
	require.Equal(t, uiFocusEditor, u.focus)
	require.Empty(t, u.sessionsNeedingYou(), "nothing waits for the user's own terminal")

	_, _ = u.Update(loadSessionMsg{session: &session.Session{ID: "sess-A"}})
	require.NotNil(t, u.activeTerminal)
	require.Same(t, started.Session, u.activeTerminal.session)
}

// continueWorkspace has one session to continue.
type continueWorkspace struct{ *questionWorkspace }

func (continueWorkspace) ListSessions(context.Context) ([]session.Session, error) {
	return []session.Session{{ID: "s2"}}, nil
}

// Nothing says another session needs the user while that one is opening.
func TestNoNoticeOnTheWayToTheSession(t *testing.T) {
	t.Run("question while continuing", func(t *testing.T) {
		m, ws, _ := newQuestionUI(t, "")
		m.com.Workspace = continueWorkspace{ws}
		m.session, m.state, m.continueLastSession = nil, uiLanding, true
		m.Update(m.loadInitialSession()())
		require.Equal(t, "s2", m.sessionLoad.target)
		_, cmd := m.Update(yesNoEvent("b2", "s2"))
		require.Empty(t, notices(cmd))
		landSession(m, "s2")
		require.Equal(t, "b2", m.questionShown().BatchID)
	})

	t.Run("superseded continue", func(t *testing.T) {
		m, ws, _ := newQuestionUI(t, "")
		m.com.Workspace = continueWorkspace{ws}
		m.session, m.state, m.continueLastSession = nil, uiLanding, true
		found := m.loadInitialSession()()
		m.loadSession("s3")
		m.Update(found)
		require.Equal(t, "s3", m.sessionLoad.target, "the user chose another since")
	})

	t.Run("terminal", func(t *testing.T) {
		needsPOSIXShell(t)
		u, _ := newTerminalTestUI(t)
		u.session = &session.Session{ID: "sess-B"}
		term := newAgentSession(t, "sleep 30")
		u.loadSession("sess-A")
		for range 2 { // Opened, then handed over.
			_, cmd := u.Update(pubsubEventTerminalRequest(terminal.Request{SessionID: "sess-A", Session: term}))
			require.Empty(t, notices(cmd))
			require.Nil(t, u.activeTerminal)
		}
	})
}

// A theme change reaches the forms that are not on screen.
func TestHeldQuestionsAreRestyled(t *testing.T) {
	m, _, _ := newQuestionUI(t, "")
	m.header = newHeader(m.com)
	sty := m.com.Styles.Completions
	m.completions = completions.New(sty.Normal, sty.Focused, sty.Match)
	m.attachments = attachments.New(attachments.NewRenderer(m.com.Styles.Attachments), attachments.Keymap{})
	m.Update(questionEvent("b1"))
	form := m.questionShown()
	m.parkQuestion()
	draw := func() string {
		scr := uv.NewScreenBuffer(60, 12)
		form.Draw(scr, scr.Bounds())
		return scr.Render()
	}
	m.applyTheme(styles.CharmtonePantera())
	before := draw()
	require.Equal(t, before, draw())

	theme := styles.CharmtonePantera()
	theme.Editor.Textarea.Focused.Placeholder = theme.Editor.Textarea.Focused.Placeholder.Foreground(lipgloss.Color("#123456"))
	theme.Editor.Textarea.Blurred.Placeholder = theme.Editor.Textarea.Blurred.Placeholder.Foreground(lipgloss.Color("#123456"))
	m.applyTheme(theme)
	require.NotEqual(t, before, draw())
}
