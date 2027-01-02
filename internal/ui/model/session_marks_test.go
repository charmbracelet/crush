package model

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/charmbracelet/crush/internal/agent/notify"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/charmbracelet/crush/internal/workspace"
)

const spinnerFrame = `[\x{2800}-\x{28FF}]`

// activeWorkspace lists three sessions and says what they are doing.
type activeWorkspace struct {
	*questionWorkspace
	running, needUser []string
	err               error
	calls             int
}

func (w *activeWorkspace) ListSessionActivity(context.Context) (workspace.SessionList, error) {
	w.calls++
	old := time.Now().Add(-3 * time.Hour).Unix()
	return workspace.SessionList{
		Sessions: []session.Session{
			{ID: "s1", Title: "First", UpdatedAt: old},
			{ID: "s2", Title: "Second", UpdatedAt: old},
			{ID: "s3", Title: "Third", UpdatedAt: old},
		},
		Running: w.running, NeedUser: w.needUser,
	}, w.err
}

func newActivityUI(t *testing.T) (*UI, *activeWorkspace) {
	t.Helper()
	m, qws, _ := newQuestionUI(t, "")
	ws := &activeWorkspace{questionWorkspace: qws}
	m.com.Workspace = ws
	return m, ws
}

// The list shows what its sessions do as it opens, and follows them.
func TestSessionsDialogFollowsSessions(t *testing.T) {
	m, ws := newActivityUI(t)
	ws.running, ws.needUser = []string{"s1", "s2"}, []string{"s1", "s2"}
	m.Update(m.openSessionsDialog()())
	require.Equal(t, 1, ws.calls, "one call gives the list and its marks")
	screen := drawDialogs(m)
	require.Regexp(t, `(?s)● Second\s+needs you.*`+spinnerFrame+` First\s+now.*  Third\s+3 hours ago`, screen,
		"the session on screen shows its own prompt")

	picker := m.dialog.Dialog(dialog.SessionsID).(*dialog.Session)
	check := func(list workspace.SessionList, err error) string {
		m.Update(sessionActivityMsg{picker: picker, list: list, err: err})
		return drawDialogs(m)
	}
	// A question this UI holds counts without the workspace's word.
	m.Update(yesNoEvent("b3", "s3"))
	require.Regexp(t, `● Third\s+needs you`, check(workspace.SessionList{Running: ws.running}, nil))
	require.Regexp(t, spinnerFrame+` First`, check(workspace.SessionList{}, errors.New("no connection")), "a failed check says nothing")

	screen = check(workspace.SessionList{}, nil)
	require.NotRegexp(t, spinnerFrame, screen)
	require.Regexp(t, `First\s+now`, screen, "it was listed before its run ended")
}

// A shell command runs in the UI, so the workspace does not know of it.
func TestSessionsDialogMarksShellCommands(t *testing.T) {
	m, _ := newActivityUI(t)
	m.addBangRun("make")
	m.Update(m.openSessionsDialog()())
	require.Regexp(t, spinnerFrame+` First`, drawDialogs(m))
}

// One that ends after the user left its session leaves a dot, as a run does.
func TestSessionsDialogMarksFinishedShellCommands(t *testing.T) {
	m, _ := newActivityUI(t)
	_, run := m.addBangRun("make")
	landSession(m, "s2")
	m.Update(shellResultMsg{run: run})
	m.Update(m.openSessionsDialog()())
	require.Regexp(t, `● First\s+3 hours ago`, drawDialogs(m))
}

// A run that ends off screen leaves a dot until its session is opened.
func TestSessionsDialogMarksFinishedSessions(t *testing.T) {
	m, _ := newActivityUI(t)
	for _, run := range []notify.RunComplete{{SessionID: "s1"}, {SessionID: "s2"}, {SessionID: "s3", Cancelled: true}} {
		m.Update(pubsub.Event[notify.RunComplete]{Payload: run})
	}
	m.Update(m.openSessionsDialog()())
	screen := drawDialogs(m)
	require.Regexp(t, `● Second\s+3 hours ago`, screen)
	require.NotContains(t, screen, "● First", "the user saw it end")
	require.NotContains(t, screen, "● Third", "the user ended it")

	m.dialog.CloseDialog(dialog.SessionsID)
	m.Update(pubsub.Event[notify.RunComplete]{Payload: notify.RunComplete{SessionID: "subagent"}})
	m.Update(pubsub.Event[notify.RunComplete]{Payload: notify.RunComplete{SessionID: "s3"}})
	m.Update(pubsub.Event[session.Session]{Type: pubsub.DeletedEvent, Payload: session.Session{ID: "s3"}})
	m.Update(m.openSessionsDialog()())
	require.Equal(t, map[string]bool{"s2": true}, m.finishedSessions, "only what can be opened is kept")

	m.dialog.CloseDialog(dialog.SessionsID)
	landSession(m, "s2")
	m.Update(m.openSessionsDialog()())
	require.NotContains(t, drawDialogs(m), "●")
}

// The checks go on, also after one failed, until the dialog closes.
func TestSessionsDialogKeepsCheckingWhileOpen(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, ws := newActivityUI(t)
		checksAgain := func(msg any) bool {
			_, cmd := m.Update(msg)
			for _, msg := range runCmd(cmd) {
				if _, ok := msg.(sessionActivityMsg); ok {
					return true
				}
			}
			return false
		}
		require.True(t, checksAgain(m.openSessionsDialog()()))
		picker := m.dialog.Dialog(dialog.SessionsID).(*dialog.Session)
		ws.err = errors.New("no connection")
		require.True(t, checksAgain(sessionActivityMsg{picker: picker, err: ws.err}))
		m.dialog.CloseDialog(dialog.SessionsID)
		require.False(t, checksAgain(sessionActivityMsg{picker: picker}))
	})
}

// What the list could not know of yet, or nobody ended, is told apart.
func TestSessionMarksEdges(t *testing.T) {
	m, _ := newActivityUI(t)
	_, run := m.addBangRun("make")
	landSession(m, "s2")
	run.canceled = true
	m.Update(shellResultMsg{run: run})
	m.noteFinished("", false)
	require.Empty(t, m.finishedSessions, "a cancelled command, and one without a session")

	loaded := m.openSessionsDialog()()
	m.noteFinished("new", false)
	m.Update(loaded)
	require.Equal(t, map[string]bool{"new": true}, m.finishedSessions, "it is newer than the list")

	// On the way to s3, the question of s2 is off screen already.
	m.loadSession("s3")
	require.Equal(t, []string{"s2"}, m.sessionMarks(workspace.SessionList{NeedUser: []string{"s2"}}).NeedsYou)
}
