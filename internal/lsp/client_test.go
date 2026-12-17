package lsp

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/env"
	"github.com/charmbracelet/crush/internal/fsext"
	"github.com/charmbracelet/crush/internal/lsp/lsptest"
	"github.com/charmbracelet/x/powernap/pkg/lsp/protocol"
	"github.com/stretchr/testify/require"
)

func TestClient(t *testing.T) {
	// Create a simple config for testing
	cfg := config.LSPConfig{
		Command:   "$THE_CMD", // Use echo as a dummy command that won't fail
		Args:      []string{"hello"},
		FileTypes: []string{"go"},
		Env:       map[string]string{},
	}

	// Test creating a powernap client - this will likely fail with echo
	// but we can still test the basic structure
	client, err := New("test", cfg, staticResolver(map[string]string{"THE_CMD": "echo"}), os.Environ, ".", false)
	if err != nil {
		// Expected to fail with echo command, skip the rest
		t.Skipf("Powernap client creation failed as expected with dummy command: %v", err)
		return
	}

	// If we get here, test basic interface methods
	if client.GetName() != "test" {
		t.Errorf("Expected name 'test', got '%s'", client.GetName())
	}

	if !client.HandlesFile("test.go") {
		t.Error("Expected client to handle .go files")
	}

	if client.HandlesFile("test.py") {
		t.Error("Expected client to not handle .py files")
	}

	// Test server state
	client.SetServerState(StateReady)
	if client.GetServerState() != StateReady {
		t.Error("Expected server state to be StateReady")
	}

	// Clean up - expect this to fail with echo command
	if err := client.Close(t.Context()); err != nil {
		// Expected to fail with echo command
		t.Logf("Close failed as expected with dummy command: %v", err)
	}
}

// TestNew_ExpansionFailure_Args pins that a failing $(cmd) in LSP
// args surfaces as a load error prefixed "invalid lsp args:" and that
// no client is returned. Mirrors the MCP contract where expansion
// failure hard-stops transport creation rather than silently running
// with an empty or literal value.
func TestNew_ExpansionFailure_Args(t *testing.T) {
	t.Parallel()

	cfg := config.LSPConfig{
		Command: "echo",
		Args:    []string{"--root", "$(false)"},
	}
	client, err := New("test-args-fail", cfg, staticResolver(nil), os.Environ, ".", false)
	require.Error(t, err)
	require.Nil(t, client, "client must not start when args expansion fails")
	require.Contains(t, err.Error(), "invalid lsp args")
}

// TestNew_ExpansionFailure_Env pins the same contract for env values.
func TestNew_ExpansionFailure_Env(t *testing.T) {
	t.Parallel()

	cfg := config.LSPConfig{
		Command: "echo",
		Env:     map[string]string{"BAD": "$(false)"},
	}
	client, err := New("test-env-fail", cfg, staticResolver(nil), os.Environ, ".", false)
	require.Error(t, err)
	require.Nil(t, client, "client must not start when env expansion fails")
	require.Contains(t, err.Error(), "invalid lsp env")
}

func TestNilClient(t *testing.T) {
	t.Parallel()

	var c *Client

	require.False(t, c.HandlesFile("/some/file.go"))
	require.Equal(t, DiagnosticCounts{}, c.GetDiagnosticCounts())
	require.Nil(t, c.GetDiagnostics())
	require.Nil(t, c.OpenFileOnDemand(context.Background(), "/some/file.go"))
	require.Nil(t, c.NotifyChange(context.Background(), "/some/file.go"))
	c.WaitForDiagnostics(context.Background(), time.Second)
}

// newTestClient builds a stopped client. Tests that wait on it run under
// synctest, since real timers stall on CI.
func newTestClient() *Client {
	c := &Client{
		name:        "test",
		diagnostics: csync.NewVersionedMap[protocol.DocumentURI, []protocol.Diagnostic](),
		openFiles:   csync.NewMap[string, *OpenFileInfo](),
	}
	c.serverState.Store(StateStopped)
	return c
}

