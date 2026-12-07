package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/backend"
	"github.com/charmbracelet/crush/internal/db"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// postJSON drives a JSON POST against the test server and decodes the
// response into out.
func (h *e2eHarness) postJSON(t *testing.T, path string, body, out any) {
	t.Helper()
	data, err := json.Marshal(body)
	require.NoError(t, err)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, h.httpSrv.URL+path, bytes.NewReader(data))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	resp, err := h.httpSrv.Client().Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.NoError(t, json.NewDecoder(resp.Body).Decode(out))
}

// TestSessionDirectoryEndpoints covers creating a session in a
// directory, moving it to another directory, and reading the branch of
// a per-session directory over HTTP. Two sessions in one workspace can
// therefore point at two worktrees.
//
// Cannot run in parallel: it isolates HOME/XDG_* via t.Setenv so
// config.Init does not read the host machine's real config.
func TestSessionDirectoryEndpoints(t *testing.T) {
	h := newRealCreateHarness(t)
	h.backend.SetCreateGrace(200 * time.Millisecond)
	h.backend.SetDetachGrace(200 * time.Millisecond)

	base := t.TempDir()
	runGit := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_CONFIG_GLOBAL="+os.DevNull,
			"GIT_CONFIG_SYSTEM="+os.DevNull,
		)
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "git %v: %s", args, out)
	}
	runGit(base, "init")
	runGit(base, "checkout", "-b", "main-branch")
	runGit(base, "-c", "user.email=test@example.com", "-c", "user.name=Test", "commit", "--allow-empty", "-m", "init")

	worktree := filepath.Join(t.TempDir(), "wt")
	runGit(base, "worktree", "add", "-b", "feature/wt", worktree)

	ws := h.postWorkspace(t, proto.Workspace{
		Path:     base,
		DataDir:  t.TempDir(),
		ClientID: uuid.New().String(),
	})

	bw, err := h.backend.GetWorkspace(ws.ID)
	require.NoError(t, err)
	baseDir := bw.Cfg.BaseWorkingDir()
	wsDataDir := bw.Cfg.Config().Options.DataDirectory
	released := make(chan struct{})
	backend.SetWorkspaceShutdownFnForTest(bw, func() {
		_ = db.Release(wsDataDir)
		close(released)
	})
	t.Cleanup(func() {
		select {
		case <-released:
		case <-time.After(10 * time.Second):
			t.Error("workspace was not released")
		}
	})

	// A new session defaults to the workspace base directory.
	var sess proto.Session
	h.postJSON(t, "/v1/workspaces/"+ws.ID+"/sessions", proto.Session{Title: "A"}, &sess)
	require.Equal(t, baseDir, sess.Directory)

	// Move the session to the linked worktree.
	var moved proto.Session
	h.postJSON(t, "/v1/workspaces/"+ws.ID+"/sessions/"+sess.ID+"/directory", proto.SessionDirectoryRequest{Directory: worktree}, &moved)
	require.Equal(t, worktree, moved.Directory)

	// The move is persisted and visible on a fresh read.
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, h.httpSrv.URL+"/v1/workspaces/"+ws.ID+"/sessions/"+sess.ID, nil)
	require.NoError(t, err)
	resp, err := h.httpSrv.Client().Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var got proto.Session
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&got))
	require.Equal(t, worktree, got.Directory)

	// The branch endpoint follows the requested directory, so two
	// sessions can display two branches.
	require.Equal(t, "feature/wt", getBranch(t, h, ws.ID, worktree))
	require.Equal(t, "main-branch", getBranch(t, h, ws.ID, ""))

	// Moving back to the base directory clears the explicit worktree.
	var reset proto.Session
	h.postJSON(t, "/v1/workspaces/"+ws.ID+"/sessions/"+sess.ID+"/directory", proto.SessionDirectoryRequest{}, &reset)
	require.Equal(t, baseDir, reset.Directory)
}

// getBranch queries the git branch endpoint for dir.
func getBranch(t *testing.T, h *e2eHarness, workspaceID, dir string) string {
	t.Helper()
	u := h.httpSrv.URL + "/v1/workspaces/" + workspaceID + "/git/branch"
	if dir != "" {
		u += "?dir=" + dir
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, u, nil)
	require.NoError(t, err)
	resp, err := h.httpSrv.Client().Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var out proto.GitBranchResponse
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&out))
	return out.Branch
}
