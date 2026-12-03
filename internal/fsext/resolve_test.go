package fsext

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRoot(t *testing.T) {
	t.Parallel()

	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	ws := filepath.Join(root, "ws")
	outside := filepath.Join(root, "outside")
	require.NoError(t, os.MkdirAll(filepath.Join(ws, "sub"), 0o755))
	require.NoError(t, os.Mkdir(outside, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(outside, "secret"), nil, 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(ws, "file"), nil, 0o644))

	require.NoError(t, os.Symlink(filepath.Join(outside, "secret"), filepath.Join(ws, "leak")))
	require.NoError(t, os.Symlink(filepath.Join(outside, "missing"), filepath.Join(ws, "dangling")))
	require.NoError(t, os.Symlink("../outside/missing", filepath.Join(ws, "relative-dangling")))
	require.NoError(t, os.Symlink(outside, filepath.Join(ws, "dirlink")))
	require.NoError(t, os.Symlink("file", filepath.Join(ws, "inner")))
	require.NoError(t, os.Symlink("loop", filepath.Join(ws, "loop")))

	wsRoot := NewRoot(ws)

	tests := map[string]struct {
		path     string
		resolved string
		inside   bool
	}{
		"plain file":              {filepath.Join(ws, "file"), filepath.Join(ws, "file"), true},
		"working dir":             {ws, ws, true},
		"new file":                {filepath.Join(ws, "a", "b.txt"), filepath.Join(ws, "a", "b.txt"), true},
		"inner symlink":           {filepath.Join(ws, "inner"), filepath.Join(ws, "file"), true},
		"symlink to outside":      {filepath.Join(ws, "leak"), filepath.Join(outside, "secret"), false},
		"dangling symlink":        {filepath.Join(ws, "dangling"), filepath.Join(outside, "missing"), false},
		"relative dangling":       {filepath.Join(ws, "relative-dangling"), filepath.Join(outside, "missing"), false},
		"through dir symlink":     {filepath.Join(ws, "dirlink", "secret"), filepath.Join(outside, "secret"), false},
		"new file in dir symlink": {filepath.Join(ws, "dirlink", "new", "x"), filepath.Join(outside, "new", "x"), false},
		"dotdot after symlink":    {ws + "/dirlink/../ws/file", filepath.Join(ws, "file"), true},
		"dotdot lexical escape":   {filepath.Join(ws, "..", "outside", "secret"), filepath.Join(outside, "secret"), false},
		"dotdot-prefixed name":    {filepath.Join(ws, "..foo"), filepath.Join(ws, "..foo"), true},
		"dotdot after missing":    {ws + "/missing/../dirlink/x", filepath.Join(outside, "x"), false},
		"dotdot back inside":      {ws + "/missing/../sub/x", filepath.Join(ws, "sub", "x"), true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			resolved, inside := wsRoot.Resolve(tt.path)
			require.Equal(t, tt.resolved, resolved)
			require.Equal(t, tt.inside, inside)
		})
	}

	t.Run("symlink loop is outside", func(t *testing.T) {
		t.Parallel()
		_, inside := wsRoot.Resolve(filepath.Join(ws, "loop"))
		require.False(t, inside)
	})

	t.Run("permission scope", func(t *testing.T) {
		t.Parallel()
		shown, scope, inside := wsRoot.Scope(filepath.Join(ws, "file"))
		require.Equal(t, filepath.Join(ws, "file"), shown)
		require.Equal(t, ws, scope)
		require.True(t, inside)
		shown, scope, inside = wsRoot.Scope(filepath.Join(ws, "dangling"))
		require.Equal(t, filepath.Join(outside, "missing"), shown)
		require.Equal(t, filepath.Join(outside, "missing"), scope)
		require.False(t, inside)
	})

	t.Run("lexical and physical names", func(t *testing.T) {
		t.Parallel()
		link := filepath.Join(root, "wslink")
		require.NoError(t, os.Symlink(ws, link))
		linked := NewRoot(link)
		require.Equal(t, link, linked.Lexical)
		require.Equal(t, ws, linked.Physical)

		rel, ok := linked.Rel(filepath.Join(link, "sub", "x"))
		require.True(t, ok)
		require.Equal(t, filepath.Join("sub", "x"), rel)
		rel, ok = linked.Rel(filepath.Join(ws, "..foo"))
		require.True(t, ok)
		require.Equal(t, "..foo", rel)
		_, ok = linked.Rel(outside)
		require.False(t, ok)

		require.Equal(t, filepath.Join(link, "file"), linked.Rebase(filepath.Join(ws, "file")))
		require.Equal(t, outside, linked.Rebase(outside))
	})

	t.Run("unresolvable root contains nothing", func(t *testing.T) {
		t.Parallel()
		_, inside := NewRoot(filepath.Join(ws, "loop")).Resolve(filepath.Join(ws, "file"))
		require.False(t, inside)
	})
}

func TestHasPrefixKeepsDotDotNamesInside(t *testing.T) {
	t.Parallel()

	dir := filepath.FromSlash("/a/b")
	require.True(t, HasPrefix(filepath.FromSlash("/a/b/..foo"), dir))
	require.True(t, HasPrefix(dir, dir))
	require.False(t, HasPrefix(filepath.FromSlash("/a/bc"), dir))
	require.False(t, HasPrefix(filepath.FromSlash("/a/b/../c"), dir))
}

// TestResolvePathMatchesEvalSymlinks covers the names other programs report
// for a directory: /private/var on macOS and the long form of an 8.3 short
// name such as RUNNER~1 on Windows.
func TestResolvePathMatchesEvalSymlinks(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	want, err := filepath.EvalSymlinks(dir)
	require.NoError(t, err)
	got, err := ResolvePath(dir)
	require.NoError(t, err)
	require.Equal(t, want, got)
	_, inside := NewRoot(dir).Rel(filepath.Join(want, "new.txt"))
	require.True(t, inside)
}
