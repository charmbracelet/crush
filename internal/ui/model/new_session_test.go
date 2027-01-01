package model

import (
	"context"
	"slices"
	"testing"
	"testing/synctest"

	tea "charm.land/bubbletea/v2"
	"github.com/stretchr/testify/require"

	"github.com/charmbracelet/crush/internal/agent/notify"
	"github.com/charmbracelet/crush/internal/history"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/question"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/charmbracelet/crush/internal/ui/util"
)

var ctrlN = tea.KeyPressMsg{Code: 'n', Mod: tea.ModCtrl}

// leaveWorkspace records which session the commands of a UI ask about.
type leaveWorkspace struct {
	countingWorkspace
	reads       map[string][]string
	prompted    []string
	historyOf   []string
	filesListed []string
}

func (w *leaveWorkspace) FileTrackerRecordRead(_ context.Context, sessionID, path string) {
	if w.reads == nil {
		w.reads = make(map[string][]string)
	}
	w.reads[sessionID] = append(w.reads[sessionID], path)
}

func (w *leaveWorkspace) AgentRun(_ context.Context, sessionID, _ string, _ ...message.Attachment) error {
	w.prompted = append(w.prompted, sessionID)
	return nil
}

func (w *leaveWorkspace) ListUserMessages(_ context.Context, sessionID string) ([]message.Message, error) {
	w.historyOf = append(w.historyOf, sessionID)
	return nil, nil
}

func (w *leaveWorkspace) ListSessionHistory(_ context.Context, sessionID string) ([]history.File, error) {
	w.filesListed = append(w.filesListed, sessionID)
	return []history.File{{SessionID: sessionID, Path: "a.go"}}, nil
}

// A new session starts from every entry point, whichever session is running.
// The run goes on, with its queue and the language servers it may use, and
// the user is told when it is the session they just left.
func TestNewSessionWhileAgentBusy(t *testing.T) {
	pinTTLs(t)

	for _, entry := range []struct {
		name string
		ask  func(*UI) tea.Cmd
	}{
		{"editor", func(m *UI) tea.Cmd { return m.handleKeyPressMsg(ctrlN) }},
		{"chat", func(m *UI) tea.Cmd {
			m.focus = uiFocusMain
			return m.handleKeyPressMsg(ctrlN)
		}},
		{"command palette", func(m *UI) tea.Cmd {
			m.dialog.OpenDialog(&actionDialog{action: dialog.ActionNewSession{}})
			return m.handleDialogMsg(struct{}{})
		}},
	} {
		for _, running := range []struct {
			name     string
			onScreen bool
		}{{"this session", true}, {"another session", false}} {
			t.Run(entry.name+"/"+running.name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					ws := &countingWorkspace{ready: true, agentBusy: true, queued: []string{"next"}}
					m := newBusyUI(ws)
					warmCaches(m, true)
					m.probedSession, m.probedSessionBusy = "s1", running.onScreen

					cmd := entry.ask(m)
					require.Zero(t, ws.syncProbes())
					require.Nil(t, m.session)
					require.Equal(t, uiLanding, m.state)
					require.Equal(t, uiFocusEditor, m.focus)

					var notices []string
					for _, msg := range runCmd(cmd) {
						if info, ok := msg.(util.InfoMsg); ok {
							require.Equal(t, util.InfoTypeInfo, info.Type)
							notices = append(notices, info.Msg)
							requireFitsStatus(t, m, info)
						}
					}
					if running.onScreen {
						require.Len(t, notices, 1)
						require.Contains(t, notices[0], "still running")
					} else {
						require.Empty(t, notices)
					}
					require.Zero(t, ws.lspStopAllCalls)
					require.Zero(t, ws.cancelCalls)
					require.Zero(t, ws.clearQueueCalls)
				})
			})
		}
	}
}

// The workspace reports neither shell commands nor subagents as busy, nor a
// prompt it has yet to accept, but all of them can use the language servers.
func TestNewSessionKeepsLSPsForUnreportedWork(t *testing.T) {
	pinTTLs(t)

	for name, start := range map[string]func(*UI){
		"shell command":    func(m *UI) { m.addBangRun("make") },
		"submitted prompt": func(m *UI) { m.sendMessage("hello") },
		"subagent":         func(m *UI) { m.subAgentsRunning = 1 },
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ws := &countingWorkspace{ready: true}
				m := newBusyUI(ws)
				warmCaches(m, false)
				start(m)

				var told bool
				for _, msg := range runCmd(m.handleKeyPressMsg(ctrlN)) {
					_, ok := msg.(util.InfoMsg)
					told = told || ok
				}
				require.Zero(t, ws.lspStopAllCalls)
				require.True(t, told)
			})
		})
	}
}

