package lsp

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	powernapconfig "charm.land/powernap/config"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/lsp/lsptest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUnavailableBackoff(t *testing.T) {
	t.Parallel()

	base := time.Date(2026, 3, 26, 0, 0, 0, 0, time.UTC)
	now := base

	manager := &Manager{
		unavailable: csync.NewMap[string, time.Time](),
		now:         func() time.Time { return now },
	}

	require.False(t, manager.recentlyUnavailable("gopls"))

	manager.markUnavailable("gopls")
	require.True(t, manager.recentlyUnavailable("gopls"))

	now = now.Add(unavailableRetryDelay + time.Second)
	require.False(t, manager.recentlyUnavailable("gopls"))
	_, exists := manager.unavailable.Get("gopls")
	require.False(t, exists)

	manager.markUnavailable("gopls")
	manager.clearUnavailable("gopls")
	require.False(t, manager.recentlyUnavailable("gopls"))
}

func TestStartFailureBackoffDoublesAndResets(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 3, 26, 0, 0, 0, 0, time.UTC)
	manager := &Manager{
		unavailable:   csync.NewMap[string, time.Time](),
		startFailures: csync.NewMap[string, *atomic.Int32](),
		now:           func() time.Time { return now },
	}

	for _, want := range []time.Duration{
		30 * time.Second,
		time.Minute,
		2 * time.Minute,
		4 * time.Minute,
		maxStartFailureRetryDelay,
		maxStartFailureRetryDelay,
	} {
		manager.markStartFailure("gopls")
		retryAt, _ := manager.unavailable.Get("gopls")
		require.Equal(t, now.Add(want), retryAt)
	}

	manager.markStartFailure("rust-analyzer")
	manager.ResetUnavailable("gopls")
	require.False(t, manager.recentlyUnavailable("gopls"))
	require.True(t, manager.recentlyUnavailable("rust-analyzer"))

	manager.markStartFailure("gopls")
	retryAt, _ := manager.unavailable.Get("gopls")
	require.Equal(t, now.Add(unavailableRetryDelay), retryAt)

	manager.ResetUnavailable("")
	require.False(t, manager.recentlyUnavailable("gopls"))
	require.False(t, manager.recentlyUnavailable("rust-analyzer"))
}

func TestNewServers(t *testing.T) {
	t.Parallel()
	manager, defaults := newServers(&config.Config{LSP: map[string]config.LSPConfig{
		"rust_analyzer": {Command: "my-rust-analyzer"}, // an alias of rust-analyzer
		"gopls":         {Command: "my-gopls"},
		"lua_ls":        {Disabled: true},
		"mine":          {Command: "mine"},
	}})
	servers := manager.GetServers()
	require.Equal(t, "my-rust-analyzer", servers["rust_analyzer"].Command)
	require.NotContains(t, servers, "rust-analyzer")
	require.Equal(t, "my-gopls", servers["gopls"].Command)
	require.NotContains(t, servers, "lua-language-server")
	require.Equal(t, "rust-analyzer", defaults["rust_analyzer"].Command)
	for name, server := range servers {
		require.True(t, len(server.FileTypes) > 0 || server.Command == "mine" || strings.HasPrefix(server.Command, "my-"),
			"%s would start for every file", name)
	}
}

func TestCanAutoStartFiltersBeforeLookingUpCommand(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		server  *powernapconfig.ServerConfig
		want    bool
		lookups int
	}{
		{
			name: "unhandled file type",
			server: &powernapconfig.ServerConfig{
				Command:   "typescript-language-server",
				FileTypes: []string{"typescript"},
			},
		},
		{
			name: "generic command",
			server: &powernapconfig.ServerConfig{
				Command:   "node",
				FileTypes: []string{"go"},
			},
		},
		{
			name: "handled file type",
			server: &powernapconfig.ServerConfig{
				Command:   "gopls",
				FileTypes: []string{"go"},
			},
			want:    true,
			lookups: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			lookups := 0
			manager := &Manager{
				unavailable: csync.NewMap[string, time.Time](),
				now:         time.Now,
				lookPath: func(string) (string, error) {
					lookups++
					return "/usr/local/bin/gopls", nil
				},
			}

			got := manager.canAutoStart("test", "main.go", t.TempDir(), tt.server)

			require.Equal(t, tt.want, got)
			require.Equal(t, tt.lookups, lookups)
		})
	}
}

