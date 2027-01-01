//go:build !windows

package shell

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"
)

// An external program started with & must be killed with its process group
// when the command that started it returns. It is checked by PID, since a
// pattern match would also see other runs of this test.
func TestBackgroundedProcessStopsWithCommand(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	bgShell := startLikeBashTool(t, &Options{WorkingDir: dir, Coreutils: CoreutilsOff}, "sh -c 'echo $$ > pid; exec /bin/sleep 41' & /bin/sleep 0.3")
	_, _, _, err := bgShell.GetOutput()
	require.NoError(t, err)

	data, err := os.ReadFile(filepath.Join(dir, "pid"))
	require.NoError(t, err)
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	require.NoError(t, err)
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	require.ErrorIs(t, syscall.Kill(pid, 0), syscall.ESRCH, "sleep 41 still running after its command returned")
}
