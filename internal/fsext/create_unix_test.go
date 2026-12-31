//go:build unix

package fsext

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// searchOnlyDir makes dir/locked, which the process may search but not
// read, holding locked/inner, and restores its mode on cleanup.
func searchOnlyDir(t *testing.T) (dir, inner string) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	dir, err := ResolvePath(t.TempDir())
	require.NoError(t, err)
	locked := filepath.Join(dir, "locked")
	inner = filepath.Join(locked, "inner")
	require.NoError(t, os.MkdirAll(inner, 0o755))
	require.NoError(t, os.Chmod(locked, 0o111))
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
	_, err = os.OpenRoot(locked)
	require.ErrorIs(t, err, os.ErrPermission, "test needs an unreadable directory")
	return dir, inner
}

// A directory that can be searched but not read, like a 0711 /home, does
// not stop the write, as it would not stop os.Create.
func TestCreateNoFollowPastSearchOnlyDir(t *testing.T) {
	t.Parallel()

	_, inner := searchOnlyDir(t)
	for _, path := range []string{
		filepath.Join(inner, "file.txt"),
		filepath.Join(inner, "new", "file.txt"),
	} {
		f, err := CreateNoFollow(path, 0o644)
		require.NoError(t, err, path)
		_, err = f.WriteString("new")
		require.NoError(t, err)
		require.NoError(t, f.Close())
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		require.Equal(t, "new", string(data))
	}
}

// Stepping past an unreadable directory still refuses a link below it.
func TestCreateNoFollowPastSearchOnlyDirRefusesLink(t *testing.T) {
	t.Parallel()

	dir, _ := searchOnlyDir(t)
	elsewhere := filepath.Join(dir, "elsewhere")
	require.NoError(t, os.Mkdir(elsewhere, 0o755))
	locked := filepath.Join(dir, "locked")
	require.NoError(t, os.Chmod(locked, 0o755))
	require.NoError(t, os.Symlink(elsewhere, filepath.Join(locked, "link")))
	require.NoError(t, os.Chmod(locked, 0o111))

	_, err := CreateNoFollow(filepath.Join(locked, "link", "file.txt"), 0o644)
	require.ErrorIs(t, err, ErrPathChanged)
	entries, err := os.ReadDir(elsewhere)
	require.NoError(t, err)
	require.Empty(t, entries)
}

// twoSearchOnlyDirs makes dir/locked/m/c and dir/locked/other/c, where
// locked, m and other may be searched but not read, and both c are
// ordinary. Modes are restored on cleanup.
func twoSearchOnlyDirs(t *testing.T) (locked string) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	dir, err := ResolvePath(t.TempDir())
	require.NoError(t, err)
	locked = filepath.Join(dir, "locked")
	for _, sub := range []string{"m", "other"} {
		require.NoError(t, os.MkdirAll(filepath.Join(locked, sub, "c"), 0o755))
	}
	t.Cleanup(func() {
		for _, p := range []string{locked, filepath.Join(locked, "m"), filepath.Join(locked, "m.orig"), filepath.Join(locked, "other")} {
			_ = os.Chmod(p, 0o755)
		}
	})
	for _, p := range []string{filepath.Join(locked, "m"), filepath.Join(locked, "other"), locked} {
		require.NoError(t, os.Chmod(p, 0o111))
	}
	return locked
}

// swapForLink replaces locked/m with a link to other, keeping locked
// search-only around the swap.
func swapForLink(t *testing.T, locked string) {
	t.Helper()
	require.NoError(t, os.Chmod(locked, 0o711))
	m := filepath.Join(locked, "m")
	require.NoError(t, os.Rename(m, m+".orig"))
	require.NoError(t, os.Symlink("other", m))
	require.NoError(t, os.Chmod(locked, 0o111))
}

// requireEmpty checks that nothing was written into either c.
func requireEmpty(t *testing.T, locked string) {
	t.Helper()
	for _, sub := range []string{"m.orig", "m", "other"} {
		entries, err := os.ReadDir(filepath.Join(locked, sub, "c"))
		if os.IsNotExist(err) {
			continue
		}
		require.NoError(t, err)
		require.Empty(t, entries, sub)
	}
}

// With two search-only directories in a row, a link among the skipped ones
// is refused: here m already leads to other.
func TestCreateNoFollowRefusesLinkAmongSkippedDirs(t *testing.T) {
	t.Parallel()

	locked := twoSearchOnlyDirs(t)
	swapForLink(t, locked)

	_, err := CreateNoFollow(filepath.Join(locked, "m", "c", "file.txt"), 0o644)
	require.ErrorIs(t, err, ErrPathChanged)
	requireEmpty(t, locked)
}

// A directory that can be entered but not listed still takes files.
func TestCreateNoFollowInUnreadableDirectory(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root can read any directory")
	}

	dir, err := ResolvePath(t.TempDir())
	require.NoError(t, err)
	locked, outside := filepath.Join(dir, "locked"), filepath.Join(dir, "outside")
	require.NoError(t, os.Mkdir(locked, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(locked, "old"), []byte("before"), 0o600))
	require.NoError(t, os.Symlink(outside, filepath.Join(locked, "link")))
	require.NoError(t, os.Chmod(locked, 0o311))
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })

	for _, name := range []string{"old", "new"} {
		f, err := CreateNoFollow(filepath.Join(locked, name), 0o644)
		require.NoError(t, err, name)
		_, err = f.WriteString("x")
		require.NoError(t, err)
		require.NoError(t, f.Close())
		data, err := os.ReadFile(filepath.Join(locked, name))
		require.NoError(t, err)
		require.Equal(t, "x", string(data))
	}
	_, err = CreateNoFollow(filepath.Join(locked, "link"), 0o644)
	require.Error(t, err)
	require.NoFileExists(t, outside)
}
