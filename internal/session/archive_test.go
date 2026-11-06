package session

import (
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/db"
	"github.com/stretchr/testify/require"
)

func TestArchiveRequiresDurableActivity(t *testing.T) {
	dataDir := t.TempDir()
	conn, err := db.Connect(t.Context(), dataDir)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Release(dataDir)) })
	sessions := NewService(db.New(conn), conn)
	root, err := sessions.Create(t.Context(), "root")
	require.NoError(t, err)
	child, err := sessions.CreateTaskSession(t.Context(), "child", root.ID, "child")
	require.NoError(t, err)
	_, err = conn.ExecContext(t.Context(), `
		UPDATE sessions SET last_activity_at = 100;
		CREATE TRIGGER reject_activity BEFORE UPDATE OF last_activity_at ON sessions
		BEGIN SELECT RAISE(ABORT, 'activity write failed'); END;
	`)
	require.NoError(t, err)
	before := time.Now().Unix()
	finish := Activities(sessions).Begin(child.ID)
	finish(nil)
	_, err = sessions.SetArchived(t.Context(), root.ID, true)
	require.ErrorContains(t, err, "activity write failed")
	saved, err := sessions.Get(t.Context(), root.ID)
	require.NoError(t, err)
	require.False(t, saved.Archived)
	require.EqualValues(t, 100, saved.LastActivityAt)
	_, err = conn.ExecContext(t.Context(), "DROP TRIGGER reject_activity")
	require.NoError(t, err)
	changed, err := sessions.ArchiveBefore(t.Context(), root.ID, before)
	require.NoError(t, err)
	require.False(t, changed, "retrying a completion write must recheck age")
	saved, err = sessions.SetArchived(t.Context(), root.ID, true)
	require.NoError(t, err)
	require.True(t, saved.Archived)
	require.GreaterOrEqual(t, saved.LastActivityAt, before)
}

func TestArchiveDoesNotStopReservedOrRunningWork(t *testing.T) {
	dataDir := t.TempDir()
	conn, err := db.Connect(t.Context(), dataDir)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Release(dataDir)) })
	sessions := NewService(db.New(conn), conn)
	root, err := sessions.Create(t.Context(), "root")
	require.NoError(t, err)
	tracker := Activities(sessions)
	release := tracker.Hold(root.ID)
	finish := tracker.Begin(root.ID)
	result := make(chan error, 1)
	go func() {
		_, err := sessions.SetArchived(t.Context(), root.ID, true)
		result <- err
	}()
	select {
	case err := <-result:
		require.ErrorIs(t, err, ErrSessionActive)
	case <-time.After(5 * time.Second):
		t.Fatal("archiving waited for the run instead of skipping it")
	}
	finish(nil)
	_, err = sessions.SetArchived(t.Context(), root.ID, true)
	require.ErrorIs(t, err, ErrSessionActive, "the reservation still protects the session")
	release()
	saved, err := sessions.SetArchived(t.Context(), root.ID, true)
	require.NoError(t, err)
	require.True(t, saved.Archived)
}
