package db

import (
	"fmt"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestAcquireDataDirLock_ContenderSeesOwnerInfo guards that a contender can
// still read the holder's owner info, which a whole-file lock on Windows
// made unreadable.
func TestAcquireDataDirLock_ContenderSeesOwnerInfo(t *testing.T) {
	dataDir := t.TempDir()

	held, err := acquireDataDirLock(dataDir, "")
	require.NoError(t, err)
	t.Cleanup(held.release)

	_, err = acquireDataDirLock(dataDir, "")
	require.ErrorIs(t, err, ErrDataDirLocked)
	require.Contains(t, err.Error(), fmt.Sprintf("owner pid=%d ", os.Getpid()))
}

// TestAcquireDataDirLock_ContenderSeesServer guards that a contender can
// tell which Crush server holds the lock, so it can point the user at it.
func TestAcquireDataDirLock_ContenderSeesServer(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	const addr = "unix:///tmp/crush-1000/crush-1000.sock"

	held, err := acquireDataDirLock(dataDir, addr)
	require.NoError(t, err)
	t.Cleanup(held.release)

	_, err = acquireDataDirLock(dataDir, "")
	require.ErrorIs(t, err, ErrDataDirLocked)
	var locked *DataDirLockedError
	require.ErrorAs(t, err, &locked)
	require.Equal(t, os.Getpid(), locked.Owner.PID)
	require.Equal(t, addr, locked.Owner.Server)
	require.Contains(t, err.Error(), "server="+addr+")")
	require.Equal(t, fmt.Sprintf("this project is open in another Crush process (pid %d, server %s); pass --host %s to use it",
		os.Getpid(), addr, addr), locked.Hint())
}

func TestDataDirLockedError_HintWithoutServer(t *testing.T) {
	t.Parallel()
	err := &DataDirLockedError{Dir: "/p/.crush", Owner: DataDirOwner{PID: 42}}
	require.Equal(t, "this project is open in another Crush process (pid 42)", err.Hint())
	require.Equal(t, ErrDataDirLocked.Error()+": /p/.crush (owner pid=42)", err.Error())
}