func TestWaitForDiagnostics_NoChange(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		c := newTestClient()
		start := time.Now()
		c.WaitForDiagnostics(t.Context(), 5*time.Second)
		elapsed := time.Since(start)

		// Should return early via firstChangeDeadline (1s), not the full timeout.
		require.Equal(t, time.Second, elapsed, "should return early when no diagnostics change")
	})
}

func TestWaitForDiagnostics_ImmediateChange(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		c := newTestClient()

		go func() {
			time.Sleep(100 * time.Millisecond)
			c.diagnostics.Set(protocol.DocumentURI("file:///test.go"), nil)
		}()

		start := time.Now()
		c.WaitForDiagnostics(t.Context(), 5*time.Second)
		elapsed := time.Since(start)

		// Should detect the change and then settle for 300ms.
		require.GreaterOrEqual(t, elapsed, 400*time.Millisecond, "should wait for settle duration")
		require.Less(t, elapsed, time.Second, "should return after settling, not full timeout")
	})
}

func TestWaitForDiagnostics_RepeatedChanges(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		c := newTestClient()

		// Simulate an LSP server that publishes diagnostics in bursts.
		go func() {
			for i := range 5 {
				time.Sleep(50 * time.Millisecond)
				c.diagnostics.Set(protocol.DocumentURI("file:///test.go"), []protocol.Diagnostic{
					{Message: fmt.Sprintf("diag-%d", i)},
				})
			}
		}()

		start := time.Now()
		c.WaitForDiagnostics(t.Context(), 5*time.Second)
		elapsed := time.Since(start)

		// Burst lasts 250ms, then a 300ms settle window.
		require.GreaterOrEqual(t, elapsed, 550*time.Millisecond, "should wait for all changes to settle")
		require.Less(t, elapsed, time.Second, "should return after settling, not full timeout")
	})
}

func TestWaitForDiagnostics_ContextCancellation(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		c := newTestClient()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		go func() {
			time.Sleep(200 * time.Millisecond)
			cancel()
		}()

		start := time.Now()
		c.WaitForDiagnostics(ctx, 5*time.Second)
		elapsed := time.Since(start)

		require.Equal(t, 200*time.Millisecond, elapsed, "should return as soon as the context is cancelled")
	})
}

func TestWaitForDiagnostics_NilClient(t *testing.T) {
	t.Parallel()

	var c *Client
	// Should not panic.
	c.WaitForDiagnostics(context.Background(), time.Second)
}

func TestHandleDiagnosticsTracksTotals(t *testing.T) {
	t.Parallel()

	c := newTestClient()
	var totals []int
	c.SetDiagnosticsCallback(func(_ string, count int) {
		totals = append(totals, count)
	})

	publish := func(uri string, severities ...protocol.DiagnosticSeverity) {
		diags := make([]protocol.Diagnostic, 0, len(severities))
		for _, sev := range severities {
			diags = append(diags, protocol.Diagnostic{Severity: sev})
		}
		params, err := json.Marshal(protocol.PublishDiagnosticsParams{
			URI:         protocol.DocumentURI(uri),
			Diagnostics: diags,
		})
		require.NoError(t, err)
		HandleDiagnostics(c, params)
	}

	publish("file:///a.go", protocol.SeverityError, protocol.SeverityWarning)
	publish("file:///b.go", protocol.SeverityError)
	require.Equal(t, DiagnosticCounts{Error: 2, Warning: 1}, c.GetDiagnosticCounts())
	require.Equal(t, 2, c.diagnostics.Len())

	// Clearing a file removes it from the cache.
	publish("file:///a.go")
	require.Equal(t, DiagnosticCounts{Error: 1}, c.GetDiagnosticCounts())
	require.Equal(t, 1, c.diagnostics.Len())
	require.Nil(t, c.GetFileDiagnostics("file:///a.go"))

	// Publishing again replaces rather than adds.
	publish("file:///a.go", protocol.SeverityHint)
	publish("file:///a.go", protocol.SeverityInformation)
	require.Equal(t, DiagnosticCounts{Error: 1, Information: 1}, c.GetDiagnosticCounts())
	require.Equal(t, 2, c.diagnostics.Len())

	c.clearDiagnostics()
	require.Equal(t, DiagnosticCounts{}, c.GetDiagnosticCounts())
	require.Zero(t, c.diagnostics.Len())

	require.Equal(t, []int{2, 3, 1, 2, 2, 0}, totals)
}

