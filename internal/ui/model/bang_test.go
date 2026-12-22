package model

import (
	"context"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/ui/chat"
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
			t.Cleanup(m.bangCancel)
			live := transcriptIDs(m)
			require.Len(t, live, 1)

			result := shellResultMsg{PendingID: live[0], Command: "echo hi", Output: "hi\n"}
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

// progressWorkspace runs '!' commands that print what a server reports of one.
type progressWorkspace struct {
	countingWorkspace
	outputs []string
}

func (w *progressWorkspace) AgentRunShellCommand(_ context.Context, _, _ string, _ int, onProgress func(string, bool), _ bool) (proto.ShellCommandResponse, error) {
	for _, output := range w.outputs {
		onProgress(output, true)
	}
	return proto.ShellCommandResponse{}, nil
}

// Over a server, a running '!' command shows all it printed so far, not every
// report of it one after the other.
func TestBangCommandShowsItsLatestOutput(t *testing.T) {
	t.Parallel()

	m := newBusyUI(&progressWorkspace{countingWorkspace: countingWorkspace{ready: true}, outputs: []string{"one", "one\ntwo"}})
	cmds := m.runShellCommand("make")().(tea.BatchMsg)
	t.Cleanup(m.bangCancel)
	require.Len(t, cmds, 2)
	cmds[1]()
	for next := cmds[0]; next != nil; {
		msg, ok := next().(shellStreamMsg)
		if !ok {
			break
		}
		m.Update(msg)
		next = nextShellStream(msg.streamCh)
	}
	live := transcriptIDs(m)
	require.Len(t, live, 1)
	require.Contains(t, ansi.Strip(m.chat.MessageItem(live[0]).(*chat.ShellItem).RawRender(80)), "$ make\none\ntwo\n")
}
