//go:build !windows

package tools

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestSearchFilesWithRegexSkipsFIFO(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	require.NoError(t, syscall.Mkfifo(filepath.Join(dir, "a.fifo"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "b.txt"), []byte("needle\n"), 0o644))

	type result struct {
		matches []grepMatch
		err     error
	}
	done := make(chan result, 1)
	go func() {
		matches, err := searchFilesWithRegex(t.Context(), "needle", dir, "")
		done <- result{matches, err}
	}()

	select {
	case got := <-done:
		require.NoError(t, got.err)
		require.Len(t, got.matches, 1)
	case <-time.After(10 * time.Second):
		t.Fatal("search blocked on a FIFO")
	}
}
