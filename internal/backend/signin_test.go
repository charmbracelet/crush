package backend

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// A TUI whose stream drops may be back within its grace, so its calls wait on.
func TestSignInOutlivesADroppedStream(t *testing.T) {
	t.Parallel()
	b := New(t.Context(), nil, "", nil)
	b.SetDetachGrace(200 * time.Millisecond)
	ws := addCredentialTestWorkspace(t, b)
	require.NoError(t, b.AttachClient(ws.ID, uuid.New().String())) // Keeps the workspace open.
	asks := func() bool {
		_, asks := ws.signInSession(context.Background())
		return asks
	}
	require.False(t, asks())
	tui := uuid.New().String()
	attach := func() {
		require.NoError(t, b.AttachClient(ws.ID, tui))
		b.AttachTerminalHost(ws.ID, tui)
	}
	drop := func() {
		b.DetachTerminalHost(ws.ID, tui)
		b.DetachClient(ws.ID, tui)
	}
	attach()
	require.True(t, asks())
	drop()
	require.True(t, asks(), "it may be back")
	require.False(t, ws.hasPromptClient(), "ssh and gpg prompts need one that is there")
	attach()
	drop()
	require.Eventually(t, func() bool { return !asks() }, 5*time.Second, 10*time.Millisecond)
}
