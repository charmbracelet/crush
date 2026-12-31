package server

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/stretchr/testify/require"
)

// TestWorkspaceCommands checks the user's and the project's custom commands
// are read from the server's disk and sent with the arguments they take.
//
// Cannot run in parallel: it points XDG_CONFIG_HOME at the user's commands.
func TestWorkspaceCommands(t *testing.T) {
	configHome := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", configHome)
	h := newE2EHarness(t)
	dataDir := filepath.Join(h.workspace.Path, ".crush")
	h.workspace.Cfg = config.NewTestStoreAt(h.workspace.Path, &config.Config{
		Options: &config.Options{DataDirectory: dataDir},
	})

	get := func(workspaceID string) (int, string) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet,
			h.httpSrv.URL+"/v1/workspaces/"+workspaceID+"/commands", nil)
		require.NoError(t, err)
		resp, err := h.httpSrv.Client().Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		return resp.StatusCode, string(body)
	}

	status, body := get(h.workspace.ID)
	require.Equal(t, http.StatusOK, status, body)
	require.JSONEq(t, `[]`, body, "no commands is an empty list, not null")

	for path, content := range map[string]string{
		filepath.Join(configHome, "crush", "commands", "review.md"): "Review the last commit.",
		filepath.Join(dataDir, "commands", "git", "fix.md"):         "Fix $ISSUE in $FILE_2, then close $ISSUE.",
		filepath.Join(dataDir, "commands", "notes.txt"):             "Not a command.",
	} {
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
	}
	status, body = get(h.workspace.ID)
	require.Equal(t, http.StatusOK, status, body)
	require.JSONEq(t, `[
		{"id": "user:review", "content": "Review the last commit."},
		{
			"id": "project:git:fix",
			"content": "Fix $ISSUE in $FILE_2, then close $ISSUE.",
			"arguments": [
				{"id": "ISSUE", "title": "ISSUE", "required": true},
				{"id": "FILE_2", "title": "FILE_2", "required": true}
			]
		}
	]`, body)

	status, body = get("missing")
	require.Equal(t, http.StatusNotFound, status)
	require.JSONEq(t, `{"message": "workspace not found"}`, body)
}
