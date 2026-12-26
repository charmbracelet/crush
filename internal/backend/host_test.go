package backend

import (
	"context"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// TestHostProxy_ClientGone guards the turns that still use a client that went
// away: they must not ask it, nor wait for an answer nobody will give.
func TestHostProxy_ClientGone(t *testing.T) {
	t.Parallel()
	b, ws, _ := newPromptsTestBackend(t)
	clientID := uuid.New().String()
	require.NoError(t, b.AttachClient(ws.ID, clientID))
	// Another client keeps the workspace open.
	require.NoError(t, b.AttachClient(ws.ID, uuid.New().String()))
	host := &hostProxy{ws: ws, sessionID: "s", clientID: clientID, ops: []string{"read"}}
	require.True(t, host.Can(tools.HostRead))

	require.NoError(t, b.RetireClient(clientID))
	require.False(t, host.Can(tools.HostRead))
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	_, err := host.ReadTextFile(ctx, "notes.txt")
	require.ErrorIs(t, err, ErrHostGone)
}
