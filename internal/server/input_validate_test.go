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
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/db"
	"github.com/charmbracelet/crush/internal/filetracker"
	"github.com/charmbracelet/crush/internal/history"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// newValidateWorkspace hosts a synthetic workspace with a real permission
// service and real sessions, with everything that is stored for them.
func newValidateWorkspace(t *testing.T) (*controllerV1, *backend.Workspace) {
	t.Helper()

	a := app.NewForTest(t.Context())
	t.Cleanup(a.ShutdownForTest)
	conn, err := db.Connect(t.Context(), t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { conn.Close() })
	q, dir := db.New(conn), t.TempDir()
	a.Sessions = session.NewService(q, conn)
	a.Messages = message.NewService(q)
	a.History = history.NewService(q, conn)
	a.FileTracker = filetracker.NewService(q, dir)

	b := backend.New(context.Background(), nil, "", nil)
	ws := &backend.Workspace{
		ID:   uuid.New().String(),
		Path: dir,
		App:  a,
	}
	backend.SetWorkspaceShutdownFnForTest(ws, func() {})
	backend.InsertWorkspaceForTest(b, ws)
	return &controllerV1{backend: b, server: &Server{backend: b}}, ws
}

func postJSON(t *testing.T, h http.HandlerFunc, id, sid string, body any) int {
	t.Helper()

	data, err := json.Marshal(body)
	require.NoError(t, err)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/",
		bytes.NewReader(data))
	req.SetPathValue("id", id)
	req.SetPathValue("sid", sid)
	rec := httptest.NewRecorder()
	h(rec, req)
	return rec.Code
}

// TestConfigHandlersRejectUnknownScope verifies an unknown scope is a 400, not a global write.
func TestConfigHandlersRejectUnknownScope(t *testing.T) {
	t.Parallel()

	c, ws := newValidateWorkspace(t)
	ws.Cfg = config.NewTestStore(&config.Config{})

	handlers := map[string]struct {
		h    http.HandlerFunc
		body func(config.Scope) any
	}{
		"set": {c.handlePostWorkspaceConfigSet, func(s config.Scope) any {
			return proto.ConfigSetRequest{Scope: s, Key: "options.tui.mouse", Value: true}
		}},
		"remove": {c.handlePostWorkspaceConfigRemove, func(s config.Scope) any {
			return proto.ConfigRemoveRequest{Scope: s, Key: "options.tui.mouse"}
		}},
		"model": {c.handlePostWorkspaceConfigModel, func(s config.Scope) any {
			return proto.ConfigModelRequest{Scope: s, ModelType: config.SelectedModelTypeLarge, Model: config.SelectedModel{Provider: "p", Model: "m"}}
		}},
		"compact": {c.handlePostWorkspaceConfigCompact, func(s config.Scope) any {
			return proto.ConfigCompactRequest{Scope: s, Enabled: true}
		}},
		"provider-key": {c.handlePostWorkspaceConfigProviderKey, func(s config.Scope) any {
			return proto.ConfigProviderKeyRequest{Scope: s, ProviderID: "p", Kind: proto.APIKeyKindString, APIKey: json.RawMessage(`"k"`)}
		}},
		"refresh-oauth": {c.handlePostWorkspaceConfigRefreshOAuth, func(s config.Scope) any {
			return proto.ConfigRefreshOAuthRequest{Scope: s, ProviderID: "p"}
		}},
	}

	for name, tc := range handlers {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			for _, s := range []config.Scope{-1, 2, 99} {
				require.Equal(t, http.StatusBadRequest,
					postJSON(t, tc.h, ws.ID, "", tc.body(s)), "scope %d", s)
			}
			for _, s := range []config.Scope{config.ScopeGlobal, config.ScopeWorkspace} {
				require.Equal(t, http.StatusNotFound,
					postJSON(t, tc.h, "missing", "", tc.body(s)), "scope %d", s)
			}
		})
	}
}

// TestPermissionsModeRejectsUnknownMode verifies an unknown mode is a 400, not normal.
func TestPermissionsModeRejectsUnknownMode(t *testing.T) {
	t.Parallel()

	c, ws := newValidateWorkspace(t)
	ws.Permissions.SetPermissionMode(permission.PermissionModeYolo)

	for _, mode := range []proto.WorkspacePermissionMode{"bogus", "", "YOLO"} {
		code := postJSON(t, c.handlePostWorkspacePermissionsMode, ws.ID, "",
			proto.PermissionSetModeRequest{Mode: mode})
		require.Equal(t, http.StatusBadRequest, code, "mode %q", mode)
		require.Equal(t, permission.PermissionModeYolo, ws.Permissions.PermissionMode())
	}

	code := postJSON(t, c.handlePostWorkspacePermissionsMode, ws.ID, "",
		proto.PermissionSetModeRequest{Mode: proto.WorkspacePermissionModeSysadmin})
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, permission.PermissionModeSysadmin, ws.Permissions.PermissionMode())
}

// TestAutoApproveRequiresExistingSession verifies auto-approve cannot be armed for a future session ID.
func TestAutoApproveRequiresExistingSession(t *testing.T) {
	t.Parallel()

	c, ws := newValidateWorkspace(t)

	code := postJSON(t, c.handlePostWorkspaceSessionAutoApprove, ws.ID, "future", nil)
	require.Equal(t, http.StatusNotFound, code)

	sess, err := ws.Sessions.Create(t.Context(), "run")
	require.NoError(t, err)
	code = postJSON(t, c.handlePostWorkspaceSessionAutoApprove, ws.ID, sess.ID, nil)
	require.Equal(t, http.StatusOK, code)
}
