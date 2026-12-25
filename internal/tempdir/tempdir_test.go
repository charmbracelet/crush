package tempdir

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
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

// keepNote keeps a directory with one file, note, and returns how many times
// the file was made and how many times it was given up.
func keepNote(t *testing.T) (d *Dir, note string, made, stopped *atomic.Int32) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("nothing can remove the directory while its lock is open")
	}
	isolate(t)
	made, stopped = new(atomic.Int32), new(atomic.Int32)
	d, err := Keep("crush-x-", func(dir string) (func(), error) {
		if made.Load() != stopped.Load() {
			return nil, errors.New("the old file is still in use")
		}
		made.Add(1)
		err := os.WriteFile(filepath.Join(dir, "note"), []byte("ours"), 0o600)
		return func() { stopped.Add(1) }, err
	})
	require.NoError(t, err)
	t.Cleanup(d.Remove)
	return d, filepath.Join(d.path, "note"), made, stopped
}

func TestRestoreMakesMissingFilesAgain(t *testing.T) {
	d, note, made, stopped := keepNote(t)
	lockPath := filepath.Join(d.path, lockName)
	require.NoError(t, d.Restore())
	require.EqualValues(t, 1, made.Load(), "files that are all there stay as they are")

	for i, clean := range []func() error{
		func() error { return os.RemoveAll(d.path) },
		func() error { return os.Remove(note) },
		func() error { return os.Remove(lockPath) },
		// Another user's directory, with files by the same names.
		func() error {
			return errors.Join(
				os.RemoveAll(d.path),
				os.Mkdir(d.path, 0o755),
				os.WriteFile(note, []byte("theirs"), 0o600),
				os.WriteFile(lockPath, nil, 0o600),
			)
		},
	} {
		require.NoError(t, clean())
		require.NoError(t, d.Restore())

		got, err := os.ReadFile(note)
		require.NoError(t, err)
		require.Equal(t, "ours", string(got))
		require.EqualValues(t, i+2, made.Load())
		info, err := os.Stat(d.path)
		require.NoError(t, err)
		require.Equal(t, os.FileMode(0o700), info.Mode().Perm())

		// Another Crush that starts now takes it for what it is: in use.
		age(t, d.path)
		sweep("crush-x-", time.Now())
		require.FileExists(t, note)
	}

	d.Remove()
	require.NoError(t, d.Restore())
	require.NoDirExists(t, d.path, "a removed directory does not come back")
	require.EqualValues(t, made.Load(), stopped.Load())
}

// Two commands that start at once both notice.
func TestRestoreRunsOnceForAll(t *testing.T) {
	d, note, made, _ := keepNote(t)
	require.NoError(t, os.RemoveAll(d.path))

	const commands = 20
	errs := make(chan error, commands)
	for range commands {
		go func() {
			err := d.Restore()
			_, statErr := os.Stat(note)
			errs <- errors.Join(err, statErr)
		}()
	}
	for range commands {
		require.NoError(t, <-errs)
	}
	require.EqualValues(t, 2, made.Load())
}

// Files that someone else put in the place of the cleaned ones must not be
// used, and the next Restore tries again.
func TestRestoreRefusesTakenPath(t *testing.T) {
	d, note, made, _ := keepNote(t)
	if os.Getuid() == 0 {
		t.Skip("root can remove any directory")
	}
	require.NoError(t, os.RemoveAll(d.path))
	require.NoError(t, os.Mkdir(d.path, 0o700))
	require.NoError(t, os.WriteFile(note, []byte("theirs"), 0o600))
	// Like another user's directory, this one cannot be emptied or removed.
	require.NoError(t, os.Chmod(d.path, 0o500))
	err := d.Restore()
	require.NoError(t, os.Chmod(d.path, 0o700))
	require.ErrorIs(t, err, os.ErrExist)
	require.EqualValues(t, 1, made.Load())

	require.NoError(t, d.Restore())
	got, err := os.ReadFile(note)
	require.NoError(t, err)
	require.Equal(t, "ours", string(got))
}
