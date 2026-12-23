package lsp

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"charm.land/powernap/lsp/protocol"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/env"
	"github.com/charmbracelet/crush/internal/fsext"
	"github.com/charmbracelet/crush/internal/lsp/lsptest"
	"github.com/stretchr/testify/assert"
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
	require.Nil(t, c.OpenFile(context.Background(), "/some/file.go"))
	_, err := c.NotifyChange(context.Background(), "/some/file.go")
	require.NoError(t, err)
	c.WaitForDiagnostics(context.Background(), Mark{}, time.Second)
	require.False(t, c.WaitForFileDiagnostics(context.Background(), "/some/file.go", Mark{}, 1, time.Second))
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
		c.WaitForDiagnostics(t.Context(), c.DiagnosticsMark(""), 5*time.Second)

		// Should return early via the give-up, not the full timeout.
		require.Equal(t, diagnosticsGiveUp, time.Since(start), "should return early when no diagnostics change")
	})
}

func TestWaitForDiagnostics_ImmediateChange(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		c := newTestClient()
		mark := c.DiagnosticsMark("")

		go func() {
			time.Sleep(100 * time.Millisecond)
			c.setFileDiagnostics("file:///test.go", 0, nil)
		}()

		start := time.Now()
		c.WaitForDiagnostics(t.Context(), mark, 5*time.Second)
		require.Equal(t, 100*time.Millisecond+diagnosticsSettle, time.Since(start), "should settle after the publication")
	})
}

// A publication that lands between the change and the wait still counts.
func TestWaitForDiagnostics_PublishedBeforeWait(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		c := newTestClient()
		mark := c.DiagnosticsMark("")
		c.setFileDiagnostics("file:///test.go", 0, nil)

		start := time.Now()
		c.WaitForDiagnostics(t.Context(), mark, 5*time.Second)
		require.Equal(t, diagnosticsSettle, time.Since(start))
	})
}

func TestWaitForDiagnostics_RepeatedChanges(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		c := newTestClient()
		mark := c.DiagnosticsMark("")

		// Simulate an LSP server that publishes diagnostics in bursts.
		go func() {
			for i := range 5 {
				time.Sleep(50 * time.Millisecond)
				c.setFileDiagnostics("file:///test.go", 0, []protocol.Diagnostic{
					{Message: fmt.Sprintf("diag-%d", i)},
				})
			}
		}()

		start := time.Now()
		c.WaitForDiagnostics(t.Context(), mark, 5*time.Second)

		// Burst lasts 250ms, then the settle window.
		require.Equal(t, 250*time.Millisecond+diagnosticsSettle, time.Since(start), "should wait for all changes to settle")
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
		c.WaitForDiagnostics(ctx, Mark{}, 5*time.Second)
		elapsed := time.Since(start)

		require.Equal(t, 200*time.Millisecond, elapsed, "should return as soon as the context is cancelled")
	})
}

