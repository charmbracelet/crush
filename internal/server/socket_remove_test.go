package server

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestRemoveSocket_RefusesRegularFile guards against stale-socket cleanup
// deleting a file that --host was pointed at by mistake.
func TestRemoveSocket_RefusesRegularFile(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "crush.json")
	require.NoError(t, os.WriteFile(path, []byte("{}"), 0o600))

	err := removeSocket(path)
	require.ErrorIs(t, err, ErrNotSocket)
	require.ErrorContains(t, err, path+" exists and is not a socket")
	got, err := os.ReadFile(path)
	require.NoError(t, err, "a regular file must never be removed")
	require.Equal(t, "{}", string(got))
}

// TestRemoveSocket_RefusesDirectory guards against stale-socket cleanup
// deleting an empty directory.
func TestRemoveSocket_RefusesDirectory(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "dir")
	require.NoError(t, os.Mkdir(path, 0o700))

	require.ErrorIs(t, removeSocket(path), ErrNotSocket)
	fi, err := os.Stat(path)
	require.NoError(t, err, "a directory must never be removed")
	require.True(t, fi.IsDir())
}

func TestRemoveSocket_MissingPath(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "s.sock")
	require.ErrorIs(t, removeSocket(path), fs.ErrNotExist)
}