func TestCanAutoStartCachesMissingCommand(t *testing.T) {
	t.Parallel()

	lookups := 0
	manager := &Manager{
		unavailable: csync.NewMap[string, time.Time](),
		now:         time.Now,
		lookPath: func(string) (string, error) {
			lookups++
			return "", errors.New("not found")
		},
	}
	server := &powernapconfig.ServerConfig{
		Command:   "gopls",
		FileTypes: []string{"go"},
	}

	require.False(t, manager.canAutoStart("gopls", "main.go", t.TempDir(), server))
	require.False(t, manager.canAutoStart("gopls", "main.go", t.TempDir(), server))
	require.Equal(t, 1, lookups)
}

func newConfiguredTestManager(t *testing.T, lsps config.LSPs) *Manager {
	t.Helper()
	store := config.NewTestStore(&config.Config{
		LSP:     lsps,
		Options: &config.Options{},
	})
	return NewManager(store)
}

func TestStartServerBacksOffAfterStartFailure(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		command string
		delay   time.Duration
	}{
		{name: "missing command", command: "crush-test-missing-lsp-command", delay: unavailableRetryDelay},
		{name: "initialize failure", command: "false", delay: unavailableRetryDelay},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if tt.command == "false" {
				if _, err := exec.LookPath("false"); err != nil {
					t.Skip("false command not available")
				}
			}

			lspCfg := config.LSPConfig{
				Command:   tt.command,
				FileTypes: []string{"go"},
				Timeout:   5,
			}
			manager := newConfiguredTestManager(t, config.LSPs{"broken": lspCfg})
			base := time.Date(2026, 3, 26, 0, 0, 0, 0, time.UTC)
			now := base
			manager.now = func() time.Time { return now }

			server, ok := manager.manager.GetServer("broken")
			require.True(t, ok)

			manager.startServer(t.Context(), "broken", "main.go", server)

			_, exists := manager.clients.Get("broken")
			require.False(t, exists)
			require.True(t, manager.recentlyUnavailable("broken"))

			retryAt, _ := manager.unavailable.Get("broken")
			require.Equal(t, base.Add(tt.delay), retryAt)

			now = base.Add(tt.delay + time.Second)
			require.False(t, manager.recentlyUnavailable("broken"))
		})
	}
}

func TestStartServerShutsDownErroredClient(t *testing.T) {
	t.Parallel()

	if _, err := exec.LookPath("false"); err != nil {
		t.Skip("false command not available")
	}

	lspCfg := config.LSPConfig{
		Command:   "false",
		FileTypes: []string{"go"},
		Timeout:   5,
	}
	manager := newConfiguredTestManager(t, config.LSPs{"broken": lspCfg})

	errored, err := New("broken", lspCfg, manager.cfg.Resolver, manager.cfg.Env, "", false)
	require.NoError(t, err)
	errored.SetServerState(StateError)
	manager.clients.Set("broken", errored)

	server, ok := manager.manager.GetServer("broken")
	require.True(t, ok)
	manager.startServer(t.Context(), "broken", "main.go", server)

	require.ErrorIs(t, errored.ctx.Err(), context.Canceled)
}

func TestHandlesFiletype(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		fileTypes []string
		path      string
		want      bool
	}{
		{name: "no file types", path: "/x/anything.txt", want: true},
		{name: "extension", fileTypes: []string{"go"}, path: "/x/main.go", want: true},
		{name: "dotted extension", fileTypes: []string{".go"}, path: "/x/main.go", want: true},
		{name: "upper case file type", fileTypes: []string{"GO"}, path: "/x/main.go", want: true},
		{name: "upper case file name", fileTypes: []string{"go"}, path: "/x/MAIN.GO", want: true},
		{name: "multi part extension", fileTypes: []string{"d.ts"}, path: "/x/a.d.ts", want: true},
		{name: "dot file", fileTypes: []string{"go"}, path: "/x/.go", want: true},
		{name: "bare name", fileTypes: []string{"go"}, path: "/x/go", want: false},
		{name: "partial extension", fileTypes: []string{"o"}, path: "/x/main.go", want: false},
		{name: "other extension", fileTypes: []string{"rs"}, path: "/x/main.go", want: false},
		{name: "language", fileTypes: []string{"dockerfile"}, path: "/x/Dockerfile", want: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tt.want, handlesFiletype("test", tt.fileTypes, tt.path))
		})
	}
}

// newFakeServerManager returns a manager for dir whose only configured
// server is the fake one, for Go files, and a Go file in dir.
func newFakeServerManager(t *testing.T) (*Manager, string) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "main.go")
	require.NoError(t, os.WriteFile(path, []byte("package main\n"), 0o644))
	return newManagerAt(t, dir, config.LSPs{"fake": lsptest.Config(t, "go")}), path
}

