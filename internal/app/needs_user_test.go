package app

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/charmbracelet/crush/internal/db"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/question"
	"github.com/charmbracelet/crush/internal/session"
)

// A subagent's prompt is its top-level session's, which is the one listed.
func TestSessionsNeedingUser(t *testing.T) {
	t.Parallel()
	conn, err := db.Connect(t.Context(), t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { conn.Close() })
	sessions := session.NewService(db.New(conn), conn)
	parent, err := sessions.Create(t.Context(), "parent")
	require.NoError(t, err)
	child, err := sessions.CreateTaskSession(t.Context(), "call", parent.ID, "child")
	require.NoError(t, err)
	asking, err := sessions.Create(t.Context(), "asking")
	require.NoError(t, err)
	a := &App{Sessions: sessions, Permissions: permission.NewPermissionService(t.TempDir(), nil, nil), Questions: question.NewService()}
	require.Empty(t, a.SessionsNeedingUser(t.Context()))

	requests, asked := a.Permissions.Subscribe(t.Context()), a.Questions.Subscribe(t.Context())
	done := make(chan struct{}, 2)
	go func() {
		_, _ = a.Permissions.Request(t.Context(), permission.CreatePermissionRequest{SessionID: child.ID, ToolCallID: "c", ToolName: "bash", Action: "execute", Path: t.TempDir()})
		done <- struct{}{}
	}()
	go func() {
		_, _ = a.Questions.Ask(t.Context(), question.Request{ID: "b", SessionID: asking.ID, Questions: []question.Question{{ID: "q", Type: question.TypeYesNo, Text: "Go?"}}})
		done <- struct{}{}
	}()
	request := <-requests
	<-asked
	require.ElementsMatch(t, []string{parent.ID, asking.ID}, a.SessionsNeedingUser(t.Context()))

	require.True(t, a.Permissions.Deny(request.Payload))
	require.True(t, a.Questions.Cancel("b"))
	<-done
	<-done
	require.Empty(t, a.SessionsNeedingUser(t.Context()))
}
