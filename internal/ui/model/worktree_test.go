package model

import (
	"testing"

	"github.com/charmbracelet/crush/internal/gitutil"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/charmbracelet/crush/internal/ui/util"
	"github.com/stretchr/testify/require"
)

func newWorktreeTestUI(ws *testWorkspace, sess *session.Session) *UI {
	return &UI{
		com:     &common.Common{Workspace: ws},
		session: sess,
	}
}

// TestSwitchWorktreeMovesActiveSession verifies that a switch targets the
// active session and that switching the same session twice records the
// newest directory.
func TestSwitchWorktreeMovesActiveSession(t *testing.T) {
	t.Parallel()

	ws := &testWorkspace{dir: "/repo/main"}
	ui := newWorktreeTestUI(ws, &session.Session{ID: "s1", Directory: "/repo/main"})

	msg := ui.switchWorktreeCmd("/repo/wt")()
	require.Equal(t, "s1", ws.setDirSession)
	require.Equal(t, "/repo/wt", ws.setDirPath)
	switched, ok := msg.(worktreeSwitchedMsg)
	require.True(t, ok)
	require.Equal(t, "s1", switched.SessionID)
	require.Equal(t, "/repo/wt", switched.Dir)

	msg = ui.switchWorktreeCmd("/repo/wt2")()
	require.Equal(t, "/repo/wt2", ws.setDirPath)
	switched, ok = msg.(worktreeSwitchedMsg)
	require.True(t, ok)
	require.Equal(t, "/repo/wt2", switched.Dir)
}

// TestSwitchWorktreeRequiresSession verifies that switching without an
// active session warns instead of moving anything.
func TestSwitchWorktreeRequiresSession(t *testing.T) {
	t.Parallel()

	ws := &testWorkspace{dir: "/repo/main"}
	ui := newWorktreeTestUI(ws, nil)

	msg := ui.switchWorktreeCmd("/repo/wt")()
	info, ok := msg.(util.InfoMsg)
	require.True(t, ok)
	require.Equal(t, util.InfoTypeWarn, info.Type)
	require.Empty(t, ws.setDirSession)
}

// TestRemoveWorktreeRefusesSessionInUse verifies that a worktree any session
// still operates in cannot be removed.
func TestRemoveWorktreeRefusesSessionInUse(t *testing.T) {
	t.Parallel()

	ws := &testWorkspace{
		dir: "/repo/main",
		sessions: []session.Session{
			{ID: "s1", Directory: "/repo/wt"},
			{ID: "s2", Directory: "/repo/main"},
		},
	}
	ui := newWorktreeTestUI(ws, &session.Session{ID: "s2", Directory: "/repo/main"})

	msg := ui.removeWorktreeCmd("/repo/wt", false)()
	info, ok := msg.(util.InfoMsg)
	require.True(t, ok)
	require.Equal(t, util.InfoTypeWarn, info.Type)
	require.Contains(t, info.Msg, "A session is using this worktree")
}

// TestActiveSessionBusyIgnoresOtherSessions verifies the worktree switch gate
// only blocks on the active session, so one session can switch while another
// is running.
func TestActiveSessionBusyIgnoresOtherSessions(t *testing.T) {
	t.Parallel()

	ui := &UI{session: &session.Session{ID: "b"}}
	ui.probedSession = "a"
	ui.probedSessionBusy = true
	require.False(t, ui.isActiveSessionBusy(), "another session's run must not block this one")

	ui.session.ID = "a"
	require.True(t, ui.isActiveSessionBusy())
}

// TestSessionWorkDir verifies the session directory is preferred and the
// workspace base is the fallback.
func TestSessionWorkDir(t *testing.T) {
	t.Parallel()

	ws := &testWorkspace{dir: "/repo/main"}
	ui := newWorktreeTestUI(ws, &session.Session{ID: "s1", Directory: "/repo/wt"})
	require.Equal(t, "/repo/wt", ui.sessionWorkDir())

	ui.session.Directory = ""
	require.Equal(t, "/repo/main", ui.sessionWorkDir())
}

// TestLoadWorktreesUsesWorkspace verifies the dialog list comes from the
// workspace's persisted worktree inventory.
func TestLoadWorktreesUsesWorkspace(t *testing.T) {
	t.Parallel()

	ws := &testWorkspace{
		dir: "/repo/main",
		worktrees: []gitutil.Worktree{
			{Path: "/repo/main", Main: true},
			{Path: "/repo/wt", Branch: "feat"},
		},
	}
	ui := newWorktreeTestUI(ws, &session.Session{ID: "s1", Directory: "/repo/wt"})

	msg := ui.loadWorktreesCmd()()
	loaded, ok := msg.(dialog.WorktreesLoadedMsg)
	require.True(t, ok)
	require.Equal(t, "/repo/main", loaded.Root)
	require.Equal(t, "/repo/wt", loaded.Current)
	require.Len(t, loaded.Worktrees, 2)
}

