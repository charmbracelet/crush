package tools

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/fsext"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/permission/testutil"
	"github.com/stretchr/testify/require"
)

// savingPermissionService approves every request, saving content to path
// first as a user's editor might while the prompt is open.
type savingPermissionService struct {
	testutil.MockPermissionService
	path, content string
}

func (s *savingPermissionService) Request(context.Context, permission.CreatePermissionRequest) (bool, error) {
	return true, os.WriteFile(s.path, []byte(s.content), 0o644)
}

func TestWritesRefuseFileChangedWhilePrompting(t *testing.T) {
	t.Parallel()

	for name, tt := range map[string]struct {
		existing string
		run      func(t *testing.T, perms permission.Service, dir string) fantasy.ToolResponse
	}{
		"edit": {"one\n", func(t *testing.T, perms permission.Service, dir string) fantasy.ToolResponse {
			tool := NewEditTool(nil, perms, &mockHistoryService{}, mockFileTrackerService{}, dir)
			return runToolForTest(t, tool, EditToolName, EditParams{FilePath: "f.txt", OldString: "one", NewString: "two"})
		}},
		"edit creates": {"", func(t *testing.T, perms permission.Service, dir string) fantasy.ToolResponse {
			tool := NewEditTool(nil, perms, &mockHistoryService{}, mockFileTrackerService{}, dir)
			return runToolForTest(t, tool, EditToolName, EditParams{FilePath: "f.txt", NewString: "two"})
		}},
		"write": {"one\n", func(t *testing.T, perms permission.Service, dir string) fantasy.ToolResponse {
			tool := NewWriteTool(nil, perms, &mockHistoryService{}, mockFileTrackerService{}, dir)
			return runToolForTest(t, tool, WriteToolName, WriteParams{FilePath: "f.txt", Content: "two"})
		}},
		"write creates": {"", func(t *testing.T, perms permission.Service, dir string) fantasy.ToolResponse {
			tool := NewWriteTool(nil, perms, &mockHistoryService{}, mockFileTrackerService{}, dir)
			return runToolForTest(t, tool, WriteToolName, WriteParams{FilePath: "f.txt", Content: "two"})
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dir, _ := containmentDirs(t)
			path := filepath.Join(dir, "f.txt")
			if tt.existing != "" {
				require.NoError(t, os.WriteFile(path, []byte(tt.existing), 0o644))
			}
			resp := tt.run(t, &savingPermissionService{path: path, content: "USER WORK\n"}, dir)
			require.True(t, resp.IsError, resp.Content)
			require.Contains(t, resp.Content, "changed while waiting for permission")

			data, err := os.ReadFile(path)
			require.NoError(t, err)
			require.Equal(t, "USER WORK\n", string(data))
		})
	}
}

func TestWriteSessionGrantCoversOnlyTheApprovedOutsideFile(t *testing.T) {
	t.Parallel()

	workingDir, outside := sessionGrantDirs(t)
	svc := permission.NewPermissionService(workingDir, nil, nil)
	tracker := mockFileTrackerService{}
	write := NewWriteTool(nil, svc, &mockHistoryService{}, tracker, workingDir)
	edit := NewEditTool(nil, svc, &mockHistoryService{}, tracker, workingDir)

	for name, run := range map[string]func(file, from, to string, grant bool) (bool, fantasy.ToolResponse){
		"write": func(file, _, to string, grant bool) (bool, fantasy.ToolResponse) {
			return runWithPrompt(t, svc, write, WriteToolName, WriteParams{FilePath: "link-" + file, Content: to}, grant)
		},
		"edit": func(file, from, to string, grant bool) (bool, fantasy.ToolResponse) {
			return runWithPrompt(t, svc, edit, EditToolName, EditParams{FilePath: "link-" + file, OldString: from, NewString: to}, grant)
		},
	} {
		require.NoError(t, os.WriteFile(filepath.Join(outside, "a.txt"), []byte("one"), 0o644))

		prompted, resp := run("a.txt", "one", "two", true)
		require.True(t, prompted, name)
		require.False(t, resp.IsError, resp.Content)

		prompted, resp = run("a.txt", "two", "three", false)
		require.False(t, prompted, "%s: approved file prompted again", name)
		require.False(t, resp.IsError, resp.Content)

		prompted, _ = run("b.txt", "BBB", "PWNED", false)
		require.True(t, prompted, "%s: grant on a.txt covered b.txt", name)
		data, err := os.ReadFile(filepath.Join(outside, "b.txt"))
		require.NoError(t, err)
		require.Equal(t, "BBB\n", string(data))
	}
}

func TestWriteTargetGrant(t *testing.T) {
	t.Parallel()

	dir, outside := containmentDirs(t)
	// The project itself may live below a .git directory, as worktrees do.
	project := filepath.Join(dir, ".git", "worktree")
	require.NoError(t, os.MkdirAll(project, 0o755))
	root := fsext.NewRoot(project)

	for path, want := range map[string][2]string{
		filepath.Join(project, "a.go"):           {project, ""},
		filepath.Join(project, ".gitignore"):     {project, ""},
		filepath.Join(project, ".git", "config"): {filepath.Join(project, ".git"), filepath.Join(project, ".git", "config")},
		filepath.Join(project, ".GIT", "config"): {filepath.Join(project, ".GIT"), filepath.Join(project, ".GIT", "config")},
		filepath.Join(outside, "a.txt"):          {outside, filepath.Join(outside, "a.txt")},
	} {
		target := newWriteTarget(t.Context(), root, path)
		require.Equal(t, path, target.shown)
		require.Equal(t, want, [2]string{target.grantPath, target.grantKey}, path)
	}
}

// Allowing a write in a directory the session was given covers that directory.
func TestWriteTargetGrantInSessionRoot(t *testing.T) {
	t.Parallel()

	dir, outside := containmentDirs(t)
	ctx := WithRoots(t.Context(), []string{outside})
	target := newWriteTarget(ctx, fsext.NewRoot(dir), filepath.Join(outside, "a.txt"))
	require.Equal(t, [2]string{outside, ""}, [2]string{target.grantPath, target.grantKey})
	hook := filepath.Join(outside, ".git", "hooks", "pre-commit")
	require.Equal(t, hook, newWriteTarget(ctx, fsext.NewRoot(dir), hook).grantKey)
}

func TestWriteTargetRefusesSwappedSymlink(t *testing.T) {
	t.Parallel()

	dir, outside := containmentDirs(t)
	path := filepath.Join(dir, "f.txt")
	target := newWriteTarget(t.Context(), fsext.NewRoot(dir), path)
	victim := filepath.Join(outside, "victim.txt")
	require.NoError(t, os.Symlink(victim, path))

	require.Error(t, target.replace(t.Context(), "", "PWNED"))
	require.NoFileExists(t, victim)

	// An editor writes by path, so it would follow the link.
	h := &fakeHost{files: map[string]string{path: ""}}
	require.Error(t, target.replace(WithHost(t.Context(), h), "", "PWNED"))
	require.Empty(t, h.files[path])
}