func TestHandleDiagnosticsTracksTotals(t *testing.T) {
	t.Parallel()

	c := newTestClient()
	var notifications int
	c.SetDiagnosticsCallback(func(_ string) {
		notifications++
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

	require.Equal(t, 6, notifications)

	// A diagnostic published without a severity counts as an error, so it
	// shows up in the per-severity counts the sidebar renders.
	publish("file:///c.go", 0)
	require.Equal(t, DiagnosticCounts{Error: 1}, c.GetDiagnosticCounts())
}

// The client has no server, so opening anything but an open or unhandled
// file would panic.
func TestOpenFileSkipsOpenAndUnhandledFiles(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	c := newTestClient()
	c.root = fsext.NewRoot(dir)
	c.fileTypes = []string{"go"}

	path := filepath.Join(dir, "main.go")
	uri := string(protocol.URIFromPath(path))
	c.openFiles.Set(uri, &OpenFileInfo{Version: 1, URI: protocol.DocumentURI(uri)})

	require.NoError(t, c.OpenFile(t.Context(), path))
	require.NoError(t, c.OpenFile(t.Context(), filepath.Join(dir, "main.rs")))
	require.False(t, c.IsFileOpen(filepath.Join(dir, "main.rs")))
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

func TestOpenFileOpensNewFiles(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	path := filepath.Join(dir, "main.go")
	require.NoError(t, os.WriteFile(path, []byte("package main\n"), 0o644))
	c := newFakeServerClient(t, dir)

	require.NoError(t, c.OpenFile(t.Context(), path))
	require.True(t, c.IsFileOpen(path))
	require.NoError(t, c.OpenFile(t.Context(), path))
	version, err := c.NotifyChange(t.Context(), path)
	require.NoError(t, err)
	require.Equal(t, int32(2), version, "the second open sent nothing")
}

func TestRestartRepublishesDiagnostics(t *testing.T) {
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
	require.Error(t, c.OpenFile(t.Context(), link))
	require.False(t, c.IsFileOpen(link), "nothing is sent to the server")
	_, tracked := c.openFiles.Get(string(protocol.URIFromPath(link)))
	require.False(t, tracked, "the failed open leaves no entry")

	// A file opened while it was inside is not re-read once it leads out.
	path := filepath.Join(dir, "main.go")
	require.NoError(t, os.WriteFile(path, []byte("package main\n"), 0o644))
	require.NoError(t, c.OpenFile(t.Context(), path))
	require.NoError(t, os.Remove(path))
	require.NoError(t, os.Symlink(secret, path))
	_, err := c.NotifyChange(t.Context(), path)
	require.Error(t, err)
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

// An edit waits for the server to publish the edited file's diagnostics
// for the version it sent, not for anything published before, for another
// file, or for an older version, and then for publications to settle.
func TestWaitForFileDiagnostics_WaitsForTheEditedVersion(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		c := newTestClient()
		path := "/proj/main.go"
		uri := protocol.URIFromPath(path)
		c.setFileDiagnostics(uri, 1, nil)
		mark := c.DiagnosticsMark(path)

		go func() {
			time.Sleep(30 * time.Millisecond)
			c.setFileDiagnostics(protocol.URIFromPath("/proj/other.go"), 4, nil)
			time.Sleep(30 * time.Millisecond)
			c.setFileDiagnostics(uri, 1, nil)
			time.Sleep(40 * time.Millisecond)
			c.setFileDiagnostics(uri, 2, []protocol.Diagnostic{{Message: "broken"}})
		}()

		start := time.Now()
		require.False(t, c.WaitForFileDiagnostics(t.Context(), path, mark, 2, 5*time.Second))
		require.Equal(t, 100*time.Millisecond+diagnosticsSettle, time.Since(start))
		require.Len(t, c.GetFileDiagnostics(uri), 1)
	})
}

// Servers publish the files an edit breaks after the edited one, so the
// wait holds on for them.
func TestWaitForFileDiagnostics_WaitsForOtherFiles(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		c := newTestClient()
		path := "/proj/a.go"
		caller := protocol.URIFromPath("/proj/c/c.go")

		go func() {
			time.Sleep(10 * time.Millisecond)
			c.setFileDiagnostics(protocol.URIFromPath(path), 2, nil)
			time.Sleep(200 * time.Millisecond)
			c.setFileDiagnostics(caller, 0, []protocol.Diagnostic{{Message: "not enough arguments"}})
		}()

		start := time.Now()
		c.WaitForFileDiagnostics(t.Context(), path, Mark{}, 2, 5*time.Second)
		require.Equal(t, 210*time.Millisecond+diagnosticsSettle, time.Since(start))
		require.Len(t, c.GetFileDiagnostics(caller), 1)
	})
}

// Two edits in flight each wait for their own version.
func TestWaitForFileDiagnostics_EachEditWaitsForItsVersion(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		c := newTestClient()
		path := "/proj/main.go"
		uri := protocol.URIFromPath(path)

		returned := make(map[int32]time.Duration)
		var mu sync.Mutex
		start := time.Now()
		var wg sync.WaitGroup
		for _, version := range []int32{2, 3} {
			wg.Go(func() {
				c.WaitForFileDiagnostics(t.Context(), path, Mark{}, version, 5*time.Second)
				mu.Lock()
				returned[version] = time.Since(start)
				mu.Unlock()
			})
		}
		time.Sleep(100 * time.Millisecond)
		c.setFileDiagnostics(uri, 2, nil)
		time.Sleep(time.Second)
		c.setFileDiagnostics(uri, 3, nil)
		wg.Wait()

		require.Equal(t, 100*time.Millisecond+diagnosticsSettle, returned[2])
		require.Equal(t, 1100*time.Millisecond+diagnosticsSettle, returned[3])
	})
}

