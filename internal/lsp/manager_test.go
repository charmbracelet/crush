package lsp

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/lsp/lsptest"
	powernapconfig "github.com/charmbracelet/x/powernap/pkg/config"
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

func newTestManager(t *testing.T, lsps config.LSPs) *Manager {
	t.Helper()
	store := config.NewTestStore(&config.Config{
		LSP:     lsps,
		Options: &config.Options{},
	})
	return NewManager(store)
}

func TestStartGlobalLSPCommandAlias(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires symlinking the fake server onto PATH")
	}

	bin := t.TempDir()
	exe, err := os.Executable()
	require.NoError(t, err)
	for _, command := range []string{"deno", "dart"} {
		require.NoError(t, os.Symlink(exe, filepath.Join(bin, command)))
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv(lsptest.Env, "1")
	t.Setenv("CRUSH_DISABLE_DEFAULT_PROVIDERS", "true")
	t.Setenv("CRUSH_DISABLE_PROVIDER_AUTO_UPDATE", "true")

	deno := config.LSPConfig{
		Command:     "deno",
		FileTypes:   []string{"typescript"},
		RootMarkers: []string{"deno.json"},
		Timeout:     5,
	}
	dart := config.LSPConfig{
		Command:     "dart",
		FileTypes:   []string{"dart"},
		RootMarkers: []string{"pubspec.yaml"},
		Timeout:     5,
	}
	disabled := config.LSPConfig{Disabled: true}

	tests := []struct {
		name, canonical, file, marker string
		configured                    config.LSPs
		autoLSP                       bool
		wantDisabled                  bool
		wantTimeout                   int
	}{
		{"Deno alias", "denols", "main.ts", "deno.json", config.LSPs{"deno": deno}, false, false, 5},
		{"Deno canonical", "denols", "main.ts", "deno.json", config.LSPs{"denols": deno}, true, false, 5},
		{"canonical overrides disabled alias", "denols", "main.ts", "deno.json", config.LSPs{"denols": deno, "deno": disabled}, true, false, 5},
		{"canonical disable overrides alias", "denols", "main.ts", "deno.json", config.LSPs{"denols": disabled, "deno": deno}, true, true, 0},
		{"disabled alias", "denols", "main.ts", "deno.json", config.LSPs{"deno": disabled}, true, true, 0},
		{"unconfigured generic command", "denols", "main.ts", "deno.json", nil, true, false, 0},
		{"Dart alias", "dartls", "main.dart", "pubspec.yaml", config.LSPs{"dart": dart}, true, false, 5},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			globalDir := t.TempDir()
			root := t.TempDir()
			t.Setenv("CRUSH_GLOBAL_CONFIG", globalDir)
			t.Setenv("CRUSH_GLOBAL_DATA", globalDir)
			data, err := json.Marshal(map[string]any{
				"lsp":     tt.configured,
				"options": map[string]bool{"auto_lsp": tt.autoLSP},
				"providers": json.RawMessage(`{"local": {
					"type": "openai",
					"base_url": "http://127.0.0.1:1/v1",
					"models": [{"id": "test-model", "name": "Test model"}]
				}}`),
			})
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(filepath.Join(globalDir, "crush.json"), data, 0o600))
			store, err := config.Load(t.Context(), root, filepath.Join(root, ".crush"), false)
			require.NoError(t, err)

			manager := NewManager(store)
			t.Cleanup(func() { manager.KillAll(context.Background()) })

			// Isolate the test from any other LSPs installed on the host.
			var denoLookups atomic.Int32
			manager.lookPath = func(command string) (string, error) {
				if command == "deno" {
					denoLookups.Add(1)
					return exec.LookPath(command)
				}
				return "", exec.ErrNotFound
			}

			manager.Start(t.Context(), filepath.Join(root, tt.file))
			_, started := manager.clients.Get(tt.canonical)
			require.False(t, started, "missing root marker must prevent startup")

			require.NoError(t, os.WriteFile(filepath.Join(root, tt.marker), nil, 0o600))
			manager.Start(t.Context(), filepath.Join(root, "main.txt"))
			_, started = manager.clients.Get(tt.canonical)
			require.False(t, started, "nonmatching file type must prevent startup")

			manager.Start(t.Context(), filepath.Join(root, tt.file))
			client, started := manager.clients.Get(tt.canonical)
			if tt.wantTimeout != 0 {
				require.True(t, started, "explicitly configured LSP must start")
				require.Equal(t, StateReady, client.GetServerState())
				require.Equal(t, tt.wantTimeout, client.config.Timeout)
			} else {
				require.False(t, started)
				_, registered := manager.manager.GetServer(tt.canonical)
				require.Equal(t, !tt.wantDisabled, registered)
			}
			require.Zero(t, denoLookups.Load(), "generic commands must not be considered for auto-start")
		})
	}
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
			manager := newTestManager(t, config.LSPs{"broken": lspCfg})
			base := time.Date(2026, 3, 26, 0, 0, 0, 0, time.UTC)
			now := base
			manager.now = func() time.Time { return now }

			server, ok := manager.manager.GetServer("broken")
			require.True(t, ok)

			manager.startServer("broken", "main.go", server)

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
	manager := newTestManager(t, config.LSPs{"broken": lspCfg})

	errored, err := New("broken", lspCfg, manager.cfg.Resolver(), "", false)
	require.NoError(t, err)
	errored.SetServerState(StateError)
	manager.clients.Set("broken", errored)

	server, ok := manager.manager.GetServer("broken")
	require.True(t, ok)
	manager.startServer("broken", "main.go", server)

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
