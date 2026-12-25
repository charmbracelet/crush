package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/agent"
	"github.com/charmbracelet/crush/internal/db"
	"github.com/charmbracelet/crush/internal/goal"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/stretchr/testify/require"
)

type goalCoordinator struct {
	agent.Coordinator
	runtime *goal.Runtime
}

func (c *goalCoordinator) GoalRuntime() *goal.Runtime { return c.runtime }
func (c *goalCoordinator) Cancel(string)              {}
func (c *goalCoordinator) RunContinuation(ctx context.Context, _, _ string) (*fantasy.AgentResult, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestSessionGoalHTTPAndEvents(t *testing.T) {
	t.Parallel()
	h := newE2EHarness(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	dir := t.TempDir()
	conn, err := db.Connect(ctx, dir)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Release(dir)) })
	q := db.New(conn)
	h.app.Sessions = session.NewService(q, conn)
	sess, err := h.app.Sessions.Create(ctx, "Test")
	require.NoError(t, err)
	store := goal.NewService(q, conn)
	h.app.GoalService = store
	coord := &goalCoordinator{}
	coord.runtime = goal.NewRuntime(store, coord, nil)
	defer coord.runtime.Stop(ctx)
	h.app.AgentCoordinator = coord
	events := store.Subscribe(ctx)
	go func() {
		for ev := range events {
			h.app.SendEvent(ev)
		}
	}()
	id := h.workspace.ID
	const viewer = "9a9712bb-9ec7-4616-be0b-cf82fa6e5cfc"
	stream, closeStream := h.subscribeSSE(t, ctx, id, viewer)
	defer closeStream()
	h.waitForAttached(t, 1)
	h.setCurrentSession(t, ctx, id, viewer, sess.ID)
	call := func(req proto.GoalRequest) *goal.Goal {
		t.Helper()
		body, err := json.Marshal(req)
		require.NoError(t, err)
		url := h.httpSrv.URL + "/v1/workspaces/" + id + "/sessions/" + sess.ID + "/goal"
		resp, err := h.httpSrv.Client().Post(url, "application/json", bytes.NewReader(body))
		require.NoError(t, err)
		defer resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)
		var result proto.GoalResponse
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&result))
		return result.Goal
	}
	require.Nil(t, call(proto.GoalRequest{Action: "get"}))
	g := call(proto.GoalRequest{Action: "set", Objective: "First"})
	require.Equal(t, goal.GoalActive, g.Status)
	ev, ok := drainUntil[pubsub.Event[goal.Goal]](ctx, stream, nil)
	require.True(t, ok)
	require.Equal(t, g.GoalID, ev.Payload.GoalID)
	closeStream()
	h.waitForAttached(t, 0)
	require.Equal(t, goal.GoalPaused, call(proto.GoalRequest{Action: "pause"}).Status)
	edited := call(proto.GoalRequest{Action: "edit", GoalID: g.GoalID, Objective: "Second"})
	require.Equal(t, "Second", edited.Objective)
	require.Equal(t, goal.GoalActive, call(proto.GoalRequest{Action: "resume"}).Status)
	reconnected, disconnect := h.subscribeSSE(t, ctx, id, viewer)
	defer disconnect()
	h.waitForAttached(t, 1)
	h.setCurrentSession(t, ctx, id, viewer, sess.ID)
	require.Equal(t, "Second", call(proto.GoalRequest{Action: "get"}).Objective)
	call(proto.GoalRequest{Action: "clear", GoalID: g.GoalID})
	_, ok = drainUntil(ctx, reconnected, func(ev pubsub.Event[goal.Goal]) bool {
		return ev.Type == pubsub.DeletedEvent && ev.Payload.GoalID == g.GoalID
	})
	require.True(t, ok)
	require.Nil(t, call(proto.GoalRequest{Action: "get"}))
}
