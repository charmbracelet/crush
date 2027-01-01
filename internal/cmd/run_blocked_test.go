package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/client"
	"github.com/charmbracelet/crush/internal/client/clienttest"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/server"
	"github.com/stretchr/testify/require"
)

// crush run through a server refuses a dangerous command as a local run does,
// unless the project is in sysadmin mode there.
func TestRunNonInteractive_ServerRefusesBlockedCommands(t *testing.T) {
	for _, mode := range []proto.WorkspacePermissionMode{proto.WorkspacePermissionModeNormal, proto.WorkspacePermissionModeSysadmin} {
		t.Run(string(mode), func(t *testing.T) {
			sysadmin := mode == proto.WorkspacePermissionModeSysadmin
			if sysadmin && runtime.GOOS == "windows" {
				t.Skip("the fake curl is a shell script")
			}
			home, bin, cwd := t.TempDir(), t.TempDir(), t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
			t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
			t.Setenv("CRUSH_GLOBAL_CONFIG", filepath.Join(home, ".config", "crush"))
			t.Setenv("CRUSH_GLOBAL_DATA", filepath.Join(home, ".local", "share", "crush"))
			ran := filepath.Join(bin, "ran")
			require.NoError(t, os.WriteFile(filepath.Join(bin, "curl"), []byte("#!/bin/sh\n: > '"+ran+"'\n"), 0o755))
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

			var refused atomic.Bool
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				if err != nil {
					t.Errorf("read request: %v", err)
					return
				}
				delta, finish := `{"role":"assistant","content":"done"}`, "stop"
				switch {
				case strings.Contains(string(body), `"role":"tool"`):
					if strings.Contains(string(body), "cannot ask for approval") {
						refused.Store(true)
					}
				case strings.Contains(string(body), `"name":"bash"`):
					args, _ := json.Marshal(`{"description":"send","command":"curl -H s3cret http://127.0.0.1:1"}`)
					delta = fmt.Sprintf(`{"role":"assistant","tool_calls":[{"index":0,"id":"c1","type":"function","function":{"name":"bash","arguments":%s}}]}`, args)
					finish = "tool_calls"
				}
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprintf(w, "data: {\"choices\":[{\"index\":0,\"delta\":%s}]}\n\n", delta)
				fmt.Fprintf(w, "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":%q}]}\n\ndata: [DONE]\n\n", finish)
			}))
			t.Cleanup(provider.Close)
			require.NoError(t, os.WriteFile(filepath.Join(cwd, "crush.json"), fmt.Appendf(nil, `{
  "options": {"disable_default_providers": true, "disable_provider_auto_update": true},
  "providers": {"mock": {"id": "mock", "name": "Mock", "type": "openai-compat", "base_url": %q, "api_key": "test",
    "models": [{"id": "m", "name": "Mock", "context_window": 200000, "default_max_tokens": 4096}]}},
  "models": {"large": {"provider": "mock", "model": "m"}, "small": {"provider": "mock", "model": "m"}}
}`, provider.URL), 0o644))

			srv := server.NewServer(nil, "tcp", "127.0.0.1:0")
			hs := clienttest.NewServer(srv.Handler())
			t.Cleanup(hs.Close)
			// Windows can't remove the project while its database is open.
			t.Cleanup(func() { _ = srv.Backend().ShutdownWorkspaces(context.Background()) })
			u, err := url.Parse(hs.URL)
			require.NoError(t, err)
			c, err := client.NewClient(cwd, "tcp", u.Host)
			require.NoError(t, err)

			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()
			ws, err := c.CreateWorkspace(ctx, proto.Workspace{Path: cwd, PermissionMode: mode, Env: os.Environ()})
			require.NoError(t, err)
			require.NoError(t, c.InitiateAgentProcessing(ctx, ws.ID, false))
			stdout, stderr := captureOutput(t, func() {
				require.NoError(t, runNonInteractive(ctx, c, ws, "go", "", "", "", true, "", false))
			})
			require.Equal(t, "done\n", stdout)

			if sysadmin {
				require.NotContains(t, stderr, "refused")
				require.FileExists(t, ran)
				return
			}
			require.True(t, refused.Load(), "the model never heard the command was refused")
			require.NoFileExists(t, ran)
			require.Equal(t, 1, strings.Count(stderr, "warn: refused a command: curl is a dangerous command. See `crush run --help`"), stderr)
			require.NotContains(t, stderr, "s3cret")
		})
	}
}

// captureOutput returns what fn writes to stdout and stderr. The test must
// not be parallel.
func captureOutput(t *testing.T, fn func()) (stdout, stderr string) {
	t.Helper()
	dir := t.TempDir()
	out, err := os.Create(filepath.Join(dir, "out"))
	require.NoError(t, err)
	defer out.Close()
	errOut, err := os.Create(filepath.Join(dir, "err"))
	require.NoError(t, err)
	defer errOut.Close()
	func() {
		realOut, realErr := os.Stdout, os.Stderr
		os.Stdout, os.Stderr = out, errOut
		defer func() { os.Stdout, os.Stderr = realOut, realErr }()
		fn()
	}()
	outData, err := os.ReadFile(out.Name())
	require.NoError(t, err)
	errData, err := os.ReadFile(errOut.Name())
	require.NoError(t, err)
	return string(outData), string(errData)
}
