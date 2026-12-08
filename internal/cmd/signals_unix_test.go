//go:build !windows

package cmd

import (
	"os"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// TestNotifyContextSkips verifies that a signal skip reports true for
// leaves the context alone, as a Ctrl+C meant for a command the TUI lent
// the terminal to must, while the next one still cancels it.
func TestNotifyContextSkips(t *testing.T) {
	// Not parallel: it signals the whole test process.
	var skipping atomic.Bool
	skipping.Store(true)
	seen := make(chan os.Signal, 2)
	ctx, stop := notifyContext(t.Context(), func(sig os.Signal) bool {
		seen <- sig
		return skipping.Load()
	}, os.Interrupt)
	defer stop()

	interrupt := func() {
		t.Helper()
		require.NoError(t, syscall.Kill(os.Getpid(), syscall.SIGINT))
		select {
		case <-seen:
		case <-time.After(5 * time.Second):
			t.Fatal("the signal never arrived")
		}
	}

	interrupt()
	require.NoError(t, ctx.Err(), "a skipped signal leaves the context alone")

	skipping.Store(false)
	interrupt()
	select {
	case <-ctx.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the signal did not cancel the context")
	}
	require.Equal(t, 130, signalExitCode(ctx))
}
