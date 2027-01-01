package client

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/charmbracelet/crush/internal/client/clienttest"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/stretchr/testify/require"
)

// TestCheckStatus_TypesActionableStatuses is the regression for the bug
// that made a lost workspace unrecoverable: every response used to
// collapse into an opaque "status code %d" string, so no caller could
// tell "the server no longer knows my workspace" from any other failure,
// and the client just retried the dead ID forever.
func TestCheckStatus_TypesActionableStatuses(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		status  int
		body    string
		accept  []int
		wantErr error
		// wantUntyped asserts the error carries no lifecycle meaning, so
		// callers keep treating it as an ordinary failure.
		wantUntyped bool
		wantMsg     string
	}{
		{name: "ok by default", status: http.StatusOK},
		{
			name:   "accepted when listed",
			status: http.StatusAccepted,
			accept: []int{http.StatusOK, http.StatusAccepted},
		},
		{
			name:    "not found triggers workspace recovery",
			status:  http.StatusNotFound,
			wantErr: ErrNotFound,
		},
		{
			name:    "service unavailable means retry against a replacement",
			status:  http.StatusServiceUnavailable,
			wantErr: ErrServerShuttingDown,
		},
		{
			name:    "server message is surfaced",
			status:  http.StatusNotFound,
			body:    `{"message":"workspace not found"}`,
			wantErr: ErrNotFound,
			wantMsg: "workspace not found",
		},
		{
			name:        "conflict carries no lifecycle meaning",
			status:      http.StatusConflict,
			wantUntyped: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			body := tc.body
			if body == "" {
				body = "{}"
			}
			err := checkStatus(&http.Response{
				StatusCode: tc.status,
				Body:       io.NopCloser(strings.NewReader(body)),
			}, tc.accept...)

			if tc.wantErr == nil && !tc.wantUntyped {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			require.Contains(t, err.Error(), "status code")
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
			}
			if tc.wantUntyped {
				require.NotErrorIs(t, err, ErrNotFound)
				require.NotErrorIs(t, err, ErrServerShuttingDown)
			}
			if tc.wantMsg != "" {
				require.Contains(t, err.Error(), tc.wantMsg)
			}
		})
	}
}

// TestSettingUpASessionTellsAnOldServerFromAMissingSession checks a 404 from
// a server without the route is told apart from one for the session, which an
// editor would otherwise take as advice to restart the server.
func TestSettingUpASessionTellsAnOldServerFromAMissingSession(t *testing.T) {
	t.Parallel()

	older := clienttest.NewServer(http.NotFoundHandler())
	t.Cleanup(older.Close)
	current := clienttest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(proto.Error{Message: "session not found"})
	}))
	t.Cleanup(current.Close)

	for name, set := range map[string]func(*Client) error{
		"mcp": func(c *Client) error { return c.SetSessionMCP(t.Context(), "ws1", "s1", nil) },
		"context": func(c *Client) error {
			return c.SetSessionContext(t.Context(), "ws1", "s1", proto.SessionContextRequest{})
		},
		"host": func(c *Client) error { return c.SetSessionHost(t.Context(), "ws1", "s1", nil) },
	} {
		require.ErrorIs(t, set(captureClient(t, older)), ErrUnsupported, name)
		err := set(captureClient(t, current))
		require.ErrorContains(t, err, "session not found", name)
		require.NotErrorIs(t, err, ErrUnsupported, name)
	}
}

// Only a server that names the error has the client try again.
func TestAuthInProgress(t *testing.T) {
	t.Parallel()
	for body, typed := range map[string]bool{
		`{"message":"already signing in","code":"auth_in_progress"}`: true,
		`{"message":"already has an authentication in progress"}`:    false,
	} {
		srv := clienttest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(body))
		}))
		t.Cleanup(srv.Close)
		err := captureClient(t, srv).MCPAuthenticate(t.Context(), "ws", "srv")
		require.Error(t, err)
		require.Equal(t, typed, errors.Is(err, ErrAuthInProgress))
	}
}