// TestCreateWorktreeMovesActiveSession verifies creation goes through the
// workspace so the inventory is updated server-side, then moves the active
// session into the new worktree.
func TestCreateWorktreeMovesActiveSession(t *testing.T) {
	t.Parallel()

	ws := &testWorkspace{dir: "/repo/main", createWorktreePath: "/repo/worktrees/feat"}
	ui := newWorktreeTestUI(ws, &session.Session{ID: "s1", Directory: "/repo/main"})

	msg := ui.createWorktreeCmd("feat")()
	require.Equal(t, "feat", ws.createdWorktree)
	require.Equal(t, "s1", ws.setDirSession)
	require.Equal(t, "/repo/worktrees/feat", ws.setDirPath)
	switched, ok := msg.(worktreeSwitchedMsg)
	require.True(t, ok)
	require.True(t, switched.Created)
	require.Equal(t, "/repo/worktrees/feat", switched.Dir)
}

// TestCreateWorktreeWithoutSessionOnlyCreates verifies there is nothing to
// move when no session is active.
func TestCreateWorktreeWithoutSessionOnlyCreates(t *testing.T) {
	t.Parallel()

	ws := &testWorkspace{dir: "/repo/main", createWorktreePath: "/repo/worktrees/feat"}
	ui := newWorktreeTestUI(ws, nil)

	msg := ui.createWorktreeCmd("feat")()
	info, ok := msg.(util.InfoMsg)
	require.True(t, ok)
	require.Contains(t, info.Msg, "/repo/worktrees/feat")
	require.Empty(t, ws.setDirSession)
}

// TestCreateWorktreeBusySessionQueuesMove verifies a busy session still gets
// the worktree and the move is queued until its running turn finishes.
func TestCreateWorktreeBusySessionQueuesMove(t *testing.T) {
	t.Parallel()

	ws := &testWorkspace{dir: "/repo/main", createWorktreePath: "/repo/worktrees/feat"}
	ui := newWorktreeTestUI(ws, &session.Session{ID: "s1", Directory: "/repo/main"})
	ui.probedSession = "s1"
	ui.probedSessionBusy = true

	msg := ui.createWorktreeCmd("feat")()
	require.Equal(t, "feat", ws.createdWorktree)
	require.Equal(t, "s1", ws.setDirSession)
	require.Equal(t, "/repo/worktrees/feat", ws.setDirPath)
	switched, ok := msg.(worktreeSwitchedMsg)
	require.True(t, ok)
	require.True(t, switched.Created)
	require.True(t, switched.Queued)
	require.Equal(t, "/repo/worktrees/feat", switched.Dir)
}

// TestSwitchWorktreeBusySessionQueuesMove verifies switching a busy session
// queues the move instead of refusing it.
func TestSwitchWorktreeBusySessionQueuesMove(t *testing.T) {
	t.Parallel()

	ws := &testWorkspace{dir: "/repo/main"}
	ui := newWorktreeTestUI(ws, &session.Session{ID: "s1", Directory: "/repo/main"})
	ui.probedSession = "s1"
	ui.probedSessionBusy = true

	msg := ui.switchWorktreeCmd("/repo/wt")()
	require.Equal(t, "s1", ws.setDirSession)
	require.Equal(t, "/repo/wt", ws.setDirPath)
	switched, ok := msg.(worktreeSwitchedMsg)
	require.True(t, ok)
	require.True(t, switched.Queued)
	require.Equal(t, "/repo/wt", switched.Dir)
}

// TestRemoveWorktreeDelegatesToWorkspace verifies removal goes through the
// workspace so the inventory row is dropped too.
func TestRemoveWorktreeDelegatesToWorkspace(t *testing.T) {
	t.Parallel()

	ws := &testWorkspace{dir: "/repo/main"}
	ui := newWorktreeTestUI(ws, &session.Session{ID: "s1", Directory: "/repo/main"})

	msg := ui.removeWorktreeCmd("/repo/wt", true)()
	_, ok := msg.(util.InfoMsg)
	require.True(t, ok)
	require.Equal(t, "/repo/wt", ws.removedWorktree)
	require.True(t, ws.removedForce)
}
