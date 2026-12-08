//go:build !windows

package model

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/lock"
	"github.com/stretchr/testify/require"
)

// TestTerminalUpdateStopsOnCtrlC verifies that Ctrl+C stops an update
// that runs in the terminal while it waits for another update. Crush
// leaves the signal to the commands it lends the terminal to, so with no
// command running, the update has to stop on it itself.
func TestTerminalUpdateStopsOnCtrlC(t *testing.T) {
	// Not parallel: it signals the whole test process.
	isolateUpdateLock(t)
	release, err := lock.File(t.Context(), filepath.Join(os.Getenv("CRUSH_CACHE_DIR"), "update.lock"))
	require.NoError(t, err)
	defer release()

	stdin, enter, err := os.Pipe()
	require.NoError(t, err)
	t.Cleanup(func() { _ = stdin.Close(); _ = enter.Close() })
	var out syncBuffer
	tu := &terminalUpdate{method: fakePackageManager(t, "echo installing", "1.2.3"), version: "1.2.3"}
	tu.SetStdin(stdin)
	tu.SetStdout(&out)
	tu.SetStderr(&out)
	done := make(chan error, 1)
	go func() { done <- tu.Run() }()

	require.Eventually(t, func() bool {
		return strings.Contains(out.String(), "Waiting for another Crush to finish updating")
	}, 5*time.Second, 10*time.Millisecond)
	require.NoError(t, syscall.Kill(os.Getpid(), syscall.SIGINT))
	require.Eventually(t, func() bool {
		return strings.Contains(out.String(), "Press enter to go back to Crush.")
	}, 5*time.Second, 10*time.Millisecond)
	_, err = enter.Write([]byte("\n"))
	require.NoError(t, err)
	require.ErrorIs(t, <-done, errUpdateCancelled)
	require.NotContains(t, out.String(), "installing", "nothing was installed")
}

// syncBuffer is a buffer that an update can write to while a test reads
// it.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}