func TestEnsureFileOpenReportsAlreadyOpenFiles(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	c := newTestClient()
	c.root = fsext.NewRoot(dir)
	c.fileTypes = []string{"go"}

	path := filepath.Join(dir, "main.go")
	uri := string(protocol.URIFromPath(path))
	c.openFiles.Set(uri, &OpenFileInfo{Version: 1, URI: protocol.DocumentURI(uri)})

	opened, err := c.EnsureFileOpen(t.Context(), path)
	require.NoError(t, err)
	require.False(t, opened, "already open files are not opened again")

	opened, err = c.EnsureFileOpen(t.Context(), filepath.Join(dir, "main.rs"))
	require.NoError(t, err)
	require.False(t, opened, "unhandled files are not opened")
}

// newFakeServerClient starts and initializes a client backed by the fake
// LSP server in fakeserver_test.go, handling Go files in dir.
func newFakeServerClient(t *testing.T, dir string) *Client {
	t.Helper()
	return newFakeServerClientWith(t, dir, lsptest.Config(t, "go"), staticResolver(nil), os.Environ)
}

func newFakeServerClientWith(t *testing.T, dir string, cfg config.LSPConfig, resolver func() config.VariableResolver, environ func() []string) *Client {
	t.Helper()

	c, err := New("fake", cfg, resolver, environ, dir, false)
	require.NoError(t, err)
	t.Cleanup(c.Shutdown)

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	_, err = c.Initialize(ctx, dir)
	require.NoError(t, err)
	require.NoError(t, c.WaitForServerReady(ctx))
	return c
}

func TestEnsureFileOpenOpensNewFiles(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	path := filepath.Join(dir, "main.go")
	require.NoError(t, os.WriteFile(path, []byte("package main\n"), 0o644))
	c := newFakeServerClient(t, dir)

	opened, err := c.EnsureFileOpen(t.Context(), path)
	require.NoError(t, err)
	require.True(t, opened, "a file that is not open yet is opened")
	require.True(t, c.IsFileOpen(path))

	opened, err = c.EnsureFileOpen(t.Context(), path)
	require.NoError(t, err)
	require.False(t, opened, "the second call finds the file already open")
}

func TestRestartReopensFiles(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	path := filepath.Join(dir, "main.go")
	require.NoError(t, os.WriteFile(path, []byte("package main\n"), 0o644))
	uri := protocol.URIFromPath(path)
	c := newFakeServerClient(t, dir)

	require.NoError(t, c.OpenFile(t.Context(), path))
	require.Eventually(t, func() bool {
		return len(c.GetFileDiagnostics(uri)) == 1
	}, 5*time.Second, 10*time.Millisecond)

	require.NoError(t, c.Restart())

	// The file is open in the new server, which republishes its
	// diagnostics.
	require.True(t, c.IsFileOpen(path))
	require.Eventually(t, func() bool {
		return len(c.GetFileDiagnostics(uri)) == 1
	}, 5*time.Second, 10*time.Millisecond)
	require.Equal(t, DiagnosticCounts{Error: 1}, c.GetDiagnosticCounts())
}

func TestServerApplyEditIsDeclined(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	canary := filepath.Join(dir, "canary.txt")
	require.NoError(t, os.WriteFile(canary, []byte("keep me"), 0o644))
	trigger := filepath.Join(dir, lsptest.ApplyEditTrigger)
	require.NoError(t, os.WriteFile(trigger, []byte(canary), 0o644))
	uri := protocol.URIFromPath(trigger)
	c := newFakeServerClient(t, dir)

	require.NoError(t, c.OpenFile(t.Context(), trigger))
	require.Eventually(t, func() bool {
		return len(c.GetFileDiagnostics(uri)) == 1
	}, 5*time.Second, 10*time.Millisecond)

	var result protocol.ApplyWorkspaceEditResult
	require.NoError(t, json.Unmarshal([]byte(c.GetFileDiagnostics(uri)[0].Message), &result))
	require.False(t, result.Applied)
	require.Equal(t, applyEditDeclinedReason, result.FailureReason)

	content, err := os.ReadFile(canary)
	require.NoError(t, err)
	require.Equal(t, "keep me", string(content))
}

