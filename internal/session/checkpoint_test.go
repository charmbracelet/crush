package session

import (
	"testing"

	"github.com/charmbracelet/crush/internal/db"
	"github.com/stretchr/testify/require"
)

func TestCheckpointWritesOnlyItsColumns(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	t.Cleanup(func() { require.NoError(t, db.Release(dataDir)) })
	conn, err := db.Connect(t.Context(), dataDir)
	require.NoError(t, err)
	sessions := NewService(db.New(conn), conn)

	stale, err := sessions.Create(t.Context(), "old title")
	require.NoError(t, err)
	_, err = sessions.Rename(t.Context(), stale.ID, "new title")
	require.NoError(t, err)
	_, err = sessions.AddCost(t.Context(), stale.ID, 1.5)
	require.NoError(t, err)

	stale.SummaryMessageID = "checkpoint"
	stale.SummaryCutMessageID = "cut"
	stale.PromptTokens = 42
	stale.EstimatedUsage = true
	saved, err := sessions.SaveCheckpoint(t.Context(), stale)
	require.NoError(t, err)

	got, err := sessions.Get(t.Context(), stale.ID)
	require.NoError(t, err)
	require.Equal(t, saved, got)
	require.Equal(t, "new title", got.Title)
	require.InDelta(t, 1.5, got.Cost, 1e-9)
	require.Equal(t, "checkpoint", got.SummaryMessageID)
	require.Equal(t, "cut", got.SummaryCutMessageID)
	require.Equal(t, int64(42), got.PromptTokens)
	require.True(t, got.EstimatedUsage)

	_, err = sessions.AddCost(t.Context(), "missing", 1)
	require.ErrorIs(t, err, ErrNotFound)
}
