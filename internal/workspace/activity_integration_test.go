package workspace_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/app"
	"github.com/charmbracelet/crush/internal/backend"
	"github.com/charmbracelet/crush/internal/db"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/question"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/workspace"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestSessionActivityRESTSnapshotDoesNotDeliverBackgroundPrompts(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	conn, err := db.Connect(ctx, t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, conn.Close()) })
	a := app.NewForTest(ctx)
	t.Cleanup(a.ShutdownForTest)
	a.Sessions = session.NewService(db.New(conn), conn)
	root, err := a.Sessions.Create(ctx, "background")
	require.NoError(t, err)
	other, err := a.Sessions.Create(ctx, "foreground")
	require.NoError(t, err)
	child, err := a.Sessions.CreateTaskSession(ctx, "child", root.ID, "subagent")
	require.NoError(t, err)
	queued, err := a.Sessions.Create(ctx, "queued permission")
	require.NoError(t, err)

	rt := newRuntimeServer(t)
	ws := &backend.Workspace{ID: uuid.NewString(), Path: t.TempDir(), App: a}
	backend.SetWorkspaceShutdownFnForTest(ws, func() {})
	backend.InsertWorkspaceForTest(rt.srv.Backend(), ws)
	c := rt.newClient(t, ws.Path)
	view := workspace.NewClientWorkspace(c, proto.Workspace{ID: ws.ID})
	local := workspace.NewAppWorkspace(a, nil)
	events, err := c.SubscribeEvents(ctx, ws.ID)
	require.NoError(t, err)
	require.NoError(t, view.SetCurrentSession(ctx, other.ID))

	tracker := session.Activities(a.Sessions)
	finish := tracker.Begin(child.ID)
	initial, err := view.ListSessionActivity(ctx)
	require.NoError(t, err)
	require.Equal(t, session.ActivityWorking, initial[root.ID].State)
	require.False(t, initial[root.ID].StartedAt.IsZero())
	require.Equal(t, session.ActivityIdle, initial[other.ID].State)
	require.NotContains(t, initial, child.ID)

	permissionDone := make(chan error, 2)
	requestCtx, cancelRequests := context.WithCancel(ctx)
	t.Cleanup(cancelRequests)
	go func() {
		_, err := a.Permissions.Request(requestCtx, permission.CreatePermissionRequest{
			SessionID: child.ID, ToolName: "view", Action: "read", Path: ws.Path,
		})
		permissionDone <- err
	}()
	require.Eventually(t, func() bool {
		return len(a.Permissions.ActiveRequests()) > 0
	}, time.Second, time.Millisecond)
	go func() {
		_, err := a.Permissions.Request(requestCtx, permission.CreatePermissionRequest{
			SessionID: queued.ID, ToolName: "view", Action: "read", Path: ws.Path,
		})
		permissionDone <- err
	}()
	require.Eventually(t, func() bool {
		activities, err := view.ListSessionActivity(ctx)
		return err == nil && activities[root.ID].State == session.ActivityBlocked && activities[queued.ID].State == session.ActivityBlocked
	}, time.Second, time.Millisecond)
	remote, err := view.ListSessionActivity(ctx)
	require.NoError(t, err)
	inProcess, err := local.ListSessionActivity(ctx)
	require.NoError(t, err)
	require.Len(t, remote, len(inProcess))
	for id, activity := range inProcess {
		require.Equal(t, activity.State, remote[id].State)
		require.True(t, activity.StartedAt.Equal(remote[id].StartedAt))
	}
	require.True(t, initial[root.ID].StartedAt.Equal(remote[root.ID].StartedAt))

	// A newly attached client gets the same run identity without needing
	// to have seen any prompt or run-start event.
	reconnected := workspace.NewClientWorkspace(rt.newClient(t, ws.Path), proto.Workspace{ID: ws.ID})
	attached, err := reconnected.ListSessionActivity(ctx)
	require.NoError(t, err)
	require.Equal(t, remote, attached)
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
	request := question.Request{
		SessionID: child.ID,
		Questions: []question.Question{{Type: question.TypeFreeText, Text: "Continue?", Description: "Choose the next step"}},
	}
	require.NoError(t, request.Validate())
	go func() {
		_, err := a.Questions.Ask(ctx, request)
		questionDone <- err
	}()
	require.Eventually(t, func() bool {
		activities, err := view.ListSessionActivity(ctx)
		return err == nil && activities[root.ID].State == session.ActivityBlocked
	}, time.Second, time.Millisecond)
	// Snapshots must not broaden the existing session-scoped SSE delivery.
	absence := time.NewTimer(100 * time.Millisecond)
	defer absence.Stop()
checkEvents:
	for {
		select {
		case event := <-events:
			switch event.(type) {
			case pubsub.Event[proto.PermissionRequest], pubsub.Event[proto.QuestionRequest]:
				t.Fatal("background prompt reached unrelated viewer")
			}
		case <-absence.C:
			break checkEvents
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	pending := a.Questions.Pending()
	require.Len(t, pending, 1)
	require.True(t, a.Questions.Cancel(pending[0].ID))
	select {
	case <-questionDone:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	finish(nil)
	finish = tracker.Begin(root.ID)
	finish(errors.New("provider failed"))
	attached, err = reconnected.ListSessionActivity(ctx)
	require.NoError(t, err)
	require.Equal(t, session.ActivityError, attached[root.ID].State)
	finish = tracker.Begin(root.ID)
	attached, err = reconnected.ListSessionActivity(ctx)
	require.NoError(t, err)
	require.Equal(t, session.ActivityWorking, attached[root.ID].State)
	finish(context.Canceled)
	attached, err = reconnected.ListSessionActivity(ctx)
	require.NoError(t, err)
	require.Equal(t, session.ActivityIdle, attached[root.ID].State)
	cancel()
}
