package tempdir

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/lock"
	"github.com/stretchr/testify/require"
)

// isolate points the temp dir at a fresh directory, so a test sees only
// what it made.
func isolate(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if runtime.GOOS == "windows" {
		t.Setenv("TMP", dir)
	} else {
		t.Setenv("TMPDIR", dir)
	}
	return dir
}

// age backdates dir's lock past minAge, so only its lock protects it.
func age(t *testing.T, dir string) {
	t.Helper()
	old := time.Now().Add(-2 * minAge)
	require.NoError(t, os.Chtimes(filepath.Join(dir, lockName), old, old))
}

const ownerHelperEnv = "CRUSH_TEST_TEMPDIR_OWNER"

func TestOwnerHelper(t *testing.T) {
	if os.Getenv(ownerHelperEnv) == "" {
		t.Skip("run by TestSweepRemovesKilledOwnersDirs")
	}
	dir, _, err := Make("crush-x-")
	if err != nil {
		fmt.Println("error:", err)
		os.Exit(2)
	}
	fmt.Println(dir)
	select {}
}

// A killed owner never runs remove; the next Make removes its directory,
// and not a moment before the owner is gone.
func TestSweepRemovesKilledOwnersDirs(t *testing.T) {
	isolate(t)

	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestOwnerHelper$")
	cmd.Env = append(os.Environ(), ownerHelperEnv+"=1")
	out, err := cmd.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	line, err := bufio.NewReader(out).ReadString('\n')
	require.NoError(t, err)
	dir := strings.TrimSpace(line)
	require.DirExists(t, dir)
	age(t, dir)

	_, remove, err := Make("crush-x-")
	require.NoError(t, err)
	remove()
	require.DirExists(t, dir, "a live owner's directory is kept")

	require.NoError(t, cmd.Process.Kill())
	_ = cmd.Wait()

	// Windows releases a killed process's locks asynchronously.
	require.Eventually(t, func() bool {
		_, remove, err := Make("crush-x-")
		require.NoError(t, err)
		remove()
		_, statErr := os.Stat(dir)
		return os.IsNotExist(statErr)
	}, 10*time.Second, 50*time.Millisecond)
}

func TestMakeLocksTheDirUntilRemoved(t *testing.T) {
	isolate(t)

	dir, remove, err := Make("crush-x-")
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(filepath.Base(dir), "crush-x-"))
	_, err = lock.TryFile(filepath.Join(dir, lockName))
	require.ErrorIs(t, err, lock.ErrContended)

	remove()
	remove()
	require.NoDirExists(t, dir)
}

func TestSweepLeavesOthersAlone(t *testing.T) {
	tmp := isolate(t)

	// Not made by Make: no lock file.
	legacy := filepath.Join(tmp, "crush-x-123")
	require.NoError(t, os.Mkdir(legacy, 0o755))
	// Unlocked, but too young to tell from one still being made.
	young := filepath.Join(tmp, "crush-x-young")
	require.NoError(t, os.Mkdir(young, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(young, lockName), nil, 0o600))
	// Another prefix, and a file under ours.
	other := filepath.Join(tmp, "crush-y-1")
	require.NoError(t, os.Mkdir(other, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(other, lockName), nil, 0o600))
	age(t, other)
	file := filepath.Join(tmp, "crush-x-file")
	require.NoError(t, os.WriteFile(file, nil, 0o600))

	sweep("crush-x-", time.Now())
	require.DirExists(t, legacy)
	require.DirExists(t, young)
	require.DirExists(t, other)
	require.FileExists(t, file)

	age(t, young)
	sweep("crush-x-", time.Now())
	require.NoDirExists(t, young, "an old unlocked directory is a leftover")
}
