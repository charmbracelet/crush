package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/charmbracelet/crush/internal/agent/agenttest"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/hooks"
	"github.com/charmbracelet/crush/internal/lsp"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/stretchr/testify/require"
)

// recordingPermissions builds a permission service whose prompt hooks
// append one line per event to a log file, so tests can assert on what
// fired and in what order.
func recordingPermissions(t *testing.T) (permission.Service, func() []string) {
	t.Helper()
	dir := t.TempDir()
	logPath := filepath.ToSlash(filepath.Join(dir, "hooks.log"))
	record := config.HookConfig{Command: `jq -r '[.hook_event_name, .tool_name, .decision // empty] | join(" ")' >> ` + logPath}
	cfg := map[string][]config.HookConfig{
		hooks.EventPermissionRequest: {record},
		hooks.EventPermissionResult:  {record},
	}
	runner := hooks.NewRunner(hooks.Static(cfg), dir, dir)
	return permission.NewPermissionService(dir, nil, permissionHooks{runner}), func() []string {
		data, _ := os.ReadFile(logPath)
		text := strings.TrimSpace(string(data))
		if text == "" {
			return nil
		}
		return strings.Split(text, "\n")
	}
}

// waitForLines polls the hook log until it holds at least want lines.
func waitForLines(t *testing.T, read func() []string, want int) []string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if lines := read(); len(lines) >= want {
			return lines
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("expected %d hook lines, got %v", want, read())
	return nil
}

func TestPermissionHooksPairRequestWithResult(t *testing.T) {
	t.Parallel()
	perms, read := recordingPermissions(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	requests := perms.Subscribe(ctx)
	go func() {
		_, _ = perms.Request(ctx, permission.CreatePermissionRequest{
			SessionID: "s", ToolCallID: "c1", ToolName: "bash", Action: "execute", Path: t.TempDir(),
			Params: map[string]string{"command": "ls"},
		})
	}()
	pending := (<-requests).Payload
	require.True(t, perms.Deny(pending))

	lines := waitForLines(t, read, 2)
	require.Equal(t, "PermissionRequest bash", lines[0])
	require.Equal(t, "PermissionResult bash denied", lines[1])
}

func TestPermissionHooksCancelledAndAutoApproved(t *testing.T) {
	t.Parallel()
	perms, read := recordingPermissions(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	// An auto-approved session never shows a prompt, so neither hook
	// fires for it.
	perms.AutoApproveSession("auto")
	granted, err := perms.Request(ctx, permission.CreatePermissionRequest{
		SessionID: "auto", ToolCallID: "c0", ToolName: "view", Action: "read", Path: t.TempDir(),
	})
	require.NoError(t, err)
	require.True(t, granted)

	requests := perms.Subscribe(ctx)
	reqCtx, cancelReq := context.WithCancel(ctx)
	go func() {
		_, _ = perms.Request(reqCtx, permission.CreatePermissionRequest{
			SessionID: "s", ToolCallID: "c2", ToolName: "edit", Action: "write", Path: t.TempDir(),
		})
	}()
	<-requests
	cancelReq()

	lines := waitForLines(t, read, 2)
	require.Equal(t, "PermissionRequest edit", lines[0])
	require.Equal(t, "PermissionResult edit cancelled", lines[1])
}

// A run still writing when Shutdown gives up on it gets its Interrupt before
// SessionEnd, and no other when it unwinds after all.
func TestShutdownInterruptsBusyRunBeforeSessionEnd(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		logPath := filepath.Join(t.TempDir(), "hooks.log")
		runner := agenttest.LogHooks(t, logPath, hooks.EventTurnStart, hooks.EventInterrupt, hooks.EventTurnEnd, hooks.EventSessionEnd)
		coord := agenttest.NewSlowUnwind(t, runner, time.Minute)
		app := &App{
			AgentCoordinator: coord,
			hookRunner:       runner,
			LSPManager:       lsp.NewManager(config.NewTestStore(&config.Config{})),
		}
		var run sync.WaitGroup
		t.Cleanup(run.Wait)
		run.Go(func() { _, _ = coord.RunAccepted(t.Context(), nil, coord.SessionID, "hi") })
		synctest.Wait()

		want := "TurnStart\nInterrupt\nSessionEnd\n"
		start := time.Now()
		app.Shutdown()
		require.Less(t, time.Since(start), 10*time.Second, "Shutdown must not wait for the write")
		log, err := os.ReadFile(logPath)
		require.NoError(t, err)
		require.Equal(t, want, string(log))

		run.Wait()
		log, err = os.ReadFile(logPath)
		require.NoError(t, err)
		require.Equal(t, want, string(log), "the returning run must not fire a second ending hook")
	})
}