// Every caller, whether it begins a start, finds one under way, or finds a
// restart under way, comes back only once the server is ready, and all of
// them share one client.
func TestStartCallersAndRestartShareOneStart(t *testing.T) {
	t.Parallel()

	manager, path := newFakeServerManager(t)
	startAll := func() {
		t.Helper()
		var wg sync.WaitGroup
		for range 8 {
			wg.Go(func() {
				manager.Start(t.Context(), path)
				client, ok := manager.clients.Get("fake")
				if assert.True(t, ok) {
					assert.Equal(t, StateReady, client.GetServerState(), "Start returned before the server was ready")
				}
			})
		}
		wg.Wait()
	}

	startAll()
	client, ok := manager.clients.Get("fake")
	require.True(t, ok)
	require.Equal(t, 1, manager.clients.Len())

	restarted := make(chan error, 1)
	go func() { restarted <- client.Restart() }()
	require.Eventually(t, func() bool {
		return client.GetServerState() != StateReady
	}, 5*time.Second, time.Millisecond)
	startAll()
	require.NoError(t, <-restarted)
	got, _ := manager.clients.Get("fake")
	require.Same(t, client, got, "a restart is not a second client")
}

// A view opens its file in the background. Stopping the servers right after
// must leave none running, rather than one the view starts later.
func TestStopAllAfterViewLeavesNoServer(t *testing.T) {
	t.Parallel()

	manager, path := newFakeServerManager(t)
	states := recordStates(t, manager)

	manager.OpenInBackground(path)
	manager.StopAll(t.Context())

	time.Sleep(500 * time.Millisecond)
	require.Zero(t, manager.clients.Len(), "a server started after StopAll")
	// StopAll publishes every client it stops, so a server ready before
	// it is followed by a stop; only a late one ends the stream ready.
	if got := states(); len(got) > 0 {
		require.NotEqual(t, StateReady, got[len(got)-1], "a server became ready after StopAll")
	}
	info, _ := manager.State("fake")
	require.NotEqual(t, StateReady, info.State, "a server became ready after StopAll")

	// The manager still serves later calls.
	manager.Start(t.Context(), path)
	client, ok := manager.clients.Get("fake")
	require.True(t, ok)
	require.Equal(t, StateReady, client.GetServerState())
}

// A change of the config restarts the servers it is about, and no others.
func TestReconfigure(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CRUSH_GLOBAL_CONFIG", t.TempDir())
	t.Setenv("CRUSH_GLOBAL_DATA", t.TempDir())
	t.Setenv("CRUSH_DISABLE_PROVIDER_AUTO_UPDATE", "1")
	path := filepath.Join(dir, "main.go")
	require.NoError(t, os.WriteFile(path, []byte("package main\n"), 0o644))
	configure := func(servers config.LSPs) {
		t.Helper()
		data, err := json.Marshal(map[string]any{"lsp": servers, "options": map[string]any{"auto_lsp": false}})
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(dir, "crush.json"), data, 0o644))
	}
	server := lsptest.Config(t, "go")
	changed := lsptest.Config(t, "go")
	changed.Args = append(changed.Args, "-test.v")

	configure(config.LSPs{"fake": server})
	store, err := config.Load(t.Context(), dir, t.TempDir(), false)
	require.NoError(t, err)
	manager := NewManager(store)
	t.Cleanup(func() { manager.KillAll(context.Background()) })
	follow := func(servers config.LSPs) {
		t.Helper()
		configure(servers)
		require.NoError(t, store.ReloadFromDisk(t.Context()))
		manager.Reconfigure(t.Context())
	}
	start := func() *Client {
		t.Helper()
		manager.Start(t.Context(), path)
		client, ok := manager.clients.Get("fake")
		require.True(t, ok)
		require.Equal(t, StateReady, client.GetServerState())
		return client
	}

	first := start()
	follow(config.LSPs{"fake": server})
	require.Same(t, first, start(), "nothing changed")

	follow(config.LSPs{"fake": changed})
	require.Equal(t, StateStopped, first.GetServerState())
	info, _ := manager.State("fake")
	require.Equal(t, StateUnstarted, info.State)
	require.NotSame(t, first, start())

	// One that is only starting is not kept with the old config either.
	follow(config.LSPs{"fake": server})
	go manager.Start(t.Context(), path)
	require.Eventually(t, func() bool { return manager.clients.Len() == 1 }, 30*time.Second, time.Millisecond)
	follow(config.LSPs{"fake": changed})
	start()

	follow(nil)
	require.Zero(t, manager.clients.Len())
	require.Empty(t, manager.States())
}

// newManagerAt returns a manager for dir serving only the given servers.
func newManagerAt(t *testing.T, dir string, lsps config.LSPs) *Manager {
	t.Helper()
	disabled := false
	manager := NewManager(config.NewTestStoreAt(dir, &config.Config{
		LSP:     lsps,
		Options: &config.Options{AutoLSP: &disabled},
	}))
	t.Cleanup(func() { manager.KillAll(context.Background()) })
	return manager
}

