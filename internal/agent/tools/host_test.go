package tools

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/fsext"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/shell"
)

// fakeHost reads the files it has, refusing others as an editor does those
// outside its project, and runs commands until they are cancelled.
type fakeHost struct {
	files    map[string]string
	commands chan CommandRequest
	stopped  chan struct{}
}

func (h *fakeHost) Can(HostOp) bool { return true }

func (h *fakeHost) ReadTextFile(_ context.Context, path string) (string, error) {
	if content, ok := h.files[path]; ok {
		return content, nil
	}
	return "", errors.New("not in the project")
}

func (h *fakeHost) WriteTextFile(_ context.Context, path, content string) error {
	if _, ok := h.files[path]; !ok {
		return errors.New("not in the project")
	}
	h.files[path] = content
	return nil
}

func (h *fakeHost) RunCommand(ctx context.Context, req CommandRequest) (CommandResult, error) {
	h.commands <- req
	_, _ = io.WriteString(req.Output, "listening\n")
	<-ctx.Done()
	close(h.stopped)
	return CommandResult{}, ctx.Err()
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

func TestWriteThroughHostFallsBackToDisk(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	open, outside, created := filepath.Join(dir, "open.txt"), filepath.Join(dir, "outside.txt"), filepath.Join(dir, "new.txt")
	require.NoError(t, os.WriteFile(open, []byte("saved\n"), 0o644))
	require.NoError(t, os.WriteFile(outside, []byte("on disk\n"), 0o644))
	h := &fakeHost{files: map[string]string{open: "unsaved\n"}}
	ctx := WithHost(t.Context(), h)
	onDisk := func(path string) string {
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		return string(data)
	}

	write := func(ctx context.Context, path, seen, content string) error {
		return newWriteTarget(ctx, fsext.NewRoot(dir), path).replace(ctx, seen, content)
	}

	// The host writes what it can.
	_, err := readFile(ctx, open)
	require.NoError(t, err)
	require.NoError(t, write(ctx, open, "unsaved\n", "edited\n"))
	require.Equal(t, "edited\n", h.files[open])
	require.Equal(t, "saved\n", onDisk(open))

	// It refuses files outside the project, read first or new.
	_, err = readFile(ctx, outside)
	require.NoError(t, err)
	require.NoError(t, write(ctx, outside, "on disk\n", "edited\n"))
	require.Equal(t, "edited\n", onDisk(outside))
	require.NoError(t, write(ctx, created, "", "new\n"))
	require.Equal(t, "new\n", onDisk(created))

	// It may hold unsaved changes to a file it read before.
	delete(h.files, open)
	require.ErrorContains(t, write(ctx, open, "edited\n", "clobbered\n"), "not in the project")
	require.Equal(t, "saved\n", onDisk(open))

	// A file deleted since the host read it can be made again, whatever the
	// host still holds of it.
	for _, buffers := range []map[string]string{{}, {open: "stale\n"}} {
		h.files = buffers
		require.NoError(t, os.RemoveAll(open))
		err := write(ctx, open, "", "again\n")
		if _, held := buffers[open]; held {
			require.NoError(t, err)
			require.Equal(t, "again\n", buffers[open])
		}
	}
	h.files = map[string]string{}

	// A cancelled call writes nothing.
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	require.Error(t, write(cancelled, outside, "edited\n", "late\n"))
	require.Equal(t, "edited\n", onDisk(outside))
}

func TestBashOnHostMovesToTheBackground(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	perms := &recordingPermissionService{Broker: pubsub.NewBroker[permission.PermissionRequest](), allow: true}
	hostEnv := func() []string { return []string{"FROM_CONFIG=yes", "EDITOR=vim"} }
	tool := NewBashTool(perms, dir, dir, &config.Attribution{TrailerStyle: config.TrailerStyleNone}, "test-model",
		config.DefaultMaxBackgroundJobs, shell.CoreutilsTurtle, nil, BackgroundJobs{after: time.Second}, nil, os.Environ, hostEnv, false)
	h := &fakeHost{commands: make(chan CommandRequest, 1), stopped: make(chan struct{})}
	ctx := WithHost(context.WithValue(t.Context(), SessionIDContextKey, "host-session"), h)
	ctx = shell.WithEnv(ctx, "FROM_RUN=yes")

	resp := runBashTool(t, tool, ctx, BashParams{Description: "Serve", Command: "serve --port 1"})
	require.False(t, resp.IsError, resp.Content)
	require.Contains(t, resp.Content, "moved to background")
	var meta BashResponseMetadata
	require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &meta))
	job, ok := shell.GetBackgroundShellManager().Get(meta.ShellID)
	require.True(t, ok)
	stdout, _, done, _ := job.GetOutput()
	require.False(t, done)
	require.Equal(t, "listening\n", stdout)

	env := (<-h.commands).Env
	require.Subset(t, env, []string{"FROM_CONFIG=yes", "FROM_RUN=yes", "GIT_EDITOR=false", "EDITOR=false", "PAGER=cat", "CRUSH=1"})
	require.NotContains(t, env, "EDITOR=vim")

	require.NoError(t, shell.GetBackgroundShellManager().Kill(t.Context(), meta.ShellID))
	<-h.stopped
}
