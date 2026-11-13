package workspace_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/app"
	"github.com/charmbracelet/crush/internal/backend"
	"github.com/charmbracelet/crush/internal/db"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/question"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/workspace"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestArchiveLocalAndRemote(t *testing.T) {
	for _, remote := range []bool{false, true} {
		name := "local"
		if remote {
			name = "remote"
		}
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			dataDir := t.TempDir()
			conn, err := db.Connect(ctx, dataDir)
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, db.Release(dataDir)) })
			a := app.NewForTest(ctx)
			t.Cleanup(a.ShutdownForTest)
			a.Sessions = session.NewService(db.New(conn), conn)
			var view workspace.Workspace = workspace.NewAppWorkspace(a, nil)
			if remote {
				runtime := newRuntimeServer(t)
				ws := &backend.Workspace{ID: uuid.NewString(), Path: t.TempDir(), App: a}
				backend.SetWorkspaceShutdownFnForTest(ws, func() {})
				backend.InsertWorkspaceForTest(runtime.srv.Backend(), ws)
				view = workspace.NewClientWorkspace(runtime.newClient(t, ws.Path), proto.Workspace{ID: ws.ID})
			}
			root, err := a.Sessions.Create(ctx, "archive me")
			require.NoError(t, err)
			other, err := a.Sessions.Create(ctx, "keep me")
			require.NoError(t, err)
			child, err := a.Sessions.CreateTaskSession(ctx, "child", root.ID, "child")
			require.NoError(t, err)
			_, err = conn.ExecContext(ctx, "INSERT INTO messages (id, session_id, role, parts, created_at, updated_at) VALUES ('message', ?, 'assistant', '[]', 100, 100)", root.ID)
			require.NoError(t, err)
			_, err = conn.ExecContext(ctx, "UPDATE sessions SET updated_at = 200 WHERE id = ?", root.ID)
			require.NoError(t, err)
			_, err = conn.ExecContext(ctx, "UPDATE sessions SET updated_at = 100 WHERE id = ?", other.ID)
			require.NoError(t, err)
			root, err = view.GetSession(ctx, root.ID)
			require.NoError(t, err)
			require.Positive(t, root.LastActivityAt)

			// A queued child prevents archiving its otherwise idle parent.
			release := session.Activities(a.Sessions).Hold(child.ID)
			_, err = view.SetSessionArchived(ctx, root.ID, true)
			require.ErrorIs(t, err, session.ErrSessionActive)
			release()
			root, err = view.GetSession(ctx, root.ID)
			require.NoError(t, err)
			archived, err := view.SetSessionArchived(ctx, root.ID, true)
			require.NoError(t, err)
			require.True(t, archived.Archived)
			require.Equal(t, root.LastActivityAt, archived.LastActivityAt)
			require.Equal(t, root.UpdatedAt, archived.UpdatedAt)
			_, err = view.SetSessionArchived(ctx, root.ID, true)
			require.NoError(t, err, "archiving twice is idempotent")

			active, err := view.ListSessions(ctx)
			require.NoError(t, err)
			require.Len(t, active, 1)
			require.Equal(t, other.ID, active[0].ID)
			last, err := a.Sessions.GetLast(ctx)
			require.NoError(t, err)
			require.Equal(t, other.ID, last.ID)
			list, err := view.ListArchivedSessions(ctx)
			require.NoError(t, err)
			require.Len(t, list, 1)
			require.Equal(t, root.ID, list[0].ID)
			require.True(t, list[0].Archived)
			require.Equal(t, root.LastActivityAt, list[0].LastActivityAt)

			// A stale metadata save must not undo archiving or reset activity.
			root.Title = "renamed"
			saved, err := view.SaveSession(ctx, root)
			require.NoError(t, err)
			require.True(t, saved.Archived)
			require.Equal(t, archived.LastActivityAt, saved.LastActivityAt)
			onDisk, err := session.NewService(db.New(conn), conn).Get(ctx, root.ID)
			require.NoError(t, err)
			require.True(t, onDisk.Archived)
			var count int
			require.NoError(t, conn.QueryRowContext(ctx, "SELECT count(*) FROM messages WHERE session_id = ?", root.ID).Scan(&count))
			require.Equal(t, 1, count)

			restored, err := view.SetSessionArchived(ctx, root.ID, false)
			require.NoError(t, err)
			require.False(t, restored.Archived)
			require.Equal(t, saved.LastActivityAt, restored.LastActivityAt)
			list, err = view.ListArchivedSessions(ctx)
			require.NoError(t, err)
			require.Empty(t, list)
			_, err = view.SetSessionArchived(ctx, child.ID, true)
			require.Error(t, err)
			_, err = view.SetSessionArchived(ctx, "missing", true)
			require.Error(t, err)
			if !remote {
				require.ErrorIs(t, err, sql.ErrNoRows)
			}

			// Bulk archiving uses a strict cutoff and skips reserved descendants.
			_, err = conn.ExecContext(ctx, "UPDATE sessions SET last_activity_at = 100")
			require.NoError(t, err)
			release = session.Activities(a.Sessions).Hold(child.ID)
			count, err = view.ArchiveIdleSessions(ctx, 100)
			require.NoError(t, err)
			require.Zero(t, count)
			count, err = view.ArchiveIdleSessions(ctx, 101)
			require.NoError(t, err)
			require.Equal(t, 1, count)
			root, err = view.GetSession(ctx, root.ID)
			require.NoError(t, err)
			require.False(t, root.Archived)
			release()
			count, err = view.ArchiveIdleSessions(ctx, 101)
			require.NoError(t, err)
			require.Zero(t, count, "completed work advances activity")
			_, err = conn.ExecContext(ctx, "UPDATE sessions SET last_activity_at = 100 WHERE id = ?", root.ID)
			require.NoError(t, err)
			count, err = view.ArchiveIdleSessions(ctx, 101)
			require.NoError(t, err)
			require.Equal(t, 1, count)
			count, err = view.ArchiveIdleSessions(ctx, 101)
			require.NoError(t, err)
			require.Zero(t, count)
			_, err = view.ArchiveIdleSessions(ctx, 0)
			require.Error(t, err)

			// A failure after one write reports the confirmed count remotely too.
			_, err = a.Sessions.Create(ctx, "reject archive")
			require.NoError(t, err)
			_, err = a.Sessions.Create(ctx, "archive first")
			require.NoError(t, err)
			_, err = conn.ExecContext(ctx, `
				UPDATE sessions SET last_activity_at = 100, updated_at = CASE title WHEN 'archive first' THEN 20 ELSE 10 END;
				CREATE TRIGGER reject_archive BEFORE UPDATE OF archived ON sessions
				WHEN NEW.title = 'reject archive'
				BEGIN SELECT RAISE(ABORT, 'archive write failed'); END;
			`)
			require.NoError(t, err)
			count, err = view.ArchiveIdleSessions(ctx, 101)
			require.ErrorContains(t, err, "archive write failed")
			require.Equal(t, 1, count)
		})
	}
}

