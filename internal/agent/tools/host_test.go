package tools

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// fakeHost reads the files it has, refusing others as an editor does those
// outside its project.
type fakeHost struct {
	files map[string]string
}

func (h *fakeHost) Can(HostOp) bool { return true }

func (h *fakeHost) ReadTextFile(_ context.Context, path string) (string, error) {
	if content, ok := h.files[path]; ok {
		return content, nil
	}
	return "", errors.New("not in the project")
}

func (h *fakeHost) WriteTextFile(context.Context, string, string) error { return nil }

func (h *fakeHost) RunCommand(context.Context, CommandRequest) (CommandResult, error) {
	return CommandResult{}, nil
}

func TestReadThroughHostFallsBackToDisk(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	open, outside := filepath.Join(dir, "open.txt"), filepath.Join(dir, "outside.txt")
	require.NoError(t, os.WriteFile(open, []byte("saved\n"), 0o644))
	require.NoError(t, os.WriteFile(outside, []byte("on disk\n"), 0o644))
	h := &fakeHost{files: map[string]string{open: "unsaved\n"}}
	ctx := WithHost(t.Context(), h)

	read := func(path string) (string, string, error) {
		content, err := readFile(ctx, path)
		viewed, _, viewErr := readTextFile(ctx, path, path, 0, 10, MaxViewSize)
		return string(content), viewed, errors.Join(err, viewErr)
	}
	content, viewed, err := read(open)
	require.NoError(t, err)
	require.Equal(t, "unsaved\n", content)
	require.Equal(t, "unsaved\n", viewed)

	content, viewed, err = read(outside)
	require.NoError(t, err)
	require.Equal(t, "on disk\n", content)
	require.Equal(t, "on disk\n", viewed)

	_, _, err = read(filepath.Join(dir, "missing.txt"))
	require.ErrorIs(t, err, os.ErrNotExist)

	// The host may hold unsaved changes to a file it read before.
	delete(h.files, open)
	_, err = readFile(ctx, open)
	require.ErrorContains(t, err, "not in the project")
}