func TestClientDoesNotReadThroughOutwardSymlinks(t *testing.T) {
	t.Parallel()

	base := t.TempDir()
	dir := filepath.Join(base, "proj")
	require.NoError(t, os.Mkdir(dir, 0o755))
	secret := filepath.Join(base, "secret.go")
	require.NoError(t, os.WriteFile(secret, []byte("package secret\n"), 0o644))
	link := filepath.Join(dir, "link.go")
	require.NoError(t, os.Symlink(secret, link))
	c := newFakeServerClient(t, dir)

	// The link is inside the root by name, but its contents are not.
	opened, err := c.EnsureFileOpen(t.Context(), link)
	require.Error(t, err)
	require.False(t, opened)
	require.False(t, c.IsFileOpen(link), "nothing is sent to the server")

	// A file opened while it was inside is not re-read once it leads out.
	path := filepath.Join(dir, "main.go")
	require.NoError(t, os.WriteFile(path, []byte("package main\n"), 0o644))
	require.NoError(t, c.OpenFile(t.Context(), path))
	require.NoError(t, os.Remove(path))
	require.NoError(t, os.Symlink(secret, path))
	require.Error(t, c.NotifyChange(t.Context(), path))
	info, ok := c.openFiles.Get(string(protocol.URIFromPath(path)))
	require.True(t, ok)
	require.Equal(t, int32(1), info.Version, "no change is sent to the server")
}

// TestRestartReadsCurrentEnv covers a config reload between starts: the
// restarted server must get the workspace environment as it is now.
func TestRestartReadsCurrentEnv(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	path := filepath.Join(dir, "main.go")
	require.NoError(t, os.WriteFile(path, []byte("package main\n"), 0o644))
	uri := protocol.URIFromPath(path)
	var message atomic.Value
	message.Store("before")
	c := newFakeServerClientWith(t, dir, lsptest.Config(t, "go"), staticResolver(nil), func() []string {
		return append(os.Environ(), lsptest.DiagnosticEnv+"="+message.Load().(string))
	})
	diagnostic := func() string {
		for _, d := range c.GetFileDiagnostics(uri) {
			return d.Message
		}
		return ""
	}

	require.NoError(t, c.OpenFile(t.Context(), path))
	require.Eventually(t, func() bool { return diagnostic() == "before" }, 5*time.Second, 10*time.Millisecond)

	message.Store("after")
	require.NoError(t, c.Restart())
	require.Eventually(t, func() bool { return diagnostic() == "after" }, 5*time.Second, 10*time.Millisecond)
}

func staticResolver(vars map[string]string) func() config.VariableResolver {
	r := config.NewShellVariableResolver(env.NewFromMap(vars))
	return func() config.VariableResolver { return r }
}

// TestRestartReadsCurrentResolver covers a config reload between starts:
// the restarted server's $VAR references must resolve against the new config.
func TestRestartReadsCurrentResolver(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	path := filepath.Join(dir, "main.go")
	require.NoError(t, os.WriteFile(path, []byte("package main\n"), 0o644))
	uri := protocol.URIFromPath(path)
	var message atomic.Value
	message.Store("before")
	cfg := lsptest.Config(t, "go")
	cfg.Env[lsptest.DiagnosticEnv] = "$CRUSH_TEST_MESSAGE"
	c := newFakeServerClientWith(t, dir, cfg, func() config.VariableResolver {
		return config.NewShellVariableResolver(env.NewFromMap(map[string]string{"CRUSH_TEST_MESSAGE": message.Load().(string)}))
	}, os.Environ)
	diagnostic := func() string {
		for _, d := range c.GetFileDiagnostics(uri) {
			return d.Message
		}
		return ""
	}

	require.NoError(t, c.OpenFile(t.Context(), path))
	require.Eventually(t, func() bool { return diagnostic() == "before" }, 5*time.Second, 10*time.Millisecond)

	message.Store("after")
	require.NoError(t, c.Restart())
	require.Eventually(t, func() bool { return diagnostic() == "after" }, 5*time.Second, 10*time.Millisecond)
}
