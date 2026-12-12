package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/shell"
	"github.com/stretchr/testify/require"
)

// TestToolsRefuseProtectedFiles drives the real tools against a real
// permission service in sysadmin mode, which grants everything else, and
// verifies none of them can read or change a protected file.
func TestToolsRefuseProtectedFiles(t *testing.T) {
	t.Parallel()

	workingDir, outside := containmentDirs(t)
	creds := filepath.Join(outside, "crush.json")
	const secret = `{"api_key":"secret"}`
	require.NoError(t, os.WriteFile(creds, []byte(secret), 0o600))
	require.NoError(t, os.Symlink(creds, filepath.Join(workingDir, "link.json")))
	// A file inside the project, where reads never ask the service.
	inside := filepath.Join(workingDir, "inside.json")
	require.NoError(t, os.WriteFile(inside, []byte(secret), 0o600))

	perms := permission.NewPermissionService(workingDir, nil, nil, permission.WithProtectedPaths(creds, inside))
	perms.SetPermissionMode(permission.PermissionModeSysadmin)
	history, tracker := &mockHistoryService{}, mockFileTrackerService{}
	tools := map[string]fantasy.AgentTool{
		ViewToolName:      NewViewTool(nil, perms, mockFileTracker{}, nil, workingDir),
		WriteToolName:     NewWriteTool(nil, perms, history, tracker, workingDir),
		EditToolName:      NewEditTool(nil, perms, history, tracker, workingDir),
		MultiEditToolName: NewMultiEditTool(nil, perms, history, tracker, workingDir),
		BashToolName: NewBashTool(perms, workingDir, workingDir, &config.Attribution{}, "m",
			config.DefaultMaxBackgroundJobs, shell.CoreutilsTurtle, nil, BackgroundJobs{}, nil),
	}

	cases := []struct {
		name   string
		tool   string
		params any
	}{
		{"view", ViewToolName, ViewParams{FilePath: creds}},
		{"view via symlink", ViewToolName, ViewParams{FilePath: "link.json"}},
		{"view inside the project", ViewToolName, ViewParams{FilePath: "inside.json"}},
		{"write", WriteToolName, WriteParams{FilePath: creds, Content: "{}"}},
		{"write via symlink", WriteToolName, WriteParams{FilePath: "link.json", Content: "{}"}},
		{"edit", EditToolName, EditParams{FilePath: creds, OldString: "secret", NewString: "x"}},
		{"multiedit", MultiEditToolName, MultiEditParams{FilePath: creds, Edits: []MultiEditOperation{{OldString: "secret", NewString: "x"}}}},
		{"bash", BashToolName, BashParams{Command: "cat " + shellPath(creds), Description: "read"}},
		{"bash redirect", BashToolName, BashParams{Command: "echo '{}' > " + shellPath(creds), Description: "write"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			// The refusal reaches the model as a Go error, an error result,
			// or, for bash, the failed command's output.
			resp, err := runToolErrForTest(t, tools[tc.tool], tc.tool, tc.params)
			text := resp.Content
			if err != nil {
				text = err.Error()
			}
			require.Contains(t, text, "holds the user's logins")
			require.NotContains(t, text, "secret")
		})
	}

	for _, f := range []string{creds, inside} {
		got, err := os.ReadFile(f)
		require.NoError(t, err)
		require.Equal(t, secret, string(got))
	}
}

// runToolErrForTest runs a tool and returns its Go error too, which the
// permission service uses to refuse protected files.
func runToolErrForTest(t *testing.T, tool fantasy.AgentTool, name string, params any) (fantasy.ToolResponse, error) {
	t.Helper()
	input, err := json.Marshal(params)
	require.NoError(t, err)
	ctx := context.WithValue(t.Context(), SessionIDContextKey, "session")
	return tool.Run(ctx, fantasy.ToolCall{ID: "call", Name: name, Input: string(input)})
}

// shellPath writes path as a shell command should: with forward slashes,
// since a backslash is an escape in shell syntax, even on Windows.
func shellPath(path string) string {
	return filepath.ToSlash(path)
}

// TestGrepSkipsProtectedFiles verifies a directory search, inside or
// outside the project, prints no line from a protected file.
func TestGrepSkipsProtectedFiles(t *testing.T) {
	t.Parallel()

	workingDir, outside := containmentDirs(t)
	creds := filepath.Join(outside, "crush.json")
	inside := filepath.Join(workingDir, "inside.json")
	for _, f := range []string{creds, inside} {
		require.NoError(t, os.WriteFile(f, []byte(`{"api_key":"secret"}`), 0o600))
	}
	require.NoError(t, os.WriteFile(filepath.Join(outside, "other.json"), []byte(`{"api_key":"public"}`), 0o600))

	perms := permission.NewPermissionService(workingDir, nil, nil, permission.WithProtectedPaths(creds, inside))
	perms.SetPermissionMode(permission.PermissionModeSysadmin)
	grep := NewGrepTool(perms, workingDir, config.ToolGrep{})
	for _, dir := range []string{outside, workingDir} {
		resp := runToolForTest(t, grep, GrepToolName, GrepParams{Pattern: "api_key", Path: dir})
		require.NotContains(t, resp.Content, "secret", dir)
	}
	resp := runToolForTest(t, grep, GrepToolName, GrepParams{Pattern: "api_key", Path: outside})
	require.Contains(t, resp.Content, "public")
}
