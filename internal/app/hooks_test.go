package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"charm.land/catwalk/v3/pkg/catwalk"
	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/agent"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/db"
	"github.com/charmbracelet/crush/internal/hooks"
	"github.com/charmbracelet/crush/internal/lsp"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/session"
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

// cancelModel fails every stream with context.Canceled so Run takes the
// cancelled-turn path without any provider I/O.
type cancelModel struct{}

func (cancelModel) Provider() string { return "fake" }
func (cancelModel) Model() string    { return "fake-model" }
func (cancelModel) Generate(context.Context, fantasy.Call) (*fantasy.Response, error) {
	return nil, context.Canceled
}

func (cancelModel) Stream(context.Context, fantasy.Call) (fantasy.StreamResponse, error) {
	return nil, context.Canceled
}

func (cancelModel) GenerateObject(context.Context, fantasy.ObjectCall) (*fantasy.ObjectResponse, error) {
	return nil, context.Canceled
}

func (cancelModel) StreamObject(context.Context, fantasy.ObjectCall) (fantasy.ObjectStreamResponse, error) {
	return nil, context.Canceled
}

// blockingMessages holds the first assistant Update until gate closes,
// standing in for a final database write blocked on a locked store.
type blockingMessages struct {
	message.Service
	entered chan struct{}
	gate    chan struct{}
	once    sync.Once
}

func (b *blockingMessages) Update(ctx context.Context, msg message.Message) error {
	if msg.Role == message.Assistant {
		b.once.Do(func() { close(b.entered) })
		select {
		case <-b.gate:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return b.Service.Update(ctx, msg)
}

// shutdownAgentCoordinator drives a real session agent while simulating a
// CancelAll that gave up while a run's final write was still blocked.
type shutdownAgentCoordinator struct {
	*initFakeCoordinator
	agent     agent.SessionAgent
	sessionID string
}

func (c *shutdownAgentCoordinator) CancelAll() {
	c.agent.Cancel(c.sessionID)
}

func (c *shutdownAgentCoordinator) InterruptBusyRuns() {
	c.agent.InterruptBusyRuns()
}

func TestShutdownInterruptsBusyRunBeforeSessionEnd(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.ToSlash(filepath.Join(dir, "hooks.log"))
	record := config.HookConfig{Command: `jq -r '.hook_event_name' >> ` + logPath}
	runner := hooks.NewRunner(hooks.Static(map[string][]config.HookConfig{
		hooks.EventTurnStart:  {record},
		hooks.EventInterrupt:  {record},
		hooks.EventTurnEnd:    {record},
		hooks.EventSessionEnd: {record},
	}), dir, dir)

	conn, err := db.Connect(t.Context(), t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { conn.Close() })
	q := db.New(conn)
	sessions := session.NewService(q, conn)
	blocked := &blockingMessages{
		Service: message.NewService(q),
		entered: make(chan struct{}),
		gate:    make(chan struct{}),
	}
	store := config.NewTestStore(&config.Config{
		Options:   &config.Options{},
		Providers: csync.NewMap[string, config.ProviderConfig](),
	})
	model := agent.Model{
		Model:      cancelModel{},
		CatwalkCfg: catwalk.Model{ContextWindow: 200000, DefaultMaxTokens: 10000},
	}
	sess, err := sessions.Create(t.Context(), "session")
	require.NoError(t, err)
	sa := agent.NewSessionAgent(agent.SessionAgentOptions{
		Models:       func() agent.ModelSet { return agent.ModelSet{Large: model, Small: model} },
		SystemPrompt: "system",
		Sessions:     sessions,
		Messages:     blocked,
		Cfg:          store,
		Hooks:        runner,
	})
	coord := &shutdownAgentCoordinator{
		initFakeCoordinator: &initFakeCoordinator{},
		agent:               sa,
		sessionID:           sess.ID,
	}
	app := &App{
		AgentCoordinator: coord,
		hookRunner:       runner,
		LSPManager:       lsp.NewManager(store),
	}
	app.currentSessionID.Store(sess.ID)

	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(blocked.gate) }) }
	t.Cleanup(func() {
		release()
		sa.CancelAll()
	})

	runDone := make(chan error, 1)
	go func() {
		_, err := sa.Run(t.Context(), agent.SessionAgentCall{SessionID: sess.ID, Prompt: "hi"})
		runDone <- err
	}()
	waitUntil(t, blocked.entered, "the turn's final write")

	app.Shutdown()

	require.Equal(t, []string{"TurnStart", "Interrupt", "SessionEnd"}, readHookLog(t, logPath))

	release()
	require.ErrorIs(t, <-runDone, context.Canceled)
	require.Equal(t, []string{"TurnStart", "Interrupt", "SessionEnd"}, readHookLog(t, logPath),
		"the returning run must not fire a second ending hook")
}

func waitUntil(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
	}
}

func readHookLog(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	return strings.Split(strings.TrimSpace(string(data)), "\n")
}