// TestArchiveRefusesSessionsWithPendingPrompts covers prompts that hold a
// session without any run scope: a permission request queued behind the
// visible one, and a subagent's question that blocks its parent.
func TestArchiveRefusesSessionsWithPendingPrompts(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	dataDir := t.TempDir()
	conn, err := db.Connect(ctx, dataDir)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Release(dataDir)) })
	a := app.NewForTest(ctx)
	t.Cleanup(a.ShutdownForTest)
	a.Sessions = session.NewService(db.New(conn), conn)
	root, err := a.Sessions.Create(ctx, "background")
	require.NoError(t, err)
	child, err := a.Sessions.CreateTaskSession(ctx, "child", root.ID, "subagent")
	require.NoError(t, err)
	queued, err := a.Sessions.Create(ctx, "queued permission")
	require.NoError(t, err)

	runtime := newRuntimeServer(t)
	ws := &backend.Workspace{ID: uuid.NewString(), Path: t.TempDir(), App: a}
	backend.SetWorkspaceShutdownFnForTest(ws, func() {})
	backend.InsertWorkspaceForTest(runtime.srv.Backend(), ws)
	views := map[string]workspace.Workspace{
		"local":  workspace.NewAppWorkspace(a, nil),
		"remote": workspace.NewClientWorkspace(runtime.newClient(t, ws.Path), proto.Workspace{ID: ws.ID}),
	}
	blocked := func(sessions ...session.Session) func() bool {
		return func() bool {
			states, err := a.SessionActivity(ctx, sessions)
			if err != nil {
				return false
			}
			for _, sess := range sessions {
				if states[sess.ID].State != session.ActivityBlocked {
					return false
				}
			}
			return true
		}
	}
	refused := func(sessions ...session.Session) {
		t.Helper()
		for name, view := range views {
			for _, sess := range sessions {
				_, err := view.SetSessionArchived(ctx, sess.ID, true)
				require.ErrorIs(t, err, session.ErrSessionActive, "%s archived %s", name, sess.Title)
			}
		}
	}

	permissionDone := make(chan error, 2)
	requestCtx, cancelRequests := context.WithCancel(ctx)
	t.Cleanup(cancelRequests)
	request := func(sessionID string) {
		_, err := a.Permissions.Request(requestCtx, permission.CreatePermissionRequest{
			SessionID: sessionID, ToolName: "view", Action: "read", Path: ws.Path,
		})
		permissionDone <- err
	}
	go request(child.ID)
	require.Eventually(t, func() bool {
		return len(a.Permissions.ActiveRequests()) > 0
	}, time.Second, time.Millisecond)
	go request(queued.ID)
	require.Eventually(t, blocked(root, queued), time.Second, time.Millisecond)
	refused(root, queued)
	cancelRequests()
	for range 2 {
		select {
		case err := <-permissionDone:
			require.ErrorIs(t, err, context.Canceled)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}

	questionDone := make(chan error, 1)
	ask := question.Request{
		SessionID: child.ID,
		Questions: []question.Question{{Type: question.TypeFreeText, Text: "Continue?", Description: "Choose the next step"}},
	}
	require.NoError(t, ask.Validate())
	go func() {
		_, err := a.Questions.Ask(ctx, ask)
		questionDone <- err
	}()
	require.Eventually(t, blocked(root), time.Second, time.Millisecond)
	refused(root)
	pending := a.Questions.Pending()
	require.Len(t, pending, 1)
	require.True(t, a.Questions.Cancel(pending[0].ID))
	select {
	case <-questionDone:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}

	// With the prompts answered, the same sessions archive.
	saved, err := views["remote"].SetSessionArchived(ctx, root.ID, true)
	require.NoError(t, err)
	require.True(t, saved.Archived)
	saved, err = views["local"].SetSessionArchived(ctx, queued.ID, true)
	require.NoError(t, err)
	require.True(t, saved.Archived)
}

