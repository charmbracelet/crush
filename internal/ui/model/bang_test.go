package model

import (
	"context"
	"errors"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/chat"
	"github.com/charmbracelet/crush/internal/ui/util"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

// storedBangCommand builds the stored copy of a '!' command run in s1.
func storedBangCommand(id, command string) message.Message {
	return message.Message{
		ID:        id,
		Role:      message.User,
		SessionID: "s1",
		Parts:     []message.ContentPart{message.ShellCommand{Command: command, Output: "hi\n"}},
	}
}

// A '!' command another client ran on the session shows up here too.
func TestBangCommandRunElsewhereShows(t *testing.T) {
	t.Parallel()

	m := newBusyUI(&countingWorkspace{ready: true})
	m.appendSessionMessage(storedBangCommand("m1", "echo hi"))

	ids := transcriptIDs(m)
	require.Len(t, ids, 1)
	require.IsType(t, &chat.ShellItem{}, m.chat.MessageItem(ids[0]))
}

// The UI that ran a '!' command shows it live, so the stored copy must not
// show it again, whether it lands before or after the result. The same
// command run again elsewhere still shows.
func TestBangCommandRunHereShowsOnce(t *testing.T) {
	t.Parallel()

	for name, storedFirst := range map[string]bool{"stored first": true, "result first": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := newBusyUI(&countingWorkspace{ready: true})
			m.runShellCommand("echo hi")
			live := transcriptIDs(m)
			require.Len(t, live, 1)

			result := shellResultMsg{run: m.bang.running[0], output: "hi\n"}
			if storedFirst {
				m.appendSessionMessage(storedBangCommand("m1", "echo hi"))
				m.Update(result)
			} else {
				m.Update(result)
				m.appendSessionMessage(storedBangCommand("m1", "echo hi"))
			}
			require.Equal(t, live, transcriptIDs(m))

			m.appendSessionMessage(storedBangCommand("m2", "echo hi"))
			require.Len(t, transcriptIDs(m), 2)
		})
	}
}

// bangWorkspace answers every shell command with err.
type bangWorkspace struct {
	countingWorkspace
	err error
}

func (w *bangWorkspace) AgentRunShellCommand(context.Context, string, string, int, func(string, bool), bool) (proto.ShellCommandResponse, error) {
	return proto.ShellCommandResponse{}, w.err
}

// shellResult runs cmd and returns the result it ends with.
func shellResult(t *testing.T, cmd tea.Cmd) shellResultMsg {
	t.Helper()
	for _, msg := range runCmdSync(cmd) {
		if result, ok := msg.(shellResultMsg); ok {
			return result
		}
	}
	t.Fatal("the command reported no result")
	return shellResultMsg{}
}

// A command that could not be run is over: the UI goes idle, its item stops
// spinning and the reason is shown.
func TestFailedBangCommandReleasesTheUI(t *testing.T) {
	t.Parallel()

	m := newBusyUI(&bangWorkspace{err: errors.New("connection refused")})
	cmd := m.runShellCommand("echo hi")
	require.True(t, m.isAgentBusy())

	report := m.finishBangRun(shellResult(t, cmd))
	require.False(t, m.isAgentBusy())
	ids := transcriptIDs(m)
	require.Len(t, ids, 1)
	require.False(t, m.chat.MessageItem(ids[0]).(*chat.ShellItem).Spinning())
	require.Equal(t, []string{"shell: connection refused"}, reportedErrors(runCmdSync(report)))
}

// A command still running when the user switches sessions must not write its
// output into the session now open.
// A command that is slow to exit once stopped must not hold up the user.
func TestCanceledBangCommandIsNotBusy(t *testing.T) {
	t.Parallel()

	m := newBusyUI(&countingWorkspace{ready: true})
	m.agentBusyCache.set(false)
	m.runShellCommand("sleep 60")
	require.True(t, m.isAgentBusy())
	m.bang.cancelIn("s1")
	require.False(t, m.isAgentBusy())
}