// A server that does not version its diagnostics is taken at its word.
func TestWaitForFileDiagnostics_UnversionedPublication(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		c := newTestClient()
		path := "/proj/main.go"
		uri := protocol.URIFromPath(path)

		go func() {
			time.Sleep(10 * time.Millisecond)
			c.setFileDiagnostics(uri, 0, nil)
		}()

		start := time.Now()
		c.WaitForFileDiagnostics(t.Context(), path, c.DiagnosticsMark(path), 3, 5*time.Second)
		require.Equal(t, 10*time.Millisecond+diagnosticsSettle, time.Since(start))
	})
}

// Some servers never republish an unchanged file, so a server that has
// published the file before gets a second to do it again.
func TestWaitForFileDiagnostics_NoRepublication(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		c := newTestClient()
		path := "/proj/main.go"
		c.setFileDiagnostics(protocol.URIFromPath(path), 1, nil)
		start := time.Now()
		pending := c.WaitForFileDiagnostics(t.Context(), path, c.DiagnosticsMark(path), 2, 5*time.Second)
		require.False(t, pending)
		require.Equal(t, diagnosticsGiveUp, time.Since(start))
	})
}

// A server that has not published the file yet, such as one still loading
// the workspace, gets the whole timeout, and the caller hears that the
// diagnostics are still pending.
func TestWaitForFileDiagnostics_ColdServerGetsTheTimeout(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		c := newTestClient()
		path := "/proj/main.go"
		start := time.Now()
		require.True(t, c.WaitForFileDiagnostics(t.Context(), path, Mark{}, 2, 5*time.Second))
		require.Equal(t, 5*time.Second, time.Since(start))

		go func() {
			time.Sleep(2 * time.Second)
			c.setFileDiagnostics(protocol.URIFromPath(path), 2, nil)
		}()
		start = time.Now()
		require.False(t, c.WaitForFileDiagnostics(t.Context(), path, Mark{}, 2, 5*time.Second))
		require.Equal(t, 2*time.Second+diagnosticsSettle, time.Since(start))
	})
}

// Edits to one file in parallel go out as distinct versions, each edit
// learns its own, and each wait ends once the server has published that
// version.
func TestParallelEditsSendDistinctVersions(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	path := filepath.Join(dir, "main.go")
	require.NoError(t, os.WriteFile(path, []byte("package main\n"), 0o644))
	uri := protocol.URIFromPath(path)
	c := newFakeServerClient(t, dir)
	require.NoError(t, c.OpenFile(t.Context(), path))

	const edits = 8
	versions := make(chan int32, edits)
	var wg sync.WaitGroup
	for range edits {
		wg.Go(func() {
			mark := c.DiagnosticsMark(path)
			version, err := c.NotifyChange(t.Context(), path)
			if !assert.NoError(t, err) {
				return
			}
			assert.False(t, c.WaitForFileDiagnostics(t.Context(), path, mark, version, 5*time.Second))
			c.diagMu.Lock()
			published := c.published[uri].version
			c.diagMu.Unlock()
			assert.GreaterOrEqual(t, published, version, "the wait ended before its version was published")
			versions <- version
		})
	}
	wg.Wait()
	close(versions)

	var got []int32
	for v := range versions {
		got = append(got, v)
	}
	slices.Sort(got)
	require.Equal(t, []int32{2, 3, 4, 5, 6, 7, 8, 9}, got)
}

// A restarted server starts cold. An edit before it has published anything
// waits for it rather than giving up after a second, as it would for a
// server that has published since it started.
func TestWaitForFileDiagnostics_RestartedServerIsCold(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	path := filepath.Join(dir, "main.go")
	require.NoError(t, os.WriteFile(path, []byte(lsptest.Slow+"\n"), 0o644))
	uri := protocol.URIFromPath(path)
	c := newFakeServerClient(t, dir)
	require.NoError(t, c.OpenFile(t.Context(), path))
	require.Eventually(t, func() bool {
		return len(c.GetFileDiagnostics(uri)) == 1
	}, 5*time.Second, 10*time.Millisecond)

	require.NoError(t, c.Restart())
	require.NoError(t, os.WriteFile(path, []byte(lsptest.Slow+" "+lsptest.Broken+"\n"), 0o644))
	mark := c.DiagnosticsMark(path)
	version, err := c.NotifyChange(t.Context(), path)
	require.NoError(t, err)
	require.False(t, c.WaitForFileDiagnostics(t.Context(), path, mark, version, 5*time.Second))
	diags := c.GetFileDiagnostics(uri)
	require.Len(t, diags, 1)
	require.Equal(t, lsptest.BrokenMessage, diags[0].Message)
}

