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

func TestConnect_NewDatabaseIsIncremental(t *testing.T) {
	_, conn := connectTemp(t)
	require.Equal(t, autoVacuumIncremental, pragmaInt(t, conn, "auto_vacuum"))
	require.Equal(t, tempStoreMemory, pragmaInt(t, conn, "temp_store"))
}

func TestConnect_LeavesExistingDatabaseAlone(t *testing.T) {
	dataDir, conn := connectTemp(t)
	makeLegacy(t, conn)
	require.NoError(t, Release(dataDir))

	conn, err := Connect(t.Context(), dataDir)
	require.NoError(t, err)
	require.Zero(t, pragmaInt(t, conn, "auto_vacuum"), "connecting must not rewrite the database")
}

func TestCompact_ConvertsExistingDatabase(t *testing.T) {
	ctx := context.Background()
	dataDir, conn := connectTemp(t)
	makeLegacy(t, conn)
	fillSession(t, conn, "keep")
	fillSession(t, conn, "drop")
	_, err := conn.ExecContext(ctx, `DELETE FROM sessions WHERE id = 'drop'`)
	require.NoError(t, err)
	require.Greater(t, dbSize(t, filepath.Join(dataDir, "crush.db")), int64(10<<20))

	require.NoError(t, Compact(ctx, conn))

	require.Equal(t, autoVacuumIncremental, pragmaInt(t, conn, "auto_vacuum"))
	require.Equal(t, tempStoreMemory, pragmaInt(t, conn, "temp_store"))
	size := dbSize(t, filepath.Join(dataDir, "crush.db"))
	require.Greater(t, size, int64(5<<20))
	require.Less(t, size, int64(7<<20))

	var files int
	require.NoError(t, conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM files WHERE session_id = 'keep'`).Scan(&files))
	require.Equal(t, 5, files, "compacting must keep the data")

	require.NoError(t, Compact(ctx, conn), "compacting an incremental database must work too")
}

func TestReclaim_ShrinksDatabaseAfterDelete(t *testing.T) {
	ctx := context.Background()
	dataDir, conn := connectTemp(t)

	dbFile := filepath.Join(dataDir, "crush.db")
	for round := range 2 {
		fillSession(t, conn, "s")
		require.Greater(t, dbSize(t, dbFile), int64(5<<20))

		_, err := conn.ExecContext(ctx, `DELETE FROM sessions`)
		require.NoError(t, err)
		require.NoError(t, Reclaim(ctx, conn), "round %d", round)

		require.Less(t, dbSize(t, dbFile), int64(1<<20), "round %d", round)
	}
}

func TestReclaim_LegacyDatabaseOnlyTruncatesWal(t *testing.T) {
	ctx := context.Background()
	dataDir, conn := connectTemp(t)
	makeLegacy(t, conn)
	fillSession(t, conn, "s")

	require.NoError(t, Reclaim(ctx, conn))

	info, err := os.Stat(filepath.Join(dataDir, "crush.db-wal"))
	require.NoError(t, err)
	require.Zero(t, info.Size())
}

func TestReclaim_FailsOnClosedDatabase(t *testing.T) {
	_, conn := connectTemp(t)
	require.NoError(t, conn.Close())

	require.Error(t, Reclaim(t.Context(), conn))
	require.Error(t, Compact(t.Context(), conn))
}

// connectTemp opens a database in a fresh data directory. The cleanup is
// registered after the directory's, so the database is closed before
// Windows tries to remove the files it still holds open.
func connectTemp(t *testing.T) (string, *sql.DB) {
	t.Helper()
	dataDir := t.TempDir()
	conn, err := Connect(t.Context(), dataDir)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, Release(dataDir)) })
	return dataDir, conn
}

// makeLegacy turns the database into one as older versions created it. The
// connection must set the pragma itself, as it would otherwise turn the
// VACUUM into a conversion.
func makeLegacy(t *testing.T, conn *sql.DB) {
	t.Helper()
	_, err := conn.ExecContext(t.Context(), "PRAGMA auto_vacuum = NONE")
	require.NoError(t, err)
	_, err = conn.ExecContext(t.Context(), "VACUUM")
	require.NoError(t, err)
	require.Zero(t, pragmaInt(t, conn, "auto_vacuum"))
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
