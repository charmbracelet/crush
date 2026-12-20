package tools

import (
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"charm.land/fantasy/v2"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/env"
	"github.com/charmbracelet/crush/internal/lsp"
	"github.com/charmbracelet/crush/internal/lsp/lsptest"
	"github.com/charmbracelet/crush/internal/permission/testutil"
	"github.com/charmbracelet/x/powernap/pkg/lsp/protocol"
	"github.com/stretchr/testify/require"
)

// An edit that breaks the file must still come back with the error the
// server reports for it, and without sitting out the second a server that
// never republishes gets.
func TestEditReportsDiagnosticsItCausesPromptly(t *testing.T) {
	t.Parallel()

	underASecond(t, "ok\n", func(mgr *lsp.Manager, root, path string) {
		out := runEdit(t, mgr, root, path, "ok", lsptest.Broken)
		require.Contains(t, out, "<file_diagnostics>")
		require.Contains(t, out, lsptest.BrokenMessage)
	})
}

// Viewing changes nothing, so view must not wait on a server for fresh
// diagnostics. It reports those already known, and what the server
// publishes for the file once it is open shows up on the next view.
func TestViewDoesNotWaitForDiagnostics(t *testing.T) {
	t.Parallel()

	// The server never publishes this file, so a wait for it would last a
	// second at least.
	underASecond(t, lsptest.Stuck+"\n", func(mgr *lsp.Manager, root, path string) {
		viewFile(t, mgr, root, path)
	})

	root := t.TempDir()
	path := filepath.Join(root, "main.fake")
	require.NoError(t, os.WriteFile(path, []byte("ok\n"), 0o644))
	permissions := testutil.NewRecordingPermissionService(true)
	tool := NewViewTool(fakeLSPManager(t, root), permissions, mockFileTracker{}, nil, root, 0)
	ctx := context.WithValue(t.Context(), SessionIDContextKey, "session")

	resp := runViewTool(t, tool, ctx, ViewParams{FilePath: path})
	require.False(t, resp.IsError, resp.Content)
	require.Contains(t, resp.Content, "ok")

	// The fake server publishes "fake" for every file it opens.
	require.Eventually(t, func() bool {
		content := runViewTool(t, tool, ctx, ViewParams{FilePath: path}).Content
		return strings.Contains(content, "<file_diagnostics>") && strings.Contains(content, "fake")
	}, 5*time.Second, 20*time.Millisecond)
}

// underASecond checks that call does not sit out the second a silent server
// gets. A busy machine can slow down any run of call, but one that waits is
// never faster than the wait, so a single quick run is proof. Each run gets a
// new server and a new file holding text.
func underASecond(t *testing.T, text string, call func(mgr *lsp.Manager, root, path string)) {
	t.Helper()
	var took []time.Duration
	for range 10 {
		root := t.TempDir()
		path := filepath.Join(root, "main.fake")
		require.NoError(t, os.WriteFile(path, []byte(text), 0o644))
		mgr := fakeLSPManager(t, root)

		start := time.Now()
		call(mgr, root, path)
		elapsed := time.Since(start)
		if elapsed < time.Second {
			return
		}
		took = append(took, elapsed)
	}
	require.Fail(t, "every run took a second or more", "%v", took)
}

// runEdit runs the edit tool on path and returns its output.
func runEdit(t *testing.T, mgr *lsp.Manager, root, path, oldString, newString string) string {
	t.Helper()
	edit := NewEditTool(mgr, &testutil.MockPermissionService{}, &mockHistoryService{}, mockFileTrackerService{}, root)
	input, err := json.Marshal(EditParams{FilePath: path, OldString: oldString, NewString: newString})
	require.NoError(t, err)
	ctx := context.WithValue(t.Context(), SessionIDContextKey, "session")
	resp := asTestResponse(edit.Run(ctx, fantasy.ToolCall{ID: "call", Name: EditToolName, Input: jsontext.Value(input)}))
	require.False(t, resp.IsError, resp.Content)
	return resp.Content
}

