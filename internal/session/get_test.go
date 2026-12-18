package session

import (
	"database/sql"
	"testing"

	"github.com/charmbracelet/crush/internal/db"
	"github.com/stretchr/testify/require"
)

func TestGetMissingSessionIsNotFound(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	t.Cleanup(func() {
		require.NoError(t, db.Release(dataDir))
	})

	conn, err := db.Connect(t.Context(), dataDir)
	require.NoError(t, err)
	svc := NewService(db.New(conn), conn)

	_, err = svc.Get(t.Context(), "missing")
	require.ErrorIs(t, err, ErrNotFound)
	require.ErrorIs(t, err, sql.ErrNoRows)
}