func TestBangResultStaysOutOfAnotherSession(t *testing.T) {
	t.Parallel()

	m := newBusyUI(&countingWorkspace{ready: true})
	m.runShellCommand("echo hi")
	run := m.bang.running[0]

	m.session = &session.Session{ID: "s2"}
	m.setSessionMessages(nil)
	m.Update(shellStreamMsg{itemID: run.itemID, chunk: "hi\n"})
	m.Update(shellResultMsg{run: run, output: "hi\n"})
	require.Empty(t, transcriptIDs(m))
	require.False(t, m.isAgentBusy())

	// Back in the first session the stored copy is the only one to show.
	m.session = &session.Session{ID: "s1"}
	m.appendSessionMessage(storedBangCommand("m1", "echo hi"))
	require.Len(t, transcriptIDs(m), 1)
}

// Two commands can run at once; the first to finish must not cancel the other.
func TestBangCommandsFinishIndependently(t *testing.T) {
	t.Parallel()

	m := newBusyUI(&countingWorkspace{ready: true})
	m.runShellCommand("one")
	ctx, _ := m.addBangRun("two")
	m.finishBangRun(shellResultMsg{run: m.bang.running[0]})
	require.NoError(t, ctx.Err())
	require.True(t, m.isAgentBusy())

	m.bang.cancelIn("s1")
	require.ErrorIs(t, ctx.Err(), context.Canceled)
}

// A command typed before its new session loaded runs only in that session.
func TestWaitingBangCommandNeedsItsSession(t *testing.T) {
	t.Parallel()

	m := newBusyUI(&countingWorkspace{ready: true})
	m.bang.waiting = &waitingBang{sessionID: "new", command: "rm -rf build"}
	require.IsType(t, util.InfoMsg{}, m.startWaitingBang()())
	require.Empty(t, m.bang.running)

	m.bang.waiting = &waitingBang{sessionID: "s1", command: "ls"}
	m.startWaitingBang()
	require.Len(t, m.bang.running, 1)
}

// progressWorkspace runs '!' commands that print what a server reports of one.
type progressWorkspace struct {
	countingWorkspace
	outputs []string
	err     error
}

func (w *progressWorkspace) AgentRunShellCommand(_ context.Context, _, _ string, _ int, onProgress func(string, bool), _ bool) (proto.ShellCommandResponse, error) {
	for _, output := range w.outputs {
		onProgress(output, true)
	}
	return proto.ShellCommandResponse{}, w.err
}

// Over a server, a running '!' command shows all it printed so far, not every
// report of it one after the other.
func TestBangCommandShowsItsLatestOutput(t *testing.T) {
	t.Parallel()

	m := newBusyUI(&progressWorkspace{countingWorkspace: countingWorkspace{ready: true}, outputs: []string{"one", "one\ntwo"}})
	cmds := m.runShellCommand("make")().(tea.BatchMsg)
	require.Len(t, cmds, 2)
	cmds[0]()
	for next := cmds[1]; ; {
		msg, ok := next().(shellStreamMsg)
		if !ok {
			break
		}
		next = m.appendShellOutput(msg)
	}
	live := transcriptIDs(m)
	require.Len(t, live, 1)
	require.Contains(t, ansi.Strip(m.chat.MessageItem(live[0]).(*chat.ShellItem).RawRender(80)), "$ make\none\ntwo\n")
}

// Over a server, a cancelled command returns no output. What it printed until
// then stays on screen.
func TestCanceledBangCommandKeepsItsOutput(t *testing.T) {
	t.Parallel()

	m := newBusyUI(&progressWorkspace{countingWorkspace: countingWorkspace{ready: true}, outputs: []string{"one"}, err: context.Canceled})
	cmds := m.runShellCommand("make")().(tea.BatchMsg)
	result := cmds[0]().(shellResultMsg)
	m.appendShellOutput(cmds[1]().(shellStreamMsg))
	m.finishBangRun(result)
	live := transcriptIDs(m)
	require.Len(t, live, 1)
	require.Equal(t, "$ make (exit 130)\none", ansi.Strip(m.chat.MessageItem(live[0]).(*chat.ShellItem).RawRender(80)))
}
