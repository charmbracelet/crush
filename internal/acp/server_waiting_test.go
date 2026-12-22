package acp

import (
	"context"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	acp "github.com/coder/acp-go-sdk"
	"github.com/stretchr/testify/require"

	"github.com/charmbracelet/crush/internal/proto"
)

// Permission prompts still waiting when the editor connects reach it like
// new ones: it asks about those of its threads, and leaves the TUI's alone.
func TestOverServerAsksWhatWaitsOnReconnecting(t *testing.T) {
	t.Parallel()
	cwd := t.TempDir()
	file := filepath.Join(cwd, "notes.txt")
	writeFile(t, file, "hello world\n")
	script(t, cwd, editTurn(file, [2]string{"world", "ACP"}))
	srv := newCrushServer(t)
	var down atomic.Bool
	up := *srv.handler.Load()
	gate := http.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if down.Load() && strings.HasSuffix(r.URL.Path, "/events") {
			http.Error(w, "down", http.StatusBadGateway)
			return
		}
		up.ServeHTTP(w, r)
	}))
	srv.handler.Store(&gate)

	h := connectServer(t, cwd, srv)
	h.init(acp.ClientCapabilities{})
	id := h.newSession().SessionId

	down.Store(true)
	srv.hs.CloseClientConnections()
	c := srv.client(cwd)
	ws, err := c.CreateWorkspace(h.ctx(), proto.Workspace{Path: cwd})
	require.NoError(t, err)
	tui, err := c.CreateSession(h.ctx(), ws.ID, "TUI")
	require.NoError(t, err)
	waiting := func() int {
		pending, _ := c.PendingPrompts(context.Background(), ws.ID)
		return len(pending.Permissions)
	}

	for _, sid := range []string{tui.ID, string(id)} {
		require.NoError(t, c.SendMessage(h.ctx(), ws.ID, sid, "", "Greet ACP"))
	}
	eventually(t, func() bool { return waiting() == 2 }, "the turns never asked permission")
	require.Empty(t, h.client.permissionRequests())

	down.Store(false)
	eventually(t, func() bool { return readFile(t, file) == "hello ACP\n" }, "the editor was not asked its thread's permission")
	perms := h.client.permissionRequests()
	require.Len(t, perms, 1)
	require.Equal(t, id, perms[0].SessionId)
	require.Equal(t, 1, waiting(), "the editor answered the TUI's permission prompt")
}
