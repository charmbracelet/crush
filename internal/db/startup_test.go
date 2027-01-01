package db

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	filelock "github.com/charmbracelet/crush/internal/lock"
	"github.com/stretchr/testify/require"
)

// A second process opening the database must wait for a lock the first one
// holds, starting with the very first pragma.
func TestOpenDBWaitsForALockedDatabase(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "crush.db")
	holder, err := sql.Open("sqlite", path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = holder.Close() })
	holder.SetMaxOpenConns(1)
	_, err = holder.ExecContext(t.Context(), "CREATE TABLE t (x); BEGIN EXCLUSIVE")
	require.NoError(t, err)

	conn, err := openDB(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	pinged := make(chan error, 1)
	go func() { pinged <- conn.PingContext(t.Context()) }()
	select {
	case err := <-pinged:
		t.Fatalf("open did not wait for the lock: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	_, err = holder.ExecContext(t.Context(), "COMMIT")
	require.NoError(t, err)
	require.NoError(t, <-pinged)
}

func TestConnectWaitsForAnotherProcessToMigrate(t *testing.T) {
	t.Cleanup(ResetPool)

	dataDir := t.TempDir()
	release, err := filelock.TryFile(filepath.Join(dataDir, "migrate.lock"))
	require.NoError(t, err)

	connected := make(chan error, 1)
	go func() {
		_, err := Connect(t.Context(), dataDir)
		connected <- err
	}()
	select {
	case err := <-connected:
		release()
		t.Fatalf("connect did not wait for the migration lock: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	release()
	require.NoError(t, <-connected)
	require.NoError(t, Release(dataDir))
}