// viewFile runs the view tool on path, which opens it in the background.
func viewFile(t *testing.T, mgr *lsp.Manager, root, path string) {
	t.Helper()
	view := NewViewTool(mgr, testutil.NewRecordingPermissionService(true), mockFileTracker{}, nil, root, 0)
	ctx := context.WithValue(t.Context(), SessionIDContextKey, "session")
	require.False(t, runViewTool(t, view, ctx, ViewParams{FilePath: path}).IsError)
}

// A server still loading when the first edit lands publishes nothing for
// seconds. The edit must wait for it, not give up after a second and pass
// the file off as clean.
func TestEditRightAfterViewWaitsForSlowServer(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	path := filepath.Join(root, "main.fake")
	require.NoError(t, os.WriteFile(path, []byte(lsptest.Slow+" ok\n"), 0o644))
	mgr := fakeLSPManager(t, root)

	viewFile(t, mgr, root, path)
	out := runEdit(t, mgr, root, path, "ok", lsptest.Broken)
	require.Contains(t, out, lsptest.BrokenMessage)
	require.NotContains(t, out, "<diagnostics_pending>")
}

// A server that publishes nothing by the timeout leaves the edit without
// diagnostics, and the output says so rather than looking clean.
func TestEditSaysDiagnosticsArePending(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	path := filepath.Join(root, "main.fake")
	require.NoError(t, os.WriteFile(path, []byte(lsptest.Stuck+" ok\n"), 0o644))

	out := runEdit(t, fakeLSPManager(t, root), root, path, "ok", lsptest.Broken)
	require.NotContains(t, out, "<file_diagnostics>")
	require.Contains(t, out, "<diagnostics_pending>")
	require.Contains(t, out, "fake did not publish diagnostics")
}

// The files an edit breaks, such as callers of a function whose signature
// changed, are published after the edited file. The edit reports them.
func TestEditReportsErrorsItCausesInOtherFiles(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	path := filepath.Join(root, "main.fake")
	require.NoError(t, os.WriteFile(path, []byte("ok\n"), 0o644))
	mgr := fakeLSPManager(t, root)

	out := runEdit(t, mgr, root, path, "ok", lsptest.Ripple)
	require.Contains(t, out, "<project_diagnostics>")
	require.Contains(t, out, lsptest.RippleFile)
	require.Contains(t, out, lsptest.RippleMessage)
}

// newGoplsManager starts gopls on root and returns a manager holding it.
func newGoplsManager(t *testing.T, root string) *lsp.Manager {
	t.Helper()
	if testing.Short() {
		t.Skip("starts gopls")
	}
	if _, err := exec.LookPath("gopls"); err != nil {
		t.Skip("gopls is not available")
	}
	resolver := config.NewShellVariableResolver(env.New())
	client, err := lsp.New("gopls", config.LSPConfig{Command: "gopls", FileTypes: []string{"go"}}, func() config.VariableResolver { return resolver }, os.Environ, root, false)
	require.NoError(t, err)
	t.Cleanup(client.Shutdown)
	initCtx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	_, err = client.Initialize(initCtx, root)
	require.NoError(t, err)
	require.NoError(t, client.WaitForServerReady(initCtx))
	mgr := lsp.NewManager(config.NewTestStore(&config.Config{Providers: csync.NewMap[string, config.ProviderConfig]()}))
	mgr.Clients().Set("gopls", client)
	return mgr
}

// writeGoModule writes go.mod and the given files under root.
func writeGoModule(t *testing.T, root string, files map[string]string) {
	t.Helper()
	files["go.mod"] = "module example.com/r\n\ngo 1.24\n"
	for name, content := range files {
		require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(root, name)), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(root, name), []byte(content), 0o644))
	}
}

