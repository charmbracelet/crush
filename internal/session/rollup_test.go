package session

import (
	"testing"

	"github.com/charmbracelet/crush/internal/db"
	"github.com/stretchr/testify/require"
)

func newRollUpService(t *testing.T) Service {
	t.Helper()
	dataDir := t.TempDir()
	t.Cleanup(func() {
		require.NoError(t, db.Release(dataDir))
		db.ResetPool()
	})
	conn, err := db.Connect(t.Context(), dataDir)
	require.NoError(t, err)
	return NewService(db.New(conn), conn)
}

func TestRollUpCostBillsDeltaOnce(t *testing.T) {
	sessions := newRollUpService(t)
	ctx := t.Context()

	parent, err := sessions.Create(ctx, "parent")
	require.NoError(t, err)
	child, err := sessions.CreateTaskSession(ctx, "tool-1", parent.ID, "child")
	require.NoError(t, err)

	child.Cost = 1.0
	_, err = sessions.Save(ctx, child)
	require.NoError(t, err)

	billed, err := sessions.RollUpCost(ctx, child.ID, parent.ID)
	require.NoError(t, err)
	require.InDelta(t, 1.0, billed, 1e-9)

	billed, err = sessions.RollUpCost(ctx, child.ID, parent.ID)
	require.NoError(t, err)
	require.Zero(t, billed)

	child.Cost = 1.6
	_, err = sessions.Save(ctx, child)
	require.NoError(t, err)
	billed, err = sessions.RollUpCost(ctx, child.ID, parent.ID)
	require.NoError(t, err)
	require.InDelta(t, 0.6, billed, 1e-9)

	parent, err = sessions.Get(ctx, parent.ID)
	require.NoError(t, err)
	require.InDelta(t, 1.6, parent.Cost, 1e-9)
	child, err = sessions.Get(ctx, child.ID)
	require.NoError(t, err)
	require.InDelta(t, 1.6, child.RolledUpCost, 1e-9)
}

// The charge and the record of it are one transaction: when the parent
// cannot be charged, the child must stay owed rather than be marked billed.
func TestRollUpCostLeavesChildOwedWhenParentIsMissing(t *testing.T) {
	sessions := newRollUpService(t)
	ctx := t.Context()

	parent, err := sessions.Create(ctx, "parent")
	require.NoError(t, err)
	child, err := sessions.CreateTaskSession(ctx, "tool-1", parent.ID, "child")
	require.NoError(t, err)
	child.Cost = 1.0
	_, err = sessions.Save(ctx, child)
	require.NoError(t, err)

	_, err = sessions.RollUpCost(ctx, child.ID, "missing")
	require.ErrorIs(t, err, ErrNotFound)

	child, err = sessions.Get(ctx, child.ID)
	require.NoError(t, err)
	require.Zero(t, child.RolledUpCost)

	billed, err := sessions.RollUpCost(ctx, child.ID, parent.ID)
	require.NoError(t, err)
	require.InDelta(t, 1.0, billed, 1e-9)
}
