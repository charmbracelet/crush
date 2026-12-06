//go:build !windows

package cmd

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// TestDetachStderr swaps fd 2 process-wide, so it must not run in parallel.
func TestDetachStderr(t *testing.T) {
	if os.Stderr.Fd() != 2 {
		t.Skip("environment does not expose stderr as fd 2")
	}
	realStderr, err := unix.Dup(2)
	if err != nil {
		t.Skipf("Skipping: dup(2) failed: %v", err)
	}
	realStderrFile := os.Stderr
	t.Cleanup(func() {
		_ = unix.Dup2(realStderr, 2)
		_ = unix.Close(realStderr)
		os.Stderr = realStderrFile
	})

	capturePath := filepath.Join(t.TempDir(), "stderr")
	capture, err := os.Create(capturePath)
	require.NoError(t, err)
	defer capture.Close()
	require.NoError(t, unix.Dup2(int(capture.Fd()), 2))

	restore, err := detachStderr()
	require.NoError(t, err)

	_, err = unix.Write(2, []byte("detach-stderr:raw\n"))
	require.NoError(t, err)
	_, err = fmt.Fprint(os.Stderr, "detach-stderr:go\n")
	require.NoError(t, err)

	child := exec.CommandContext(t.Context(), "sh", "-c", "echo detach-stderr:child >&2")
	child.Stderr = os.Stderr
	require.NoError(t, child.Run())

	restore()

	_, err = unix.Write(2, []byte("detach-stderr:restored\n"))
	require.NoError(t, err)

	got, err := os.ReadFile(capturePath)
	require.NoError(t, err)
	gotText := string(got)
	require.NotContains(t, gotText, "detach-stderr:raw")
	require.Equal(t, 1, strings.Count(gotText, "detach-stderr:go"))
	require.Equal(t, 1, strings.Count(gotText, "detach-stderr:child"))
	require.Equal(t, 1, strings.Count(gotText, "detach-stderr:restored"))
	require.Less(t,
		strings.Index(gotText, "detach-stderr:go"),
		strings.Index(gotText, "detach-stderr:child"),
	)
	require.Less(t,
		strings.Index(gotText, "detach-stderr:child"),
		strings.Index(gotText, "detach-stderr:restored"),
	)
	require.Equal(t, uintptr(2), os.Stderr.Fd())
}
