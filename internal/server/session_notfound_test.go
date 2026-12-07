package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/charmbracelet/crush/internal/app"
	"github.com/charmbracelet/crush/internal/backend"
	"github.com/charmbracelet/crush/internal/db"
	"github.com/charmbracelet/crush/internal/filetracker"
	"github.com/charmbracelet/crush/internal/history"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// summarizingCoordinator fails Summarize the way the agent does when the
// session is gone: by wrapping the session service's error.
type summarizingCoordinator struct {
	stubCoordinator
	sessions session.Service
}

func (s *summarizingCoordinator) Summarize(ctx context.Context, sessionID string) error {
	if _, err := s.sessions.Get(ctx, sessionID); err != nil {
		return fmt.Errorf("failed to get session: %w", err)
	}
	return nil
}

// newSessionRoutesHandler serves the real routes over a workspace backed by
// a real database, so unknown session IDs fail the way they do in
// production.
func newSessionRoutesHandler(t *testing.T) (http.Handler, string, session.Session) {
	t.Helper()

	dataDir := t.TempDir()
	conn, err := db.Connect(t.Context(), dataDir)
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, db.Release(dataDir))
	})
	q := db.New(conn)

	a := app.NewForTest(t.Context())
	t.Cleanup(a.ShutdownForTest)
	a.Sessions = session.NewService(q, conn)
	a.Messages = message.NewService(q)
	a.History = history.NewService(q, conn)
	a.FileTracker = filetracker.NewService(q, dataDir)
	a.AgentCoordinator = &summarizingCoordinator{sessions: a.Sessions}

	existing, err := a.Sessions.Create(t.Context(), "existing")
	require.NoError(t, err)

	b := backend.New(context.Background(), nil, nil)
	ws := &backend.Workspace{ID: uuid.New().String(), Path: t.TempDir(), App: a}
	backend.InsertWorkspaceForTest(b, ws)

	c := &controllerV1{backend: b, server: &Server{backend: b}}
	mux := http.NewServeMux()
	for _, e := range c.endpoints() {
		mux.HandleFunc(e.Method()+" "+e.Path(), e.Handler())
	}
	return mux, ws.ID, existing
}

// TestUnknownSessionRoutes checks that the routes that read or change a
// session answer 404 "session not found" for an ID that does not exist, and
// still serve one that does.
func TestUnknownSessionRoutes(t *testing.T) {
	t.Parallel()

	h, wsID, existing := newSessionRoutesHandler(t)

	tests := []struct {
		name   string
		method string
		path   string
	}{
		{"get session", http.MethodGet, "/sessions/%s"},
		{"put session", http.MethodPut, "/sessions/%s"},
		{"delete session", http.MethodDelete, "/sessions/%s"},
		{"get agent session", http.MethodGet, "/agent/sessions/%s"},
		{"summarize", http.MethodPost, "/agent/sessions/%s/summarize"},
	}

	do := func(t *testing.T, method, path, sessionID string) *httptest.ResponseRecorder {
		t.Helper()
		var rdr io.Reader
		if method == http.MethodPut {
			raw, err := json.Marshal(proto.Session{ID: sessionID, Title: "x"})
			require.NoError(t, err)
			rdr = bytes.NewReader(raw)
		}
		req := httptest.NewRequestWithContext(t.Context(), method,
			"/v1/workspaces/"+wsID+fmt.Sprintf(path, sessionID), rdr)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			rec := do(t, tc.method, tc.path, "no-such-session")
			require.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())
			var got proto.Error
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
			require.Equal(t, "session not found", got.Message)

			if tc.method == http.MethodDelete {
				return // Would remove the shared session.
			}
			rec = do(t, tc.method, tc.path, existing.ID)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		})
	}
}
