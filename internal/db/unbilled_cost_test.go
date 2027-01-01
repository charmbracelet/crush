package db

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"
)

// The Crush that made the existing sessions billed their parents itself, so
// upgrading, and doing so again after a downgrade, must leave nothing owed.
func TestUnbilledCostMigrationOwesNothingForExistingSessions(t *testing.T) {
	t.Parallel()
	const before = 20261229000000

	require.NoError(t, initGoose())
	conn, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "crush.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	require.NoError(t, goose.UpTo(conn, "migrations", before))
	_, err = conn.ExecContext(t.Context(), `INSERT INTO sessions
		(id, parent_session_id, title, cost, created_at, updated_at) VALUES
		('parent', NULL, 'parent', 3, 100, 100), ('child', 'parent', 'child', 1, 100, 100)`)
	require.NoError(t, err)

	want := map[string]float64{"parent": 3, "child": 1}
	requireUnchanged := func() {
		t.Helper()
		for id, cost := range want {
			var got float64
			var updatedAt int64
			require.NoError(t, conn.QueryRowContext(t.Context(),
				`SELECT cost, updated_at FROM sessions WHERE id = ?`, id).Scan(&got, &updatedAt))
			require.InDelta(t, cost, got, 0)
			require.EqualValues(t, 100, updatedAt, "a migration must not make a session look recent")
		}
	}
	for range 2 {
		require.NoError(t, goose.Up(conn, "migrations"))
		requireUnchanged()
		q := New(conn)
		child, err := q.GetSessionByID(t.Context(), "child")
		require.NoError(t, err)
		require.Zero(t, child.UnbilledCost)

		// This one is still owed when the downgrade comes.
		child, err = q.AddSessionCost(t.Context(), AddSessionCostParams{ID: "child", Cost: 0.5})
		require.NoError(t, err)
		require.InDelta(t, 0.5, child.UnbilledCost, 0)
		want["child"] += 0.5
		_, err = conn.ExecContext(t.Context(), `UPDATE sessions SET updated_at = 100`)
		require.NoError(t, err)

		require.NoError(t, goose.DownTo(conn, "migrations", before))
		requireUnchanged()
	}
}

// Every prompt looks for unbilled subagents, so that must not read every
// session in the database.
func TestUnbilledCostsUseTheParentIndex(t *testing.T) {
	t.Parallel()
	conn, err := Connect(t.Context(), t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	got := queryPlan(t, conn, listSessionTreeUnbilled, "s1")
	require.Contains(t, got, "idx_sessions_parent_session_id")
	require.NotContains(t, got, "AUTOMATIC")
}
