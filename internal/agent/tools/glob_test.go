package tools

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestGlobFilesScopedPrefixMatchesUnscoped(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	mkfile := func(rel string) {
		full := filepath.Join(root, rel)
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
		require.NoError(t, os.WriteFile(full, []byte("x"), 0o644))
	}
	mkfile("a/b/one.go")
	mkfile("a/b/c/two.go")
	mkfile("a/other.txt")
	mkfile("z/three.go")

	got, _, err := globFiles(context.Background(), "a/**/*.go", root, 100, false)
	require.NoError(t, err)
	require.Len(t, got, 2)
	for _, p := range got {
		require.Contains(t, p, filepath.ToSlash(filepath.Join("a", "b")))
	}
}

func TestGlobFilesDoesNotFollowSymlinkEscape(t *testing.T) {
	t.Parallel()

	// Build a project dir with a symlink pointing outside it. With symlink
	// following disabled, the glob must not pick up files behind the link.
	outside := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(outside, "secret.go"), []byte("x"), 0o644))

	project := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(project, "in.go"), []byte("x"), 0o644))
	link := filepath.Join(project, "escape")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlinks unsupported: %v", err)
	}

	got, _, err := globFiles(context.Background(), "**/*.go", project, 100, false)
	require.NoError(t, err)
	for _, p := range got {
		require.NotContains(t, p, "secret.go", "glob followed a symlink out of the search root")
	}
}

func TestSortByModTimeNewestFirst(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	base := time.Now().Add(-3 * time.Hour)
	names := []string{"oldest.go", "middle.go", "newest.go"}
	paths := make([]string, len(names))
	for i, name := range names {
		paths[i] = filepath.Join(root, name)
		require.NoError(t, os.WriteFile(paths[i], []byte("x"), 0o644))
		modTime := base.Add(time.Duration(i) * time.Hour)
		require.NoError(t, os.Chtimes(paths[i], modTime, modTime))
	}

	sortByModTime(paths)

	require.Equal(t, []string{
		filepath.Join(root, "newest.go"),
		filepath.Join(root, "middle.go"),
		filepath.Join(root, "oldest.go"),
	}, paths, "glob results must be ordered by modification time, newest first")
}

func TestGlobFilesCapsResultsOnLargeTree(t *testing.T) {
	t.Parallel()

	// A tree with far more matches than the limit must still return at
	// most `limit` results and report truncation, regardless of which
	// backend (ripgrep or the doublestar fallback) runs.
	root := t.TempDir()
	for i := range 500 {
		dir := filepath.Join(root, "pkg")
		require.NoError(t, os.MkdirAll(dir, 0o755))
		name := filepath.Join(dir, "file"+string(rune('a'+i%26))+string(rune('a'+(i/26)%26))+"_"+string(rune('0'+i%10))+".go")
		require.NoError(t, os.WriteFile(name, []byte("x"), 0o644))
	}

	got, truncated, err := globFiles(context.Background(), "**/*.go", root, 10, false)
	require.NoError(t, err)
	require.LessOrEqual(t, len(got), 10, "must not exceed limit")
	require.True(t, truncated, "should report truncation on an over-limit tree")
}

func TestGlobFilesHidden(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "visible.go"), []byte("x"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(root, ".hidden.go"), []byte("x"), 0o644))

	excluded, _, err := globFiles(context.Background(), "**/*.go", root, 100, false)
	require.NoError(t, err)
	require.Equal(t, []string{filepath.ToSlash(filepath.Join(root, "visible.go"))}, excluded)

	included, _, err := globFiles(context.Background(), "**/*.go", root, 100, true)
	require.NoError(t, err)
	require.ElementsMatch(t,
		[]string{
			filepath.ToSlash(filepath.Join(root, "visible.go")),
			filepath.ToSlash(filepath.Join(root, ".hidden.go")),
		},
		included,
	)
}
