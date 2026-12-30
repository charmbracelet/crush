package db

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"
)

// A database from before rolled_up_cost existed was billed under rules that
// assumed a parent had been charged for everything its sub-agents cost, so
// upgrading must treat every existing session as fully rolled up. Anything
// else would bill the parent for old runs again on the next resume.
func TestRolledUpCostBackfillTreatsExistingSessionsAsBilled(t *testing.T) {
	t.Parallel()

	require.NoError(t, initGoose())
	conn, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "crush.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	require.NoError(t, goose.UpTo(conn, "migrations", 20261229000000))
	for _, row := range []struct {
		id   string
		cost float64
	}{{"child", 1.0}, {"free", 0}} {
		_, err := conn.ExecContext(t.Context(),
			`INSERT INTO sessions (id, title, cost, created_at, updated_at) VALUES (?, ?, ?, 100, 100)`,
			row.id, row.id, row.cost)
		require.NoError(t, err)
	}

	require.NoError(t, goose.Up(conn, "migrations"))

	q := New(conn)
	child, err := q.GetSessionByID(t.Context(), "child")
	require.NoError(t, err)
	require.InDelta(t, 1.0, child.RolledUpCost, 1e-9, "an existing session is already billed")
	require.EqualValues(t, 100, child.UpdatedAt, "the backfill must not make the session look recent")

	free, err := q.GetSessionByID(t.Context(), "free")
	require.NoError(t, err)
	require.Zero(t, free.RolledUpCost)

	// Sessions created after the upgrade start with nothing billed.
	created, err := q.CreateSession(t.Context(), CreateSessionParams{ID: "new", Title: "new", Cost: 0.5})
	require.NoError(t, err)
	require.Zero(t, created.RolledUpCost)
}
