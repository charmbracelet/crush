package tools

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/fsext"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/permission/testutil"
	"github.com/stretchr/testify/require"
)

// swappingPermissionService approves the request after running swap, so a test
// can change the filesystem between asking for permission and writing.
type swappingPermissionService struct {
	*testutil.MockPermissionService
	swap func()
}

func (s *swappingPermissionService) Request(ctx context.Context, req permission.CreatePermissionRequest) (bool, error) {
	if s.swap != nil {
		s.swap()
	}
	return s.MockPermissionService.Request(ctx, req)
}

func writeToolForTest(workingDir string, perms permission.Service) fantasy.AgentTool {
	return NewWriteTool(nil, perms, &mockHistoryService{}, mockFileTrackerService{}, workingDir)
}

// TestWriteToolRefusesWriteAfterPathSwappedForSymlink covers the TOCTOU window
// between the permission prompt and the write: the directory is replaced by a
// symlink to outside the working directory, so the write must be refused
// instead of landing outside.
func TestWriteToolRefusesWriteAfterPathSwappedForSymlink(t *testing.T) {
	t.Parallel()

	workingDir := t.TempDir()
	outside := t.TempDir()
	canary := filepath.Join(workingDir, "canary")
	require.NoError(t, os.Mkdir(canary, 0o755))

	perms := &swappingPermissionService{
		MockPermissionService: &testutil.MockPermissionService{},
		swap: func() {
			require.NoError(t, os.RemoveAll(canary))
			require.NoError(t, os.Symlink(outside, canary))
		},
	}

	ctx := context.WithValue(t.Context(), SessionIDContextKey, "test-session")
	tool := writeToolForTest(workingDir, perms)

	input, err := json.Marshal(WriteParams{FilePath: "canary/a.txt", Content: "hello"})
	require.NoError(t, err)

	resp, err := tool.Run(ctx, fantasy.ToolCall{ID: "test-call", Name: WriteToolName, Input: string(input)})
	require.NoError(t, err)
	require.True(t, resp.IsError, "the write must be refused after the path was swapped")
	require.Contains(t, resp.Content, "refusing to write")

	_, err = os.Stat(filepath.Join(outside, "a.txt"))
	require.ErrorIs(t, err, fs.ErrNotExist, "nothing may be written outside the working directory")
}

// TestWriteToolAllowsWriteThroughSymlinkInsideWorkingDir makes sure the check
// does not reject writes that stay inside the working directory.
func TestWriteToolAllowsWriteThroughSymlinkInsideWorkingDir(t *testing.T) {
	t.Parallel()

	workingDir := t.TempDir()
	target := filepath.Join(workingDir, "real.txt")
	require.NoError(t, os.WriteFile(target, []byte("old"), 0o644))
	require.NoError(t, os.Symlink(target, filepath.Join(workingDir, "link.txt")))

	ctx := context.WithValue(t.Context(), SessionIDContextKey, "test-session")
	tool := writeToolForTest(workingDir, &testutil.MockPermissionService{})

	input, err := json.Marshal(WriteParams{FilePath: "link.txt", Content: "new"})
	require.NoError(t, err)

	resp, err := tool.Run(ctx, fantasy.ToolCall{ID: "test-call", Name: WriteToolName, Input: string(input)})
	require.NoError(t, err)
	require.False(t, resp.IsError, "writing through a symlink inside the working directory is allowed")

	b, err := os.ReadFile(target)
	require.NoError(t, err)
	require.Equal(t, "new", string(b))
}

// swappingEditPermissions approves the edit after running swap, so the test can
// change the filesystem between the permission prompt and the write.
type swappingEditPermissions struct {
	*mockPermissionService
	swap func()
}

func (s *swappingEditPermissions) Request(ctx context.Context, req permission.CreatePermissionRequest) (bool, error) {
	if s.swap != nil {
		s.swap()
	}
	return s.mockPermissionService.Request(ctx, req)
}

// TestEditToolRefusesWriteAfterPathSwappedForSymlink is the edit counterpart of
// the write test: the edit tool reads the file, asks for permission, and only
// then writes, so a directory swapped for a symlink in between must be caught.
func TestEditToolRefusesWriteAfterPathSwappedForSymlink(t *testing.T) {
	t.Parallel()

	workingDir := t.TempDir()
	outside := t.TempDir()
	canary := filepath.Join(workingDir, "canary")
	require.NoError(t, os.Mkdir(canary, 0o755))
	filePath := filepath.Join(canary, "a.txt")
	require.NoError(t, os.WriteFile(filePath, []byte("alpha\n"), 0o644))

	perms := &swappingEditPermissions{
		mockPermissionService: &mockPermissionService{},
		swap: func() {
			require.NoError(t, os.RemoveAll(canary))
			require.NoError(t, os.Symlink(outside, canary))
		},
	}

	edit := editContext{
		ctx:         context.WithValue(t.Context(), SessionIDContextKey, "session"),
		permissions: perms,
		files:       &mockHistoryService{},
		filetracker: &mockEditFileTracker{lastRead: time.Now().Add(time.Second)},
		workingDir:  workingDir,
		root:        fsext.NewRoot(workingDir),
	}

	resp, err := editFile(edit, filePath, []MultiEditOperation{{OldString: "alpha", NewString: "beta"}}, fantasy.ToolCall{ID: "call"})
	require.NoError(t, err)
	require.True(t, resp.IsError, "the edit must be refused after the path was swapped")
	require.Contains(t, resp.Content, "refusing to write")

	_, err = os.Stat(filepath.Join(outside, "a.txt"))
	require.ErrorIs(t, err, fs.ErrNotExist, "nothing may be written outside the working directory")
}
