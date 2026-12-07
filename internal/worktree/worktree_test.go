package worktree

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/charmbracelet/crush/internal/db"
	"github.com/stretchr/testify/require"
)

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
}

func initRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	runGit(t, dir, "init", "-b", "main")
	runGit(t, dir, "config", "user.email", "test@example.com")
	runGit(t, dir, "config", "user.name", "Test")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "README.md"), []byte("hi\n"), 0o644))
	runGit(t, dir, "add", "README.md")
	runGit(t, dir, "commit", "-m", "init")
	return dir
}

func openTestDB(t *testing.T) *db.Queries {
	t.Helper()
	dataDir := t.TempDir()
	conn, err := db.Connect(t.Context(), dataDir)
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, db.Release(dataDir))
		db.ResetPool()
	})
	return db.New(conn)
}

// TestServicePersistsWorktrees verifies List records the live worktrees,
// Create records the new one, and Remove drops its row.
func TestServicePersistsWorktrees(t *testing.T) {
	repo := initRepo(t)
	q := openTestDB(t)
	svc := NewService(q, repo)
	ctx := t.Context()

	entries, err := svc.List(ctx)
	require.NoError(t, err)
	require.Len(t, entries, 1)

	stored, err := q.ListWorktrees(ctx)
	require.NoError(t, err)
	require.Len(t, stored, 1)
	require.True(t, sameDir(repo, stored[0].Directory),
		"stored worktree directory %q should be the repository %q", stored[0].Directory, repo)

	path, err := svc.Create(ctx, "feat")
	require.NoError(t, err)

	entries, err = svc.List(ctx)
	require.NoError(t, err)
	require.Len(t, entries, 2)

	stored, err = q.ListWorktrees(ctx)
	require.NoError(t, err)
	require.Len(t, stored, 2)

	require.NoError(t, svc.Remove(ctx, path, true))

	stored, err = q.ListWorktrees(ctx)
	require.NoError(t, err)
	require.Len(t, stored, 1)
	require.True(t, sameDir(repo, stored[0].Directory),
		"stored worktree directory %q should be the repository %q", stored[0].Directory, repo)
}

// TestServiceFallsBackToStoredInventory verifies List returns the stored
// rows when the directory is not a Git repository.
func TestServiceFallsBackToStoredInventory(t *testing.T) {
	q := openTestDB(t)
	ctx := t.Context()
	dir := t.TempDir()

	_, err := q.UpsertWorktree(ctx, db.UpsertWorktreeParams{Directory: dir, Strategy: StrategyGit})
	require.NoError(t, err)

	svc := NewService(q, dir)
	entries, err := svc.List(ctx)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	require.Equal(t, dir, entries[0].Path)
	require.True(t, entries[0].Main)
}
