package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/charmbracelet/crush/internal/app"
	"github.com/charmbracelet/crush/internal/backend"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// storedSessions holds sessions by ID and only supports renaming them.
type storedSessions struct {
	session.Service
	byID map[string]session.Session
}

func (s *storedSessions) Rename(_ context.Context, id, title string) (session.Session, error) {
	sess, ok := s.byID[id]
	if !ok {
		return session.Session{}, session.ErrNotFound
	}
	sess.Title = title
	s.byID[id] = sess
	return sess, nil
}

func newSessionPutController(t *testing.T, stored ...session.Session) (*controllerV1, *storedSessions, string) {
	t.Helper()
	sessions := &storedSessions{byID: map[string]session.Session{}}
	for _, s := range stored {
		sessions.byID[s.ID] = s
	}
	b := backend.New(context.Background(), nil, "", nil)
	ws := &backend.Workspace{
		ID:   uuid.New().String(),
		Path: t.TempDir(),
		App:  &app.App{Sessions: sessions},
	}
	backend.InsertWorkspaceForTest(b, ws)
	return &controllerV1{backend: b, server: &Server{backend: b}}, sessions, ws.ID
}

func putSession(t *testing.T, c *controllerV1, wsID, sid string, body any) *httptest.ResponseRecorder {
	t.Helper()
	data, err := json.Marshal(body)
	require.NoError(t, err)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPut,
		"/v1/workspaces/"+wsID+"/sessions/"+sid, bytes.NewReader(data))
	req.SetPathValue("id", wsID)
	req.SetPathValue("sid", sid)
	rec := httptest.NewRecorder()
	c.handlePutWorkspaceSession(rec, req)
	return rec
}

// TestSessionPutOnlyRenames verifies that PUT changes only the title of the
// path session, ignoring any other session fields a client sends.
func TestSessionPutOnlyRenames(t *testing.T) {
	t.Parallel()

	stored := session.Session{
		ID:                  "s1",
		ParentSessionID:     "p1",
		Title:               "Old",
		MessageCount:        3,
		PromptTokens:        1234,
		CompletionTokens:    567,
		SummaryMessageID:    "m-summary",
		SummaryCutMessageID: "m-cut",
		Cost:                0.5,
		Todos:               []session.Todo{{Content: "c", Status: session.TodoStatusPending, ActiveForm: "doing c"}},
		Channel:             "ch",
		CreatedAt:           1,
		UpdatedAt:           2,
	}
	c, sessions, wsID := newSessionPutController(t, stored, session.Session{ID: "s2", Title: "Other"})

	rec := putSession(t, c, wsID, "s1", proto.Session{
		ID:               "s2",
		Title:            "Renamed",
		PromptTokens:     1,
		CompletionTokens: 1,
		SummaryMessageID: "m-forged",
		Cost:             99,
	})
	require.Equal(t, http.StatusOK, rec.Code)

	want := stored
	want.Title = "Renamed"
	require.Equal(t, want, sessions.byID["s1"])
	require.Equal(t, "Other", sessions.byID["s2"].Title)

	var got proto.Session
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	require.Equal(t, "s1", got.ID)
	require.Equal(t, "Renamed", got.Title)
	require.Equal(t, int64(1234), got.PromptTokens)
	require.Equal(t, int64(567), got.CompletionTokens)
	require.Equal(t, "m-summary", got.SummaryMessageID)
	require.InDelta(t, 0.5, got.Cost, 0)
	require.Len(t, got.Todos, 1)
}

// TestSessionPutRejectsEmptyTitle verifies that a body without a title is a
// 400 and leaves the session untouched.
func TestSessionPutRejectsEmptyTitle(t *testing.T) {
	t.Parallel()

	c, sessions, wsID := newSessionPutController(t, session.Session{ID: "a", Title: "A"})
	for _, body := range []any{map[string]any{}, proto.SessionRename{Title: "  "}} {
		rec := putSession(t, c, wsID, "a", body)
		require.Equal(t, http.StatusBadRequest, rec.Code)
	}
	require.Equal(t, "A", sessions.byID["a"].Title)
}

// TestSessionPutMissingSessionIs404 verifies that renaming a session that
// does not exist is a 404, not a 500.
func TestSessionPutMissingSessionIs404(t *testing.T) {
	t.Parallel()

	c, _, wsID := newSessionPutController(t)
	rec := putSession(t, c, wsID, "missing", proto.SessionRename{Title: "New"})
	require.Equal(t, http.StatusNotFound, rec.Code)
}
