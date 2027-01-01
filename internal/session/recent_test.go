package session

import (
	"testing"

	"github.com/charmbracelet/crush/internal/db"
	"github.com/stretchr/testify/require"
)

func TestRecentSession(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	t.Cleanup(func() { require.NoError(t, db.Release(dataDir)) })
	conn, err := db.Connect(t.Context(), dataDir)
	require.NoError(t, err)
	sessions := NewService(db.New(conn), conn)

	old, err := sessions.Create(t.Context(), "old")
	require.NoError(t, err)
	recent, err := sessions.Create(t.Context(), "recent")
	require.NoError(t, err)
	child, err := sessions.CreateTaskSession(t.Context(), "call", recent.ID, "child")
	require.NoError(t, err)
	// updated_at itself does not fire the trigger, so the test can set it.
	for id, at := range map[string]int64{old.ID: 100, recent.ID: 200, child.ID: 300} {
		_, err = conn.ExecContext(t.Context(), "UPDATE sessions SET updated_at = ? WHERE id = ?", at, id)
		require.NoError(t, err)
	}

	last, err := sessions.GetLast(t.Context())
	require.NoError(t, err)
	require.Equal(t, recent.ID, last.ID, "a subagent session must not be resumed")

	_, err = sessions.Rename(t.Context(), old.ID, "renamed")
	require.NoError(t, err)
	last, err = sessions.GetLast(t.Context())
	require.NoError(t, err)
	require.Equal(t, recent.ID, last.ID, "renaming must not make a session the most recent")

	_, err = sessions.Save(t.Context(), old, 0)
	require.NoError(t, err)
	last, err = sessions.GetLast(t.Context())
	require.NoError(t, err)
	require.Equal(t, old.ID, last.ID, "saving still does")
}
