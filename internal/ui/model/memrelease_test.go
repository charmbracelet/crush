package model

import (
	"sync/atomic"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/stretchr/testify/require"
)

// memReleaseMsgs runs cmd and returns the memory releases it schedules.
func memReleaseMsgs(cmd tea.Cmd) []memReleaseMsg {
	var out []memReleaseMsg
	for _, msg := range runCmdSync(cmd) {
		if rel, ok := msg.(memReleaseMsg); ok {
			out = append(out, rel)
		}
	}
	return out
}

// TestSessionSwitchReturnsFreedMemory checks that replacing the chat items,
// by switching to another session or starting a new one, returns the freed
// memory to the OS once, and only for the latest of several quick switches.
func TestSessionSwitchReturnsFreedMemory(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	u.com.Workspace = &nestedWorkspace{
		testWorkspace: testWorkspace{cfg: &config.Config{Options: &config.Options{}}},
	}
	var released atomic.Int32
	u.freeOSMemory = func() { released.Add(1) }
	release := func(msg memReleaseMsg) {
		_, cmd := u.Update(msg)
		runCmdSync(cmd)
	}

	_, cmd := u.Update(loadSessionMsg{seq: u.sessionLoad.seq, session: &session.Session{ID: "A"}})
	switched := memReleaseMsgs(cmd)
	require.Len(t, switched, 1, "a session switch must schedule a memory release")
	release(switched[0])
	require.EqualValues(t, 1, released.Load())

	fresh := memReleaseMsgs(u.newSession())
	require.Len(t, fresh, 1, "a new session must schedule a memory release")

	_, cmd = u.Update(loadSessionMsg{seq: u.sessionLoad.seq, session: &session.Session{ID: "B"}})
	latest := memReleaseMsgs(cmd)
	require.Len(t, latest, 1)
	release(fresh[0])
	require.EqualValues(t, 1, released.Load(), "a superseded release must not run")
	release(latest[0])
	require.EqualValues(t, 2, released.Load())
}
