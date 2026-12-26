package server

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/stretchr/testify/require"
)

// newFilesHarness hosts a workspace whose project has the given files.
func newFilesHarness(t *testing.T, completions config.Completions, files map[string]string) *e2eHarness {
	t.Helper()
	h := newE2EHarness(t)
	for name, content := range files {
		path := filepath.Join(h.workspace.Path, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
	}
	h.workspace.Cfg = config.NewTestStoreAt(h.workspace.Path, &config.Config{
		Options: &config.Options{TUI: &config.TUIOptions{Completions: completions}},
	})
	return h
}

// getFiles requests a workspace's files and returns the status and body.
func (h *e2eHarness) getFiles(t *testing.T, workspaceID, params string) (int, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet,
		h.httpSrv.URL+"/v1/workspaces/"+workspaceID+"/files"+params, nil)
	require.NoError(t, err)
	resp, err := h.httpSrv.Client().Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, strings.TrimSpace(string(body))
}

func TestWorkspaceFiles(t *testing.T) {
	t.Parallel()
	h := newFilesHarness(t, config.Completions{}, map[string]string{
		".gitignore":           "secret.txt\n",
		"README.md":            "",
		"cmd/main_test.go":     "",
		"internal/Domain.go":   "",
		"internal/main/doc.go": "",
		"main.go":              "",
		"notes/secret.txt":     "",
	})

	for name, tc := range map[string]struct{ params, want string }{
		"all in order, folders marked, ignored ones left out": {
			"", `[".gitignore","README.md","cmd/","cmd/main_test.go","internal/","internal/Domain.go","internal/main/","internal/main/doc.go","main.go","notes/"]`,
		},
		"the best match of a query first": {
			"?query=main", `["main.go","internal/main/","cmd/main_test.go","internal/main/doc.go","internal/Domain.go"]`,
		},
		"at most limit":                 {"?limit=2", `[".gitignore","README.md"]`},
		"the best matches within limit": {"?query=MAIN&limit=2", `["main.go","internal/main/"]`},
		"an empty list for no match":    {"?query=nothing-like-this", `[]`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			status, body := h.getFiles(t, h.workspace.ID, tc.params)
			require.Equal(t, http.StatusOK, status, body)
			require.JSONEq(t, tc.want, body)
		})
	}

	for _, limit := range []string{"0", "-1", "many"} {
		status, body := h.getFiles(t, h.workspace.ID, "?limit="+limit)
		require.Equal(t, http.StatusBadRequest, status, "limit=%s: %s", limit, body)
		require.JSONEq(t, `{"message":"limit must be a positive integer"}`, body)
	}

	status, body := h.getFiles(t, "missing", "")
	require.Equal(t, http.StatusNotFound, status)
	require.JSONEq(t, `{"message":"workspace not found"}`, body)
}

// TestWorkspaceFilesDefaultLimit checks that a request without a limit is
// bounded, and that a larger limit lifts the bound.
func TestWorkspaceFilesDefaultLimit(t *testing.T) {
	t.Parallel()
	files := make(map[string]string)
	for i := range defaultFilesLimit + 1 {
		files[fmt.Sprintf("%03d.txt", i)] = ""
	}
	h := newFilesHarness(t, config.Completions{}, files)

	_, body := h.getFiles(t, h.workspace.ID, "")
	require.Equal(t, defaultFilesLimit, strings.Count(body, ".txt"))
	_, body = h.getFiles(t, h.workspace.ID, "?limit=1000")
	require.Equal(t, len(files), strings.Count(body, ".txt"))
}

// TestWorkspaceFilesHonorsCompletionOptions checks the user's limits on file
// completions apply over the API too.
func TestWorkspaceFilesHonorsCompletionOptions(t *testing.T) {
	t.Parallel()
	h := newFilesHarness(t, config.Completions{MaxDepth: new(1)}, map[string]string{"a/b.go": "", "c.go": ""})

	_, body := h.getFiles(t, h.workspace.ID, "")
	require.JSONEq(t, `["a/","c.go"]`, body)
}