// A server that has published other files but never publishes this one,
// as servers that publish only on save or not for some files do, costs
// each edit a second, not the whole timeout, and is not reported pending.
func TestWaitForFileDiagnostics_WarmServerNeverPublishingTheFile(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		c := newTestClient()
		c.setFileDiagnostics(protocol.URIFromPath("/proj/other.go"), 1, nil)
		path := "/proj/main.go"
		for version := range int32(3) {
			start := time.Now()
			pending := c.WaitForFileDiagnostics(t.Context(), path, c.DiagnosticsMark(path), version+2, 5*time.Second)
			require.False(t, pending)
			require.Equal(t, diagnosticsGiveUp, time.Since(start))
		}
	})
}

// A server that can be asked for diagnostics may never publish any, so it
// is not taken for one still loading.
func TestWaitForFileDiagnostics_PullServerIsNotCold(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		c := newTestClient()
		c.pullDiagnostics.Store(true)
		start := time.Now()
		require.False(t, c.WaitForFileDiagnostics(t.Context(), "/proj/main.go", Mark{}, 2, 5*time.Second))
		require.Equal(t, diagnosticsGiveUp, time.Since(start))
	})
}

// The capability is read from the server's initialize reply.
func TestInitializeReadsPullDiagnostics(t *testing.T) {
	t.Parallel()

	cfg := lsptest.Config(t, "go")
	cfg.Env[lsptest.PullEnv] = "1"
	c, err := New("fake", cfg, staticResolver(nil), os.Environ, t.TempDir(), false)
	require.NoError(t, err)
	t.Cleanup(c.Shutdown)
	_, err = c.Initialize(t.Context(), "")
	require.NoError(t, err)
	require.True(t, c.pullDiagnostics.Load())
}

// A change that got hold of a file's entry before the file was closed must
// fail, not send the server a document it no longer has open.
func TestChangeRacingCloseFails(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	path := filepath.Join(dir, "main.go")
	require.NoError(t, os.WriteFile(path, []byte("package main\n"), 0o644))
	c := newFakeServerClient(t, dir)
	require.NoError(t, c.OpenFile(t.Context(), path))
	info, ok := c.openFiles.Get(string(protocol.URIFromPath(path)))
	require.True(t, ok)

	// Hold the file so the close, then the change, queue up on it with the
	// entry in hand. Waiters get the lock in turn.
	info.mu.Lock()
	closed := make(chan struct{})
	go func() {
		defer close(closed)
		c.closeAllFiles(t.Context(), c.server())
	}()
	time.Sleep(100 * time.Millisecond)
	changed := make(chan error, 1)
	go func() {
		_, err := c.NotifyChange(t.Context(), path)
		changed <- err
	}()
	time.Sleep(100 * time.Millisecond)
	info.mu.Unlock()

	<-closed
	require.Error(t, <-changed)
	require.False(t, c.IsFileOpen(path))
}

// Whether a server is cold is decided when the change begins. A server
// that publishes only after that, such as for an open racing the change,
// may still be loading, so the wait holds on for the change's version.
func TestWaitForFileDiagnostics_PublicationAfterMarkKeepsServerCold(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		c := newTestClient()
		path := "/proj/main.go"
		uri := protocol.URIFromPath(path)
		mark := c.DiagnosticsMark(path)
		c.setFileDiagnostics(uri, 1, nil)
		go func() {
			time.Sleep(2 * time.Second)
			c.setFileDiagnostics(uri, 2, nil)
		}()
		start := time.Now()
		require.False(t, c.WaitForFileDiagnostics(t.Context(), path, mark, 2, 5*time.Second))
		require.Equal(t, 2*time.Second+diagnosticsSettle, time.Since(start))
	})
}

// Closing files goes through the connection it is handed, not whatever
// c.client holds by then, as a Restart replaces it while Close still runs.
func TestCloseAllFilesUsesThePinnedConnection(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	path := filepath.Join(dir, "main.go")
	require.NoError(t, os.WriteFile(path, []byte("package main\n"), 0o644))
	c := newFakeServerClient(t, dir)
	require.NoError(t, c.OpenFile(t.Context(), path))

	pinned := c.server()
	c.client.Store(nil)
	t.Cleanup(func() { c.client.Store(pinned) })
	c.closeAllFiles(t.Context(), pinned)
	require.False(t, c.IsFileOpen(path))
}
