package fsext

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCreateNoFollow(t *testing.T) {
	t.Parallel()

	write := func(t *testing.T, path string) error {
		t.Helper()
		f, err := CreateNoFollow(path, 0o644)
		if err != nil {
			return err
		}
		_, err = f.WriteString("new")
		require.NoError(t, err)
		return f.Close()
	}

	t.Run("creates missing parents", func(t *testing.T) {
		t.Parallel()
		dir, err := ResolvePath(t.TempDir())
		require.NoError(t, err)
		path := filepath.Join(dir, "a", "b", "file.txt")
		require.NoError(t, write(t, path))
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		require.Equal(t, "new", string(data))
	})

	t.Run("truncates an existing file", func(t *testing.T) {
		t.Parallel()
		dir, err := ResolvePath(t.TempDir())
		require.NoError(t, err)
		path := filepath.Join(dir, "file.txt")
		require.NoError(t, os.WriteFile(path, []byte("much longer old content"), 0o644))
		require.NoError(t, write(t, path))
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		require.Equal(t, "new", string(data))
	})

	t.Run("refuses a link as the file", func(t *testing.T) {
		t.Parallel()
		dir, err := ResolvePath(t.TempDir())
		require.NoError(t, err)
		target := filepath.Join(dir, "target.txt")
		require.NoError(t, os.WriteFile(target, []byte("old"), 0o644))
		link := filepath.Join(dir, "link.txt")
		require.NoError(t, os.Symlink("target.txt", link))

		require.ErrorIs(t, write(t, link), ErrPathChanged)
		data, err := os.ReadFile(target)
		require.NoError(t, err)
		require.Equal(t, "old", string(data))
	})

	t.Run("refuses a link high above the file", func(t *testing.T) {
		t.Parallel()
		dir, err := ResolvePath(t.TempDir())
		require.NoError(t, err)
		real := filepath.Join(dir, "real", "deep")
		require.NoError(t, os.MkdirAll(real, 0o755))
		require.NoError(t, os.Symlink("real", filepath.Join(dir, "link")))

		// Every component is checked through its parent's handle, not
		// only the ones near the file.
		require.ErrorIs(t, write(t, filepath.Join(dir, "link", "deep", "file.txt")), ErrPathChanged)
		entries, err := os.ReadDir(real)
		require.NoError(t, err)
		require.Empty(t, entries)
	})

	t.Run("reports an existing directory as one", func(t *testing.T) {
		t.Parallel()
		dir, err := ResolvePath(t.TempDir())
		require.NoError(t, err)
		require.NoError(t, os.Mkdir(filepath.Join(dir, "sub"), 0o755))

		err = write(t, filepath.Join(dir, "sub"))
		require.ErrorContains(t, err, "is a directory")
		require.NotErrorIs(t, err, ErrPathChanged)
	})

	t.Run("refuses a link as a parent", func(t *testing.T) {
		t.Parallel()
		dir, err := ResolvePath(t.TempDir())
		require.NoError(t, err)
		real := filepath.Join(dir, "real")
		require.NoError(t, os.Mkdir(real, 0o755))
		require.NoError(t, os.Symlink("real", filepath.Join(dir, "link")))

		// An existing linked ancestor, and a linked directory to create in.
		require.ErrorIs(t, write(t, filepath.Join(dir, "link", "file.txt")), ErrPathChanged)
		require.ErrorIs(t, write(t, filepath.Join(dir, "link", "sub", "file.txt")), ErrPathChanged)
		entries, err := os.ReadDir(real)
		require.NoError(t, err)
		require.Empty(t, entries)
	})
}