// Commands already on their way when the user leaves a session still act on
// that session, and do not read the one that took its place.
func TestLeavingASessionKeepsItsCommands(t *testing.T) {
	pinTTLs(t)

	newUI := func() (*UI, *leaveWorkspace) {
		ws := &leaveWorkspace{countingWorkspace: countingWorkspace{ready: true}}
		m := newBusyUI(ws)
		warmCaches(m, false)
		return m, ws
	}

	t.Run("prompt", func(t *testing.T) {
		m, ws := newUI()
		m.sessionFileReads = []string{"a.go", "b.go"}
		cmd := m.sendMessage("hello")
		m.handleKeyPressMsg(ctrlN)
		require.Nil(t, m.session)

		runCmd(cmd)
		require.Equal(t, map[string][]string{"s1": {"a.go", "b.go"}}, ws.reads)
		require.Equal(t, []string{"s1"}, ws.prompted)
	})

	t.Run("prompt history", func(t *testing.T) {
		m, ws := newUI()
		cmd := m.loadPromptHistory()
		m.handleKeyPressMsg(ctrlN)

		runCmd(cmd)
		require.Equal(t, []string{"s1"}, ws.historyOf)
	})

	t.Run("modified files", func(t *testing.T) {
		m, ws := newUI()
		cmd := m.handleFileEvent(history.File{SessionID: "s1"})
		m.handleKeyPressMsg(ctrlN)

		msgs := runCmd(cmd)
		require.Equal(t, []string{"s1"}, ws.filesListed)
		require.Len(t, msgs, 1)
		m.Update(msgs[0])
		require.Empty(t, m.sessionFiles, "the new session modified nothing")
	})
}

// Esc pressed once to cancel the old session does not carry over, so one
// press in the next session cannot cancel it.
func TestNewSessionDisarmsCancel(t *testing.T) {
	pinTTLs(t)

	m := newBusyUI(&countingWorkspace{ready: true, agentBusy: true})
	warmCaches(m, true)
	m.cancelAgent()
	require.True(t, m.isCanceling)

	m.handleKeyPressMsg(ctrlN)
	require.False(t, m.isCanceling)
}

// With nothing to cancel on screen, esc keeps its editor meaning while
// another session runs, and the help does not offer to cancel.
func TestEscLeavesHistoryWhileAnotherSessionRuns(t *testing.T) {
	pinTTLs(t)

	for name, open := range map[string]func(*UI){
		"no session":   func(m *UI) { m.handleKeyPressMsg(ctrlN) },
		"idle session": func(m *UI) { m.probedSession = "s1" },
		"idle session, shell command elsewhere": func(m *UI) {
			m.addBangRun("make")
			m.session.ID = "s2"
		},
	} {
		t.Run(name, func(t *testing.T) {
			m := newBusyUI(&countingWorkspace{ready: true, agentBusy: true})
			warmCaches(m, true)
			open(m)
			require.NotContains(t, helpDescs(m), "cancel")
			m.textarea.SetValue("draft")
			m.promptHistory.messages = []promptHistoryEntry{{"old", "old prompt"}}
			require.True(t, m.historyPrev())
			require.Equal(t, "old prompt", m.textarea.Value())

			m.handleKeyPressMsg(tea.KeyPressMsg{Code: tea.KeyEscape})
			require.False(t, m.isCanceling)
			require.Equal(t, "draft", m.textarea.Value())
		})
	}
}

// helpDescs lists what the short and the full help say the keys do.
func helpDescs(m *UI) []string {
	var descs []string
	for _, b := range slices.Concat(append(m.FullHelp(), m.ShortHelp())...) {
		descs = append(descs, b.Help().Desc)
	}
	return descs
}

// Esc cancels whatever the session on screen is doing.
func TestEscCancelsTheSessionOnScreen(t *testing.T) {
	pinTTLs(t)

	for name, start := range map[string]func(*UI) context.Context{
		"running turn": func(m *UI) context.Context {
			m.probedSession, m.probedSessionBusy = "s1", true
			return nil
		},
		"submitted prompt": func(m *UI) context.Context {
			m.sendMessage("hello")
			return nil
		},
		"shell command": func(m *UI) context.Context {
			ctx, _ := m.addBangRun("make")
			return ctx
		},
	} {
		t.Run(name, func(t *testing.T) {
			ws := &countingWorkspace{ready: true}
			m := newBusyUI(ws)
			warmCaches(m, false)
			shell := start(m)
			require.Contains(t, helpDescs(m), "cancel")

			esc := tea.KeyPressMsg{Code: tea.KeyEscape}
			m.handleKeyPressMsg(esc)
			require.True(t, m.isCanceling)
			runSequence(m, m.handleKeyPressMsg(esc))
			require.Equal(t, 1, ws.cancelCalls)
			if shell != nil {
				require.ErrorIs(t, shell.Err(), context.Canceled)
			}
		})
	}
}

// A shell command counts as work only in the session it runs in.
func TestSessionWorkingIgnoresOtherSessionsCommands(t *testing.T) {
	pinTTLs(t)

	m := newBusyUI(&countingWorkspace{ready: true})
	warmCaches(m, false)
	m.addBangRun("make")
	require.True(t, m.sessionWorking())
	m.session.ID = "s2"
	require.False(t, m.sessionWorking())
}

// paletteDialog is an actionDialog in place of the command palette.
type paletteDialog struct{ actionDialog }

func (*paletteDialog) ID() string { return dialog.CommandsID }

