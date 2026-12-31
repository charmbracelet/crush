package server

import (
	"context"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/sshaskpass"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// TestE2E_SSHPromptReplayedOnAttach verifies that a client attaching its
// event stream while an ssh prompt waits, such as a TUI that reconnected,
// is sent the prompt it missed.
func TestE2E_SSHPromptReplayedOnAttach(t *testing.T) {
	t.Parallel()
	h := newE2EHarness(t)
	ctx := t.Context()

	// A TUI is attached when the prompt comes up, so it does not fail
	// fast, and then goes away.
	tui := uuid.New().String()
	require.NoError(t, h.backend.AttachClient(h.workspace.ID, tui))
	h.backend.AttachTerminalHost(h.workspace.ID, tui)

	promptCtx, cancel := context.WithCancel(ctx)
	t.Cleanup(cancel)
	done := make(chan error, 1)
	go func() {
		_, err := h.workspace.SSHPrompts.Prompt(promptCtx, sshaskpass.PromptRequest{ID: "req-1", Prompt: "user@host's password: "})
		done <- err
	}()
	require.Eventually(t, func() bool {
		return len(h.workspace.SSHPrompts.Pending()) == 1
	}, 3*time.Second, 10*time.Millisecond)
	h.backend.DetachTerminalHost(h.workspace.ID, tui)
	h.backend.DetachClient(h.workspace.ID, tui)

	evc, cancelStream := h.subscribeSSE(t, ctx, h.workspace.ID, uuid.New().String())
	t.Cleanup(cancelStream)
	waitCtx, cancelWait := context.WithTimeout(ctx, 3*time.Second)
	defer cancelWait()
	ev, ok := drainUntil(waitCtx, evc, func(pubsub.Event[proto.SSHPromptRequest]) bool { return true })
	require.True(t, ok, "the pending ssh prompt was not replayed")
	require.Equal(t, "req-1", ev.Payload.ID)

	cancel()
	require.ErrorIs(t, <-done, context.Canceled)
}
