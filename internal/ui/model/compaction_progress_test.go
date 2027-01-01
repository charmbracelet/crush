package model

import (
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/agent/notify"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/util"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

func sendNote(t *testing.T, m *UI, n notify.Notification) tea.Cmd {
	t.Helper()
	_, cmd := m.Update(pubsub.Event[notify.Notification]{
		Type:    pubsub.CreatedEvent,
		Payload: n,
	})
	return cmd
}

// TestSummarizingProgressDrivesPill covers where a compaction shows up while
// it runs: a model on a local machine can take minutes, and a bare spinner
// does not explain that the session is being rewritten. The pill takes the
// place of the todos and the queue until it finishes.
func TestSummarizingProgressDrivesPill(t *testing.T) {
	pinTTLs(t)

	ws := &countingWorkspace{ready: true, agentBusy: true}
	m := newBusyUI(ws)
	warmCaches(m, true)

	m.session.Todos = []session.Todo{{Content: "write tests", Status: session.TodoStatusInProgress}}
	m.updateLayoutAndSize()
	note := "Compacting · 40 Messages · Checkpoint 1.2K/8.2K Tokens"
	runCmds(m, sendNote(t, m, notify.Notification{
		Type:      notify.TypeSummarizing,
		SessionID: "s1",
		Progress:  note,
	}))
	require.Equal(t, note, m.summarizingNote)
	require.Equal(t, "Hang on...", m.textarea.Placeholder)
	pill := ansi.Strip(m.pillsView)
	require.Contains(t, pill, "Compacting • 40 Messages • Checkpoint 1.2K/8.2K Tokens")
	require.NotContains(t, pill, "To-Do", "the compaction replaces the todo pill")

	// The closing notification clears the note whatever its outcome, so a
	// canceled or failed compaction cannot leave a lie on screen.
	failed := notify.Notification{
		Type:      notify.TypeSummarizing,
		SessionID: "s1",
		Progress:  "Compaction failed",
		Done:      true,
	}
	runCmds(m, sendNote(t, m, failed))
	require.Equal(t, util.NewWarnMsg("Compaction failed"), m.handleAgentNotification(failed)())
	require.Empty(t, m.summarizingNote)
	require.NotEqual(t, "Hang on...", m.textarea.Placeholder)
	require.Contains(t, ansi.Strip(m.pillsView), "To-Do", "the todos come back once it ends")
}

// TestSummarizingProgressIgnoresOtherSessions keeps a background session's
// compaction from being described as the focused one.
// TestCompactionVisibleFollowsTheFocusedSession pins the note to the session
// being rewritten: switching away mid-compaction must not describe the session
// the user is now looking at, and switching back must show it again.
func TestCompactionVisibleFollowsTheFocusedSession(t *testing.T) {
	pinTTLs(t)

	m := newBusyUI(&countingWorkspace{ready: true})
	warmCaches(m, true)
	runCmds(m, sendNote(t, m, notify.Notification{
		Type:      notify.TypeSummarizing,
		SessionID: "s1",
		Progress:  "Compacting · 40 Messages",
	}))
	require.True(t, m.compactionVisible())

	m.session.ID = "s2"
	require.False(t, m.compactionVisible(), "another session's compaction is not this session's status")

	m.session.ID = "s1"
	require.True(t, m.compactionVisible())
}

func TestSummarizingProgressIgnoresOtherSessions(t *testing.T) {
	pinTTLs(t)

	ws := &countingWorkspace{ready: true}
	m := newBusyUI(ws)
	warmCaches(m, false)

	runCmds(m, sendNote(t, m, notify.Notification{
		Type:      notify.TypeSummarizing,
		SessionID: "some-other-session",
		Progress:  "Compacting · 40 Messages",
	}))
	require.Empty(t, m.summarizingNote)
}

// TestCompactionPillAppearsWithoutTodos: a session with nothing in the pills
// row still makes room for the compaction, and gives it back afterwards.
func TestCompactionPillAppearsWithoutTodos(t *testing.T) {
	pinTTLs(t)

	m := newBusyUI(&countingWorkspace{ready: true})
	warmCaches(m, true)
	m.updateLayoutAndSize()
	require.Zero(t, m.layout.pills.Dy())

	runCmds(m, sendNote(t, m, notify.Notification{
		Type:      notify.TypeSummarizing,
		SessionID: "s1",
		Progress:  "Compacting · 2 Messages · Thinking…",
	}))
	require.Equal(t, pillHeightWithBorder, m.layout.pills.Dy())
	require.Contains(t, ansi.Strip(m.pillsView), "Compacting • 2 Messages • Thinking…")

	runCmds(m, sendNote(t, m, notify.Notification{
		Type:      notify.TypeSummarizing,
		SessionID: "s1",
		Done:      true,
	}))
	require.Zero(t, m.layout.pills.Dy())
}