// An open question stays with its session: left on screen it would take what
// the user types for the new one as its answer, and its run waits for it.
func TestNewSessionWaitsForAnOpenQuestion(t *testing.T) {
	for _, entry := range []struct {
		name  string
		focus uiFocusState
		ask   func(*UI) tea.Cmd
		warns bool
	}{
		// The form has the keyboard here, and has no use for ctrl+n.
		{"editor", uiFocusEditor, func(m *UI) tea.Cmd { return m.handleKeyPressMsg(ctrlN) }, false},
		{"chat", uiFocusMain, func(m *UI) tea.Cmd { return m.handleKeyPressMsg(ctrlN) }, true},
		{"command palette", uiFocusMain, func(m *UI) tea.Cmd {
			m.dialog.OpenDialog(&paletteDialog{actionDialog{action: dialog.ActionNewSession{}}})
			return m.handleDialogMsg(struct{}{})
		}, true},
	} {
		t.Run(entry.name, func(t *testing.T) {
			m, ws, _ := newQuestionUI(t, "")
			ask := questionEvent("b1")
			ask.Payload.Questions[0].Type = question.TypeYesNo
			m.Update(ask)
			if entry.focus == uiFocusMain {
				m.handleKeyPressMsg(tea.KeyPressMsg{Code: tea.KeyTab})
			}
			require.Equal(t, entry.focus, m.focus)
			form := m.activeInline

			cmd := entry.ask(m)
			if entry.focus == uiFocusMain {
				// The start of a prompt, if this were a new session.
				m.handleKeyPressMsg(tea.KeyPressMsg{Code: 'y', Text: "y"})
			}
			require.Empty(t, ws.answers)
			require.Equal(t, "s1", m.currentSessionID())
			require.Equal(t, uiChat, m.state)
			require.Equal(t, entry.focus, m.focus)
			require.Same(t, form, m.activeInline)
			require.False(t, m.dialog.HasDialogs())

			if !entry.warns {
				return
			}
			msgs := runCmd(cmd)
			require.Len(t, msgs, 1)
			info := msgs[0].(util.InfoMsg)
			require.Equal(t, util.InfoTypeWarn, info.Type)
			requireFitsStatus(t, m, info)
		})
	}
}

// A question from a session left running can arrive while the user types. It
// must not take the next key as its answer, nor the draft.
func TestBackgroundQuestionLeavesTheKeyboardAlone(t *testing.T) {
	for name, leave := range map[string]func(*UI){
		"new session":   func(m *UI) { m.newSession() },
		"other session": func(m *UI) { m.session = &session.Session{ID: "s2"} },
	} {
		t.Run(name, func(t *testing.T) {
			m, ws, _ := newQuestionUI(t, "")
			leave(m)
			m.focus = uiFocusEditor
			m.textarea.Focus()
			m.textarea.SetValue("wh")

			ask := questionEvent("b1")
			ask.Payload.Questions[0].Type = question.TypeYesNo
			m.Update(ask)
			require.True(t, m.hasPendingQuestion())
			m.handleKeyPressMsg(tea.KeyPressMsg{Code: 'y', Text: "y"})
			m.handleKeyPressMsg(tea.KeyPressMsg{Code: tea.KeyEnter})
			require.Empty(t, ws.answers)
			require.Equal(t, "wh", m.textarea.Value())

			m.handleKeyPressMsg(tea.KeyPressMsg{Code: tea.KeyTab})
			m.handleKeyPressMsg(tea.KeyPressMsg{Code: 'y', Text: "y"})
			require.Len(t, ws.answers, 1, "tab goes to the question")
		})
	}
}

// requireFitsStatus checks that info shows in full on 80 columns.
func requireFitsStatus(t *testing.T, m *UI, info util.InfoMsg) {
	t.Helper()
	m.status.Show(info)
	m.status.SetHideHelp(true)
	require.Contains(t, drawStatusLines(t, m.status, 80, 1)[0], info.Msg)
}

// Cancelling one session leaves the shell commands of the others running.
func TestCancelSparesOtherSessionsCommands(t *testing.T) {
	pinTTLs(t)

	m := newBusyUI(&countingWorkspace{ready: true})
	warmCaches(m, false)
	other, _ := m.addBangRun("make")
	m.session.ID = "s2"
	own, _ := m.addBangRun("ls")

	m.cancelAgent()
	m.cancelAgent()
	require.ErrorIs(t, own.Err(), context.Canceled)
	require.NoError(t, other.Err())
}

// A compaction that ends after its session left the screen is over when the
// session is opened again.
func TestCompactionEndingOffScreen(t *testing.T) {
	pinTTLs(t)

	m := newBusyUI(&countingWorkspace{ready: true, agentBusy: true})
	warmCaches(m, true)
	session := m.session
	note := notify.Notification{Type: notify.TypeSummarizing, SessionID: "s1", Progress: "Compacting"}
	m.handleAgentNotification(note)
	require.True(t, m.compactionVisible())

	m.handleKeyPressMsg(ctrlN)
	note.Done = true
	m.handleAgentNotification(note)
	m.session = session
	require.False(t, m.compactionVisible())
}