// The same loop against a real gopls: an edit that breaks the build right
// after the first view, while gopls is still loading, comes back with the
// compiler error.
func TestEditReportsGoplsCompileError(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	path := filepath.Join(root, "a.go")
	writeGoModule(t, root, map[string]string{"a.go": "package r\n\nfunc A() int { return 1 }\n"})
	mgr := newGoplsManager(t, root)

	viewFile(t, mgr, root, path)
	out := runEdit(t, mgr, root, path, "return 1", "return undefinedThing")
	require.Contains(t, out, "<file_diagnostics>")
	require.Contains(t, out, "undefined: undefinedThing")
}

// Changing an exported function's signature breaks its callers, which
// gopls reports for their files, not the edited one. The edit reports
// them.
func TestEditReportsGoplsCallerError(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	path := filepath.Join(root, "a.go")
	writeGoModule(t, root, map[string]string{
		"a.go": "package r\n\nfunc A() int { return 1 }\n",
		"b.go": "package r\n\nfunc B() int { return A() + 1 }\n",
	})
	mgr := newGoplsManager(t, root)

	viewFile(t, mgr, root, path)
	out := runEdit(t, mgr, root, path, "func A() int { return 1 }", "func A(x int) int { return x }")
	require.Contains(t, out, "<project_diagnostics>")
	require.Contains(t, out, filepath.Join(root, "b.go"))
	require.Contains(t, out, "not enough arguments in call to A")
}

// A server that has published other files but never publishes this one
// costs each edit a second, not the whole timeout, and the edit is not
// reported pending.
func TestEditOfFileServerNeverPublishesIsPrompt(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	other := filepath.Join(root, "other.fake")
	require.NoError(t, os.WriteFile(other, []byte("ok\n"), 0o644))
	path := filepath.Join(root, "main.fake")
	require.NoError(t, os.WriteFile(path, []byte(lsptest.Stuck+" a\n"), 0o644))
	mgr := fakeLSPManager(t, root)
	client, ok := mgr.Clients().Get("fake")
	require.True(t, ok)
	require.NoError(t, client.OpenFile(t.Context(), other))
	require.Eventually(t, func() bool {
		return len(client.GetFileDiagnostics(protocol.URIFromPath(other))) > 0
	}, 5*time.Second, 10*time.Millisecond)

	for _, edit := range [][2]string{{"a", "b"}, {"b", "c"}} {
		start := time.Now()
		out := runEdit(t, mgr, root, path, edit[0], edit[1])
		require.Less(t, time.Since(start), lspDiagnosticsTimeout)
		require.NotContains(t, out, "<diagnostics_pending>")
	}
}

// A server that can be asked for diagnostics may never publish any, so an
// edit does not wait the whole timeout on it.
func TestEditWithPullServerIsPrompt(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	path := filepath.Join(root, "main.fake")
	require.NoError(t, os.WriteFile(path, []byte("ok\n"), 0o644))
	cfg := lsptest.Config(t, "fake")
	cfg.Env[lsptest.PullEnv] = "1"
	mgr := fakeLSPManagerFor(t, root, cfg)

	start := time.Now()
	out := runEdit(t, mgr, root, path, "ok", "ko")
	require.Less(t, time.Since(start), lspDiagnosticsTimeout)
	require.NotContains(t, out, "<diagnostics_pending>")
}

// lsp_diagnostics on a file a cold server has not published may say so,
// but must not send the model back to lsp_diagnostics, which would only
// wait out the same server again.
func TestDiagnosticsToolDoesNotLoop(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	path := filepath.Join(root, "main.fake")
	require.NoError(t, os.WriteFile(path, []byte(lsptest.Stuck+"\n"), 0o644))
	tool := NewDiagnosticsTool(fakeLSPManager(t, root))
	input, err := json.Marshal(DiagnosticsParams{FilePath: path})
	require.NoError(t, err)
	resp := asTestResponse(tool.Run(t.Context(), fantasy.ToolCall{ID: "call", Name: DiagnosticsToolName, Input: jsontext.Value(input)}))
	require.Contains(t, resp.Content, "<diagnostics_pending>")
	require.NotContains(t, resp.Content, DiagnosticsToolName)
}
