package db

import (
	"io/fs"
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"
)

func TestActivityMigrationUsesConversationHistory(t *testing.T) {
	dataDir := t.TempDir()
	conn, err := Connect(t.Context(), dataDir)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, Release(dataDir)) })
	migrations, err := fs.Sub(FS, "migrations")
	require.NoError(t, err)
	provider, err := goose.NewProvider(goose.DialectSQLite3, conn, migrations)
	require.NoError(t, err)
	_, err = provider.DownTo(t.Context(), 20260928000001)
	require.NoError(t, err)
	_, err = conn.ExecContext(t.Context(), `
		INSERT INTO sessions (id, parent_session_id, title, created_at, updated_at) VALUES
		('root', NULL, 'root', 100, 900),
		('child', 'root', 'child', 150, 800),
		('empty', NULL, 'empty', 200, 700);
		INSERT INTO messages (id, session_id, role, created_at, updated_at) VALUES
		('a', 'root', 'assistant', 250, 300),
		('b', 'child', 'assistant', 350, 400);
		-- Message inserts above bump updated_at to now via the old trigger.
		-- Rewind updated_at to historical values, then restore the old trigger
		-- so the migration must replace it before backfilling last_activity_at.
		DROP TRIGGER update_sessions_updated_at;
		UPDATE sessions SET updated_at = CASE id WHEN 'root' THEN 900 WHEN 'child' THEN 800 ELSE 700 END;
		CREATE TRIGGER update_sessions_updated_at AFTER UPDATE ON sessions
		BEGIN
			UPDATE sessions SET updated_at = strftime('%s', 'now') WHERE id = new.id;
		END;
	`)
	require.NoError(t, err)
	_, err = provider.UpTo(t.Context(), 20261203000000)
	require.NoError(t, err)
	for id, want := range map[string]struct{ activity, updated int64 }{
		"root":  {activity: 400, updated: 900},
		"child": {activity: 400, updated: 800},
		"empty": {activity: 200, updated: 700},
	} {
		var activity, updated int64
		err := conn.QueryRowContext(t.Context(), "SELECT last_activity_at, updated_at FROM sessions WHERE id = ?", id).Scan(&activity, &updated)
		require.NoError(t, err)
		require.Equal(t, want.activity, activity)
		// Backfill must preserve historical updated_at rather than firing the trigger.
		require.Equal(t, want.updated, updated)
	}
}
