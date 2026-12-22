package tools

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/charmbracelet/crush/internal/config"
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

func (h *fakeHost) WriteTextFile(context.Context, string, string) error { return nil }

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

func TestBashOnHostMovesToTheBackground(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	perms := &recordingPermissionService{Broker: pubsub.NewBroker[permission.PermissionRequest](), allow: true}
	hostEnv := func() []string { return []string{"FROM_CONFIG=yes", "EDITOR=vim"} }
	tool := NewBashTool(perms, dir, dir, &config.Attribution{TrailerStyle: config.TrailerStyleNone}, "test-model",
		config.DefaultMaxBackgroundJobs, shell.CoreutilsTurtle, nil, BackgroundJobs{}, nil, os.Environ, hostEnv, false)
	h := &fakeHost{commands: make(chan CommandRequest, 1), stopped: make(chan struct{})}
	ctx := WithHost(context.WithValue(t.Context(), SessionIDContextKey, "host-session"), h)
	ctx = shell.WithEnv(ctx, "FROM_RUN=yes")

	resp := runBashTool(t, tool, ctx, BashParams{Description: "Serve", Command: "serve --port 1", AutoBackgroundAfter: 1})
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
