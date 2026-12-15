package filetracker

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/charmbracelet/crush/internal/db"
	"github.com/stretchr/testify/require"
)

type testEnv struct {
	ctx        context.Context
	q          *db.Queries
	svc        Service
	workingDir string
}

func setupTest(t *testing.T) *testEnv {
	t.Helper()

	conn, err := db.Connect(t.Context(), t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { conn.Close() })

	q := db.New(conn)
	workingDir := t.TempDir()
	return &testEnv{
		ctx:        t.Context(),
		q:          q,
		svc:        NewService(q, workingDir),
		workingDir: workingDir,
	}
}

func (e *testEnv) createSession(t *testing.T, sessionID string) {
	t.Helper()
	_, err := e.q.CreateSession(e.ctx, db.CreateSessionParams{
		ID:    sessionID,
		Title: "Test Session",
	})
	require.NoError(t, err)
}

func TestService_RecordRead(t *testing.T) {
	env := setupTest(t)

	sessionID := "test-session-1"
	path := "/path/to/file.go"
	env.createSession(t, sessionID)

	env.svc.RecordRead(env.ctx, sessionID, path)

	lastRead := env.svc.LastReadTime(env.ctx, sessionID, path)
	require.False(t, lastRead.IsZero(), "expected non-zero time after recording read")
	require.WithinDuration(t, time.Now(), lastRead, 2*time.Second)
}

func TestReadStatusUsesObservedFileVersion(t *testing.T) {
	env := setupTest(t)
	env.createSession(t, "reader")
	path := filepath.Join(env.workingDir, "handoff.md")
	stamp := time.Now().Add(2 * time.Hour).Truncate(time.Second)
	require.NoError(t, os.WriteFile(path, []byte("draft"), 0o600))
	require.NoError(t, os.Chtimes(path, stamp, stamp))
	info, err := os.Stat(path)
	require.NoError(t, err)
	_, ok := env.svc.ReadStatus(env.ctx, "reader", path, info)
	require.False(t, ok)
	env.svc.RecordReadVersion(env.ctx, "reader", path, info)
	_, ok = env.svc.ReadStatus(env.ctx, "reader", path, info)
	require.True(t, ok)

	for _, changed := range []time.Time{stamp.Add(time.Millisecond), stamp.Add(-time.Hour)} {
		require.NoError(t, os.Chtimes(path, changed, changed))
		current, err := os.Stat(path)
		require.NoError(t, err)
		_, ok := env.svc.ReadStatus(env.ctx, "reader", path, current)
		require.False(t, ok)
	}

	require.NoError(t, os.WriteFile(path, []byte("draft with review"), 0o600))
	require.NoError(t, os.Chtimes(path, stamp, stamp))
	current, err := os.Stat(path)
	require.NoError(t, err)
	_, ok = env.svc.ReadStatus(env.ctx, "reader", path, current)
	require.False(t, ok)
	env.svc.RecordRead(env.ctx, "reader", path)
	_, ok = env.svc.ReadStatus(env.ctx, "reader", path, current)
	require.True(t, ok)
}

func TestReadStatusForReadsBeforeVersionTracking(t *testing.T) {
	env := setupTest(t)
	env.createSession(t, "reader")
	path := filepath.Join(env.workingDir, "guide.md")
	require.NoError(t, os.WriteFile(path, []byte("guide"), 0o600))
	require.NoError(t, env.q.RecordFileRead(env.ctx, db.RecordFileReadParams{
		SessionID: "reader", Path: "guide.md",
	}))
	at := env.svc.LastReadTime(env.ctx, "reader", path)
	require.False(t, at.IsZero())
	for _, delta := range []time.Duration{-time.Hour, time.Hour} {
		stamp := at.Add(delta)
		require.NoError(t, os.Chtimes(path, stamp, stamp))
		info, err := os.Stat(path)
		require.NoError(t, err)
		_, unchanged := env.svc.ReadStatus(env.ctx, "reader", path, info)
		require.Equal(t, delta < 0, unchanged)
	}
}

func TestService_LastReadTime_NotFound(t *testing.T) {
	env := setupTest(t)

	lastRead := env.svc.LastReadTime(env.ctx, "nonexistent-session", "/nonexistent/path")
	require.True(t, lastRead.IsZero(), "expected zero time for unread file")
}

func TestService_RecordRead_UpdatesTimestamp(t *testing.T) {
	env := setupTest(t)

	sessionID := "test-session-2"
	path := "/path/to/file.go"
	env.createSession(t, sessionID)

	env.svc.RecordRead(env.ctx, sessionID, path)
	firstRead := env.svc.LastReadTime(env.ctx, sessionID, path)
	require.False(t, firstRead.IsZero())

	synctest.Test(t, func(t *testing.T) {
		time.Sleep(100 * time.Millisecond)
		synctest.Wait()
		env.svc.RecordRead(env.ctx, sessionID, path)
		secondRead := env.svc.LastReadTime(env.ctx, sessionID, path)

		require.False(t, secondRead.Before(firstRead), "second read time should not be before first")
	})
}

func TestService_RecordRead_DifferentSessions(t *testing.T) {
	env := setupTest(t)

	path := "/shared/file.go"
	session1, session2 := "session-1", "session-2"
	env.createSession(t, session1)
	env.createSession(t, session2)

	env.svc.RecordRead(env.ctx, session1, path)

	lastRead1 := env.svc.LastReadTime(env.ctx, session1, path)
	require.False(t, lastRead1.IsZero())

	lastRead2 := env.svc.LastReadTime(env.ctx, session2, path)
	require.True(t, lastRead2.IsZero(), "session 2 should not see session 1's read")
}

func TestService_RecordRead_DifferentPaths(t *testing.T) {
	env := setupTest(t)

	sessionID := "test-session-3"
	path1, path2 := "/path/to/file1.go", "/path/to/file2.go"
	env.createSession(t, sessionID)

	env.svc.RecordRead(env.ctx, sessionID, path1)

	lastRead1 := env.svc.LastReadTime(env.ctx, sessionID, path1)
	require.False(t, lastRead1.IsZero())

	lastRead2 := env.svc.LastReadTime(env.ctx, sessionID, path2)
	require.True(t, lastRead2.IsZero(), "path2 should not be recorded")
}

// TestService_PathsRelativeToWorkingDir guards that read records resolve
// against the workspace, so they survive a server running from another cwd.
func TestService_PathsRelativeToWorkingDir(t *testing.T) {
	env := setupTest(t)
	sessionID := "test-session-4"
	path := filepath.Join(env.workingDir, "main.go")
	env.createSession(t, sessionID)

	t.Chdir(t.TempDir())
	NewService(env.q, env.workingDir).RecordRead(env.ctx, sessionID, path)
	t.Chdir(t.TempDir())
	require.False(t, NewService(env.q, env.workingDir).LastReadTime(env.ctx, sessionID, path).IsZero())
}