// TestDeleteRefusesActiveSessions checks that deleting uses the same rule as
// archiving: a conversation whose child holds a queued prompt is working, so
// deleting it fails until the work is done, locally and through the server.
func TestDeleteRefusesActiveSessions(t *testing.T) {
	for _, remote := range []bool{false, true} {
		name := "local"
		if remote {
			name = "remote"
		}
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			dataDir := t.TempDir()
			conn, err := db.Connect(ctx, dataDir)
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, db.Release(dataDir)) })
			a := app.NewForTest(ctx)
			t.Cleanup(a.ShutdownForTest)
			a.Sessions = session.NewService(db.New(conn), conn)
			var view workspace.Workspace = workspace.NewAppWorkspace(a, nil)
			if remote {
				runtime := newRuntimeServer(t)
				ws := &backend.Workspace{ID: uuid.NewString(), Path: t.TempDir(), App: a}
				backend.SetWorkspaceShutdownFnForTest(ws, func() {})
				backend.InsertWorkspaceForTest(runtime.srv.Backend(), ws)
				view = workspace.NewClientWorkspace(runtime.newClient(t, ws.Path), proto.Workspace{ID: ws.ID})
			}
			root, err := a.Sessions.Create(ctx, "delete me")
			require.NoError(t, err)
			child, err := a.Sessions.CreateTaskSession(ctx, "child", root.ID, "child")
			require.NoError(t, err)

			release := session.Activities(a.Sessions).Hold(child.ID)
			require.ErrorIs(t, view.DeleteSession(ctx, root.ID), session.ErrSessionActive)
			_, err = view.GetSession(ctx, root.ID)
			require.NoError(t, err, "a refused delete keeps the session")

			release()
			require.NoError(t, view.DeleteSession(ctx, root.ID))
			_, err = view.GetSession(ctx, root.ID)
			require.Error(t, err)
		})
	}
}
