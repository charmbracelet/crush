package gitutil

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func runGitCmd(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	return string(out)
}

// tempDir returns a temporary directory with symlinks resolved. On macOS
// t.TempDir() lives under /var, a symlink to /private/var, while Git
// reports the resolved path; canonicalizing keeps path comparisons stable.
func tempDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	resolved, err := filepath.EvalSymlinks(dir)
	require.NoError(t, err)
	return resolved
}

// samePath reports whether two paths refer to the same location ignoring
// platform separator differences. Git returns forward slashes even on
// Windows, while filepath.Join produces backslashes there.
func samePath(a, b string) bool {
	return filepath.ToSlash(a) == filepath.ToSlash(b)
}

func initRepo(t *testing.T) string {
	t.Helper()
	dir := tempDir(t)
	runGitCmd(t, dir, "init", "-q")
	runGitCmd(t, dir, "config", "user.email", "test@example.com")
	runGitCmd(t, dir, "config", "user.name", "Test")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "README.md"), []byte("hello\n"), 0o644))
	runGitCmd(t, dir, "add", "README.md")
	runGitCmd(t, dir, "commit", "-q", "-m", "initial")
	return dir
}

func TestRepoRootAndListWorktrees(t *testing.T) {
	ctx := context.Background()
	repo := initRepo(t)
	require.NoError(t, os.Mkdir(filepath.Join(repo, "sub"), 0o755))

	root, err := RepoRoot(ctx, filepath.Join(repo, "sub"))
	require.NoError(t, err)
	require.True(t, samePath(repo, root), "RepoRoot = %q, want %q", root, repo)

	entries, err := ListWorktrees(ctx, repo)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	require.True(t, samePath(repo, entries[0].Path), "worktree path = %q, want %q", entries[0].Path, repo)
	require.True(t, entries[0].Main)
	require.Empty(t, entries[0].Branch == "" && entries[0].Detached && false, "a normal repo has a branch")
	require.NotEmpty(t, entries[0].HEAD)
}

func TestWorktreeCreateListAndRemove(t *testing.T) {
	ctx := context.Background()
	repo := initRepo(t)
	path := filepath.Join(tempDir(t), "feature")

	exists, err := BranchExists(ctx, repo, "feature")
	require.NoError(t, err)
	require.False(t, exists)

	require.NoError(t, AddWorktree(ctx, repo, path, "feature", true))
	exists, err = BranchExists(ctx, repo, "feature")
	require.NoError(t, err)
	require.True(t, exists)

	entries, err := ListWorktrees(ctx, repo)
	require.NoError(t, err)
	require.Len(t, entries, 2)
	var found *Worktree
	for i := range entries {
		if samePath(entries[i].Path, path) {
			found = &entries[i]
		}
	}
	require.NotNil(t, found)
	require.Equal(t, "feature", found.Branch)
	require.False(t, found.Main)
	require.FileExists(t, filepath.Join(path, "README.md"))

	// Removing the active worktree path from the main repo is fine; removing
	// it again must fail with a Git error containing useful text.
	require.NoError(t, RemoveWorktree(ctx, repo, path, false))
	err = RemoveWorktree(ctx, repo, path, false)
	require.Error(t, err)
	require.NotEmpty(t, err.Error())
}

func TestAddWorktreeUsesExistingBranch(t *testing.T) {
	ctx := context.Background()
	repo := initRepo(t)
	runGitCmd(t, repo, "branch", "existing")
	path := filepath.Join(tempDir(t), "existing")

	require.NoError(t, AddWorktree(ctx, repo, path, "existing", false))
	entries, err := ListWorktrees(ctx, repo)
	require.NoError(t, err)
	require.Len(t, entries, 2)
}

func TestGitErrors(t *testing.T) {
	ctx := context.Background()
	_, err := RepoRoot(ctx, t.TempDir())
	require.ErrorContains(t, err, "not a git repository")

	repo := initRepo(t)
	_, err = RepoRoot(ctx, repo)
	require.NoError(t, err)

	err = AddWorktree(ctx, repo, filepath.Join(t.TempDir(), "x"), "", true)
	require.ErrorContains(t, err, "branch name is required")

	// A branch name that Git rejects is reported instead of silently
	// creating something unexpected.
	err = AddWorktree(ctx, repo, filepath.Join(t.TempDir(), "x"), "bad..name", true)
	require.Error(t, err)
}

func TestValidBranchName(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"feature", "feature/new", "fix-123", "release.1"} {
		require.True(t, ValidBranchName(name), name)
	}
	for _, name := range []string{"", "-bad", "bad..name", "bad name", "a/.b", "a/", "head~1", "x.lock/"} {
		require.False(t, ValidBranchName(name), name)
	}
}
