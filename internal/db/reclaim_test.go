package db

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const tempStoreMemory = 2

func TestConnect_ConvertsExistingDatabaseToIncrementalVacuum(t *testing.T) {
	t.Cleanup(ResetPool)

	ctx := context.Background()
	dataDir := t.TempDir()
	conn, err := Connect(ctx, dataDir)
	require.NoError(t, err)
	require.Equal(t, autoVacuumIncremental, pragmaInt(t, conn, "auto_vacuum"), "new databases start incremental")

	// Turn it back into a database as older versions created it.
	_, err = conn.ExecContext(ctx, "PRAGMA auto_vacuum = NONE")
	require.NoError(t, err)
	_, err = conn.ExecContext(ctx, "VACUUM")
	require.NoError(t, err)
	require.Zero(t, pragmaInt(t, conn, "auto_vacuum"))

	fillSession(t, conn, "keep")
	require.NoError(t, Release(dataDir))

	conn, err = Connect(ctx, dataDir)
	require.NoError(t, err)
	require.Equal(t, autoVacuumIncremental, pragmaInt(t, conn, "auto_vacuum"))
	require.Equal(t, tempStoreMemory, pragmaInt(t, conn, "temp_store"))

	var files int
	require.NoError(t, conn.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM files WHERE session_id = 'keep'`).Scan(&files))
	require.Equal(t, 5, files, "converting must keep the data")
}

func TestReclaim_ShrinksDatabaseAfterDelete(t *testing.T) {
	t.Cleanup(ResetPool)

	ctx := context.Background()
	dataDir := t.TempDir()
	conn, err := Connect(ctx, dataDir)
	require.NoError(t, err)

	dbFile := filepath.Join(dataDir, "crush.db")
	for round := range 2 {
		fillSession(t, conn, "s")
		require.Greater(t, dbSize(t, dbFile), int64(5<<20))

		_, err = conn.ExecContext(ctx, `DELETE FROM sessions`)
		require.NoError(t, err)
		require.NoError(t, Reclaim(ctx, conn), "round %d", round)

		require.Less(t, dbSize(t, dbFile), int64(1<<20), "round %d", round)
	}
}

func TestReclaim_FailsOnClosedDatabase(t *testing.T) {
	t.Cleanup(ResetPool)

	ctx := context.Background()
	conn, err := Connect(ctx, t.TempDir())
	require.NoError(t, err)
	require.NoError(t, conn.Close())

	require.Error(t, Reclaim(ctx, conn))
}

func fillSession(t *testing.T, conn *sql.DB, id string) {
	t.Helper()
	ctx := context.Background()
	content := strings.Repeat("x", 1<<20)
	_, err := conn.ExecContext(ctx, `INSERT INTO sessions (id, title, updated_at, created_at) VALUES (?, 't', 0, 0)`, id)
	require.NoError(t, err)
	for i := range 5 {
		name := string(rune('a' + i))
		_, err = conn.ExecContext(ctx,
			`INSERT INTO files (id, session_id, path, content, version, created_at, updated_at) VALUES (?, ?, ?, ?, 0, 0, 0)`,
			id+name, id, "/"+name, content)
		require.NoError(t, err)
	}
}

func dbSize(t *testing.T, path string) int64 {
	t.Helper()
	total := int64(0)
	for _, suffix := range []string{"", "-wal"} {
		info, err := os.Stat(path + suffix)
		if os.IsNotExist(err) {
			continue
		}
		require.NoError(t, err)
		total += info.Size()
	}
	return total
}

func pragmaInt(t *testing.T, conn *sql.DB, name string) int {
	t.Helper()
	var v int
	require.NoError(t, conn.QueryRowContext(t.Context(), "PRAGMA "+name).Scan(&v))
	return v
}