// A server that hangs stops reading, so a goroutine writing to it blocks
// until it dies. KillAll must kill it rather than wait on that goroutine.
func TestKillAllDoesNotWaitOnAHungServer(t *testing.T) {
	t.Parallel()

	manager, path := newFakeServerManager(t)
	dir := filepath.Dir(path)
	manager.Start(t.Context(), path)
	client, ok := manager.clients.Get("fake")
	require.True(t, ok)

	wedge := filepath.Join(dir, "wedge.go")
	require.NoError(t, os.WriteFile(wedge, []byte(lsptest.Wedge+"\n"), 0o644))
	big := filepath.Join(dir, "big.go")
	require.NoError(t, os.WriteFile(big, make([]byte, 4<<20), 0o644))
	manager.OpenInBackground(wedge)
	time.Sleep(200 * time.Millisecond)
	manager.OpenInBackground(big)
	time.Sleep(200 * time.Millisecond)

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	killed := make(chan struct{})
	go func() {
		manager.KillAll(ctx)
		close(killed)
	}()
	select {
	case <-killed:
	case <-time.After(3 * time.Second):
		client.Kill()
		t.Fatal("KillAll waited on a goroutine blocked on the server")
	}
	require.Zero(t, manager.clients.Len())
}

// Stopping the servers while one is starting cuts its start short, which
// is no error to show.
func TestStopAllDuringStartIsNoError(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	path := filepath.Join(dir, "main.go")
	require.NoError(t, os.WriteFile(path, []byte("package main\n"), 0o644))
	cfg := lsptest.Config(t, "go")
	cfg.Env[lsptest.InitDelayEnv] = "2s"
	manager := newManagerAt(t, dir, config.LSPs{"fake": cfg})
	states := recordStates(t, manager)

	manager.OpenInBackground(path)
	var client *Client
	require.Eventually(t, func() bool {
		client, _ = manager.clients.Get("fake")
		return client != nil
	}, 5*time.Second, time.Millisecond)
	manager.StopAll(t.Context())

	require.Equal(t, StateStopped, client.GetServerState())
	require.Eventually(t, func() bool {
		return slices.Contains(states(), StateStopped)
	}, 5*time.Second, time.Millisecond)
	require.NotContains(t, states(), StateError)
	require.False(t, manager.recentlyUnavailable("fake"), "a stopped start counts as a failure")
}

// Starting one server must not wait on another's slow start checks, nor
// hold up opening files in the background.
func TestSlowStartDoesNotHoldUpOtherServers(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	manager := newManagerAt(t, dir, nil)
	manager.cfg.Config().Options.AutoLSP = nil
	exe, err := os.Executable()
	require.NoError(t, err)
	slow := filepath.Join(t.TempDir(), "slow-fake")
	require.NoError(t, os.Symlink(exe, slow))
	env := map[string]string{lsptest.Env: "1"}
	manager.manager.AddServer("slow", &powernapconfig.ServerConfig{Command: slow, FileTypes: []string{"slowext"}, Environment: env})
	manager.manager.AddServer("fast", &powernapconfig.ServerConfig{Command: exe, FileTypes: []string{"fastext"}, Environment: env})
	manager.lookPath = func(cmd string) (string, error) {
		if cmd == slow {
			time.Sleep(2 * time.Second)
		}
		return cmd, nil
	}

	go manager.Start(t.Context(), filepath.Join(dir, "a.slowext"))
	time.Sleep(100 * time.Millisecond)

	start := time.Now()
	_, done := manager.track()
	done()
	require.Less(t, time.Since(start), 500*time.Millisecond, "tracking waited on the slow start")
	manager.Start(t.Context(), filepath.Join(dir, "b.fastext"))
	require.Less(t, time.Since(start), 1500*time.Millisecond, "starting waited on the slow start")
	client, ok := manager.clients.Get("fast")
	require.True(t, ok)
	require.Equal(t, StateReady, client.GetServerState())
}

// recordStates returns the server states the manager publishes from now on,
// in order.
func recordStates(t *testing.T, manager *Manager) func() []ServerState {
	t.Helper()
	var (
		mu     sync.Mutex
		states []ServerState
	)
	events := manager.SubscribeEvents(t.Context())
	go func() {
		for ev := range events {
			if ev.Payload.Type != EventStateChanged {
				continue
			}
			mu.Lock()
			states = append(states, ev.Payload.State)
			mu.Unlock()
		}
	}()
	return func() []ServerState {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(states)
	}
}
