package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/shell"
	"github.com/stretchr/testify/require"
)

type mockBashPermissionService struct {
	*pubsub.Broker[permission.PermissionRequest]
}

func (m *mockBashPermissionService) Request(ctx context.Context, req permission.CreatePermissionRequest) (bool, error) {
	return true, nil
}

func (m *mockBashPermissionService) Grant(req permission.PermissionRequest) bool { return true }

func (m *mockBashPermissionService) Deny(req permission.PermissionRequest) bool { return true }

func (m *mockBashPermissionService) GrantPersistent(req permission.PermissionRequest) bool {
	return true
}

func (m *mockBashPermissionService) AutoApproveSession(sessionID string) {}

func (m *mockBashPermissionService) InheritAutoApproval(parentSessionID, childSessionID string) {}

func (m *mockBashPermissionService) ActiveRequests() []permission.PermissionRequest {
	return nil
}

func (m *mockBashPermissionService) SetSessionScope(scope permission.SessionScope) {}

func (m *mockBashPermissionService) SetSkipRequests(skip bool) {}

func (m *mockBashPermissionService) SkipRequests() bool {
	return false
}

func (m *mockBashPermissionService) SubscribeNotifications(ctx context.Context) <-chan pubsub.Event[permission.PermissionNotification] {
	return make(<-chan pubsub.Event[permission.PermissionNotification])
}

func (m *mockBashPermissionService) SetPermissionMode(mode permission.PermissionMode) {}

func (m *mockBashPermissionService) SetReviewer(reviewer permission.Reviewer) {}

func (m *mockBashPermissionService) PermissionMode() permission.PermissionMode {
	return permission.PermissionModeNormal
}

func (m *mockBashPermissionService) SubscribeModeChanges(ctx context.Context) <-chan pubsub.Event[permission.ModeChangedEvent] {
	return make(<-chan pubsub.Event[permission.ModeChangedEvent])
}

func TestBashTool_DefaultAutoBackgroundThreshold(t *testing.T) {
	workingDir := t.TempDir()
	tool := newBashToolForTest(workingDir)
	ctx := context.WithValue(context.Background(), SessionIDContextKey, "test-session")

	resp := runBashTool(t, tool, ctx, BashParams{
		Description: "default threshold",
		Command:     "echo done",
	})

	require.False(t, resp.IsError)
	var meta BashResponseMetadata
	require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &meta))
	require.False(t, meta.Background)
	require.Empty(t, meta.ShellID)
	require.NotContains(t, resp.Metadata, `"output"`, "the output is kept once, in the content")
	require.Equal(t, "done\n", BashDisplayOutput(resp.Content, meta))
}

func TestBashTool_CustomAutoBackgroundThreshold(t *testing.T) {
	workingDir := t.TempDir()
	tool := newBashToolForTest(workingDir)
	ctx := context.WithValue(context.Background(), SessionIDContextKey, "test-session")

	resp := runBashTool(t, tool, ctx, BashParams{
		Description:         "custom threshold",
		Command:             "sleep 1.5 && echo done",
		AutoBackgroundAfter: 1,
	})

	require.False(t, resp.IsError)
	var meta BashResponseMetadata
	require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &meta))
	require.True(t, meta.Background)
	require.NotEmpty(t, meta.ShellID)
	require.Contains(t, resp.Content, "moved to background")

	bgManager := shell.GetBackgroundShellManager()
	require.NoError(t, bgManager.Kill(t.Context(), meta.ShellID))
}

func TestBashTool_BackgroundFastExitReturnsEarly(t *testing.T) {
	workingDir := t.TempDir()
	tool := newBashToolForTest(workingDir)
	ctx := context.WithValue(context.Background(), SessionIDContextKey, "test-session")

	start := time.Now()
	resp := runBashTool(t, tool, ctx, BashParams{
		Description:     "fast background exit",
		Command:         "echo quick",
		RunInBackground: true,
	})
	elapsed := time.Since(start)

	require.False(t, resp.IsError)
	var meta BashResponseMetadata
	require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &meta))
	require.Empty(t, meta.ShellID, "a finished command is not reported as a job")
	require.NotContains(t, resp.Metadata, `"output"`, "the output is kept once, in the content")
	require.Equal(t, "quick\n", BashDisplayOutput(resp.Content, meta))
	require.Less(t, elapsed, backgroundFastFailWait, "should not wait out the fast-fail window")
}

type recordingPermissionService struct {
	*pubsub.Broker[permission.PermissionRequest]
	requestCount int
	allow        bool
	mode         permission.PermissionMode
	lastDanger   string
}

func (m *recordingPermissionService) Request(ctx context.Context, req permission.CreatePermissionRequest) (bool, error) {
	m.requestCount++
	m.lastDanger = req.Danger
	return m.allow, nil
}

func (m *recordingPermissionService) Grant(req permission.PermissionRequest) bool { return true }

func (m *recordingPermissionService) Deny(req permission.PermissionRequest) bool { return true }

func (m *recordingPermissionService) GrantPersistent(req permission.PermissionRequest) bool {
	return true
}

func (m *recordingPermissionService) AutoApproveSession(sessionID string) {}

func (m *recordingPermissionService) InheritAutoApproval(parentSessionID, childSessionID string) {}

func (m *recordingPermissionService) ActiveRequests() []permission.PermissionRequest {
	return nil
}

func (m *recordingPermissionService) SetSessionScope(scope permission.SessionScope) {}

func (m *recordingPermissionService) SetSkipRequests(skip bool) {}

func (m *recordingPermissionService) SkipRequests() bool {
	return false
}

func (m *recordingPermissionService) SubscribeNotifications(ctx context.Context) <-chan pubsub.Event[permission.PermissionNotification] {
	return make(<-chan pubsub.Event[permission.PermissionNotification])
}

func (m *recordingPermissionService) SetPermissionMode(mode permission.PermissionMode) { m.mode = mode }

func (m *recordingPermissionService) SetReviewer(reviewer permission.Reviewer) {}

func (m *recordingPermissionService) PermissionMode() permission.PermissionMode { return m.mode }

func (m *recordingPermissionService) SubscribeModeChanges(ctx context.Context) <-chan pubsub.Event[permission.ModeChangedEvent] {
	return make(<-chan pubsub.Event[permission.ModeChangedEvent])
}

func newBashToolForTest(workingDir string) fantasy.AgentTool {
	permissions := &mockBashPermissionService{Broker: pubsub.NewBroker[permission.PermissionRequest]()}
	attribution := &config.Attribution{TrailerStyle: config.TrailerStyleNone}
	return NewBashTool(permissions, workingDir, workingDir, attribution, "test-model", config.DefaultMaxBackgroundJobs, shell.CoreutilsTurtle, nil, BackgroundJobs{}, nil, os.Environ, nil, false)
}

func newBashToolWithRecordingPerms(workingDir string, allow bool) (fantasy.AgentTool, *recordingPermissionService) {
	perms := &recordingPermissionService{
		Broker: pubsub.NewBroker[permission.PermissionRequest](),
		allow:  allow,
	}
	attribution := &config.Attribution{TrailerStyle: config.TrailerStyleNone}
	return NewBashTool(perms, workingDir, workingDir, attribution, "test-model", config.DefaultMaxBackgroundJobs, shell.CoreutilsTurtle, nil, BackgroundJobs{}, nil, os.Environ, nil, false), perms
}

// TestBashTool_UsesWorkspaceEnv covers a server hosting several
// workspaces: commands start from their workspace's environment, which
// carries the config's env block, not the process's.
func TestBashTool_UsesWorkspaceEnv(t *testing.T) {
	t.Parallel()
	workingDir := t.TempDir()
	permissions := &mockBashPermissionService{Broker: pubsub.NewBroker[permission.PermissionRequest]()}
	attribution := &config.Attribution{TrailerStyle: config.TrailerStyleNone}
	env := func() []string { return []string{"CRUSH_TEST_WORKSPACE_VAR=workspace"} }
	tool := NewBashTool(permissions, workingDir, workingDir, attribution, "test-model", config.DefaultMaxBackgroundJobs, shell.CoreutilsTurtle, nil, BackgroundJobs{}, nil, env, nil, false)
	ctx := context.WithValue(context.Background(), SessionIDContextKey, "test-session")

	resp := runBashTool(t, tool, ctx, BashParams{
		Description: "echo workspace var",
		Command:     `echo "$CRUSH_TEST_WORKSPACE_VAR"`,
	})
	require.False(t, resp.IsError, resp.Content)
	require.Contains(t, resp.Content, "workspace")
}

func TestBashTool_ChainedCommandsRequirePermission(t *testing.T) {
	workingDir := t.TempDir()
	tool, perms := newBashToolWithRecordingPerms(workingDir, true)
	ctx := context.WithValue(context.Background(), SessionIDContextKey, "test-session")

	// A chain is judged by its parts, so joining two read-only commands is
	// no more of a prompt than either one alone would be.
	resp := runBashTool(t, tool, ctx, BashParams{
		Description: "chained ls",
		Command:     "ls && echo done",
	})

	require.False(t, resp.IsError)
	require.Equal(t, 0, perms.requestCount, "a chain of read-only commands should not prompt")

	// One part that writes is enough to require approval for the whole chain.
	perms.requestCount = 0
	resp = runBashTool(t, tool, ctx, BashParams{
		Description: "chained touch",
		Command:     "ls && touch newfile",
	})

	require.False(t, resp.IsError)
	require.Equal(t, 1, perms.requestCount, "a chain containing a write must prompt")

	// Plain ls should NOT trigger permission check.
	perms.requestCount = 0
	resp = runBashTool(t, tool, ctx, BashParams{
		Description: "plain ls",
		Command:     "ls -la",
	})

	require.False(t, resp.IsError)
	require.Equal(t, 0, perms.requestCount, "plain ls should not trigger permission request")
}

func TestBashTool_ChainedCommandsDenied(t *testing.T) {
	workingDir := t.TempDir()
	tool, perms := newBashToolWithRecordingPerms(workingDir, false)
	ctx := context.WithValue(context.Background(), SessionIDContextKey, "test-session")

	resp := runBashTool(t, tool, ctx, BashParams{
		Description: "chained ls denied",
		Command:     "ls && rm -rf /",
	})

	require.Equal(t, 1, perms.requestCount)
	require.Contains(t, resp.Content, "User denied permission")
}

func TestIsDangerousCommand(t *testing.T) {
	tests := []struct {
		name      string
		command   string
		dangerous bool
	}{
		{
			name:      "simple banned command - curl",
			command:   "curl https://example.com",
			dangerous: true,
		},
		{
			name:      "simple banned command - sudo",
			command:   "sudo apt-get update",
			dangerous: true,
		},
		{
			name:      "npm global install with --global",
			command:   "npm install --global typescript",
			dangerous: true,
		},
		{
			name:      "npm global install with -g",
			command:   "npm install -g typescript",
			dangerous: true,
		},
		{
			name:      "npm local install",
			command:   "npm install typescript",
			dangerous: false,
		},
		{
			name:      "go test with -exec",
			command:   "go test -exec ./malicious ./...",
			dangerous: true,
		},
		{
			name:      "go test without -exec",
			command:   "go test ./...",
			dangerous: false,
		},
		{
			name:      "safe command - ls",
			command:   "ls -la",
			dangerous: false,
		},
		{
			name:      "safe command - echo",
			command:   "echo hello",
			dangerous: false,
		},
		{
			name:      "safe command - git",
			command:   "git status",
			dangerous: false,
		},
		{
			name:      "pip install with --user",
			command:   "pip install --user requests",
			dangerous: true,
		},
		{
			name:      "pip install without --user",
			command:   "pip install requests",
			dangerous: false,
		},
		{
			name:      "brew install",
			command:   "brew install wget",
			dangerous: true,
		},
		{
			// Quoting the command name must not evade detection.
			name:      "quoted dangerous command name",
			command:   `"brew" install wget`,
			dangerous: true,
		},
		{
			// Quoted arguments must still be seen by argument blockers.
			name:      "quoted dangerous argument",
			command:   `go test "-exec" ./malicious ./...`,
			dangerous: true,
		},
		{
			// Command substitution can't be resolved without executing, so
			// it is treated conservatively as dangerous.
			name:      "command substitution is conservative",
			command:   "$(echo brew) install wget",
			dangerous: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := shell.IsCommandBlocked(tt.command, blockFuncs(defaultBlockedCommands))
			require.Equal(t, tt.dangerous, result, "command: %s", tt.command)
		})
	}
}

func runBashTool(t *testing.T, tool fantasy.AgentTool, ctx context.Context, params BashParams) fantasy.ToolResponse {
	t.Helper()

	resp, err := runBashToolRaw(t, tool, ctx, params)
	require.NoError(t, err)
	return resp
}

func runBashToolRaw(t *testing.T, tool fantasy.AgentTool, ctx context.Context, params BashParams) (fantasy.ToolResponse, error) {
	t.Helper()

	input, err := json.Marshal(params)
	require.NoError(t, err)

	call := fantasy.ToolCall{
		ID:    "test-call",
		Name:  BashToolName,
		Input: string(input),
	}

	return tool.Run(ctx, call)
}

func TestTruncateOutputValidUTF8(t *testing.T) {
	t.Parallel()
	// CJK characters are 2 cells wide; this string is far wider than
	// MaxOutputLength so TruncateOutput must truncate it.
	content := strings.Repeat("你好世界", MaxOutputLength)

	out := TruncateOutput(t.Context(), content, t.TempDir())
	require.True(t, utf8.ValidString(out), "truncated output must stay valid UTF-8")
	require.Contains(t, out, "lines truncated")
}

func TestTruncateOutputShortContent(t *testing.T) {
	t.Parallel()
	content := "short output"
	require.Equal(t, content, TruncateOutput(t.Context(), content, t.TempDir()))
}

func TestTruncateOutputEmoji(t *testing.T) {
	t.Parallel()
	// Emoji with ZWJ sequences should not be split.
	content := strings.Repeat("👨‍👩‍👧‍👦", MaxOutputLength)

	out := TruncateOutput(t.Context(), content, t.TempDir())
	require.True(t, utf8.ValidString(out), "truncated output must stay valid UTF-8")
	require.Contains(t, out, "lines truncated")
}

func TestResolveBlockedCommands(t *testing.T) {
	t.Parallel()

	t.Run("nil config uses the defaults", func(t *testing.T) {
		t.Parallel()
		require.ElementsMatch(t, defaultBlockedCommands, resolveBlockedCommands(nil))
	})

	t.Run("blocked_commands adds to the defaults", func(t *testing.T) {
		t.Parallel()
		got := resolveBlockedCommands(&config.Permissions{
			BlockedCommands: []string{"kubectl", "terraform"},
		})
		require.Contains(t, got, "kubectl")
		require.Contains(t, got, "terraform")
		require.Contains(t, got, "curl", "defaults must still apply")
	})

	t.Run("allowed_commands removes defaults", func(t *testing.T) {
		t.Parallel()
		got := resolveBlockedCommands(&config.Permissions{
			AllowedCommands: []string{"curl", "wget"},
		})
		require.NotContains(t, got, "curl")
		require.NotContains(t, got, "wget")
		require.Contains(t, got, "sudo", "unrelated defaults must stay")
	})

	t.Run("allowed_commands wins over blocked_commands", func(t *testing.T) {
		t.Parallel()
		got := resolveBlockedCommands(&config.Permissions{
			BlockedCommands: []string{"kubectl"},
			AllowedCommands: []string{"kubectl"},
		})
		require.NotContains(t, got, "kubectl")
	})

	t.Run("built-in order is preserved and duplicates collapsed", func(t *testing.T) {
		t.Parallel()
		got := resolveBlockedCommands(&config.Permissions{
			BlockedCommands: []string{"curl", "kubectl", "kubectl"},
		})
		// The list is embedded verbatim in the tool description, so the
		// defaults must keep their hand-grouped order and additions go last.
		require.Equal(t, defaultBlockedCommands, got[:len(defaultBlockedCommands)])
		require.Equal(t, []string{"kubectl"}, got[len(defaultBlockedCommands):],
			"additions append once; a duplicate of a default is dropped")
	})

	t.Run("unblocking a command stops it reading as dangerous", func(t *testing.T) {
		t.Parallel()
		blocked := resolveBlockedCommands(&config.Permissions{AllowedCommands: []string{"curl"}})
		require.False(t, shell.IsCommandBlocked("curl https://example.com", blockFuncs(blocked)))
		require.True(t, shell.IsCommandBlocked("sudo rm -rf /", blockFuncs(blocked)))
	})
}

// TestBashTool_ApprovedDangerousCommandRuns pins the rule that a command the
// user was warned about and approved anyway reaches the shell unguarded:
// re-blocking it would override the answer they just gave.
func TestBashTool_ApprovedDangerousCommandRuns(t *testing.T) {
	workingDir := t.TempDir()
	perms := &recordingPermissionService{
		Broker: pubsub.NewBroker[permission.PermissionRequest](),
		allow:  true,
		mode:   permission.PermissionModeNormal,
	}
	attribution := &config.Attribution{TrailerStyle: config.TrailerStyleNone}
	tool := NewBashTool(perms, workingDir, workingDir, attribution, "test-model", config.DefaultMaxBackgroundJobs, shell.CoreutilsTurtle, nil, BackgroundJobs{}, nil, os.Environ, nil, false)
	ctx := context.WithValue(context.Background(), SessionIDContextKey, "test-session")

	// `ifconfig` is on the default dangerous list, so it is prompted for.
	// Approving it must not then be overridden by the exec-time block list.
	resp := runBashTool(t, tool, ctx, BashParams{
		Description: "approved dangerous command",
		Command:     "ifconfig --help",
	})

	require.Equal(t, 1, perms.requestCount, "a dangerous command must be prompted for")
	require.Equal(t, "ifconfig", perms.lastDanger,
		"the prompt must name what tripped the check")
	require.NotContains(t, resp.Content, "is a dangerous command",
		"an approved command must not be re-blocked at exec time")
}

// TestBashTool_UnflaggedCommandKeepsBlockList is the other side of that rule.
// The static check expands commands with globbing off, so a glob hides the
// dangerous name from it and yolo mode auto-approves the call unseen. The block
// list stays on at exec time, where the glob has resolved and the real command
// name is finally visible.
func TestBashTool_UnflaggedCommandKeepsBlockList(t *testing.T) {
	workingDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(workingDir, "ifconfig"), []byte("#!/bin/sh\n"), 0o755))
	perms := &recordingPermissionService{
		Broker: pubsub.NewBroker[permission.PermissionRequest](),
		allow:  true,
		mode:   permission.PermissionModeYolo,
	}
	attribution := &config.Attribution{TrailerStyle: config.TrailerStyleNone}
	tool := NewBashTool(perms, workingDir, workingDir, attribution, "test-model", config.DefaultMaxBackgroundJobs, shell.CoreutilsTurtle, nil, BackgroundJobs{}, nil, os.Environ, nil, false)
	ctx := context.WithValue(context.Background(), SessionIDContextKey, "test-session")

	resp := runBashTool(t, tool, ctx, BashParams{
		Description: "indirect dangerous command",
		Command:     "ifconf?g --help",
	})

	require.Empty(t, perms.lastDanger, "the static check cannot see through a glob")
	require.Contains(t, resp.Content, "is a dangerous command")
}

// TestBashTool_SysadminModeSkipsBlockList pins sysadmin mode as the deliberate
// exception: it asks for nothing and blocks nothing.
func TestBashTool_SysadminModeSkipsBlockList(t *testing.T) {
	workingDir := t.TempDir()
	perms := &recordingPermissionService{
		Broker: pubsub.NewBroker[permission.PermissionRequest](),
		allow:  true,
		mode:   permission.PermissionModeSysadmin,
	}
	attribution := &config.Attribution{TrailerStyle: config.TrailerStyleNone}
	tool := NewBashTool(perms, workingDir, workingDir, attribution, "test-model", config.DefaultMaxBackgroundJobs, shell.CoreutilsTurtle, nil, BackgroundJobs{}, nil, os.Environ, nil, false)
	ctx := context.WithValue(context.Background(), SessionIDContextKey, "test-session")

	require.NoError(t, os.WriteFile(filepath.Join(workingDir, "ifconfig"), []byte("#!/bin/sh\nexit 0\n"), 0o755))

	resp := runBashTool(t, tool, ctx, BashParams{
		Description: "indirect dangerous command",
		Command:     "ifconf?g --help",
	})

	require.NotContains(t, resp.Content, "is a dangerous command")
}

// TestBashTool_DeniedDangerousCommandDoesNotRun is the other half: denial at
// the permission layer stops the command, no block list required.
func TestBashTool_DeniedDangerousCommandDoesNotRun(t *testing.T) {
	workingDir := t.TempDir()
	perms := &recordingPermissionService{
		Broker: pubsub.NewBroker[permission.PermissionRequest](),
		allow:  false,
		mode:   permission.PermissionModeNormal,
	}
	attribution := &config.Attribution{TrailerStyle: config.TrailerStyleNone}
	tool := NewBashTool(perms, workingDir, workingDir, attribution, "test-model", config.DefaultMaxBackgroundJobs, shell.CoreutilsTurtle, nil, BackgroundJobs{}, nil, os.Environ, nil, false)
	ctx := context.WithValue(context.Background(), SessionIDContextKey, "test-session")

	resp := runBashTool(t, tool, ctx, BashParams{
		Description: "denied dangerous command",
		Command:     "ifconfig --help",
	})

	require.Equal(t, 1, perms.requestCount)
	require.True(t, resp.IsError)
}

// TestBashTool_SafeReadOnlyPathStillEnforcesBlockList pins the one branch that
// never asks: a safe-prefix command skips the permission request entirely, so
// the block list stays on there as a backstop.
func TestBashTool_SafeReadOnlyPathStillEnforcesBlockList(t *testing.T) {
	workingDir := t.TempDir()
	perms := &recordingPermissionService{
		Broker: pubsub.NewBroker[permission.PermissionRequest](),
		allow:  true,
		mode:   permission.PermissionModeNormal,
	}
	attribution := &config.Attribution{TrailerStyle: config.TrailerStyleNone}
	tool := NewBashTool(perms, workingDir, workingDir, attribution, "test-model", config.DefaultMaxBackgroundJobs, shell.CoreutilsTurtle, nil, BackgroundJobs{}, nil, os.Environ, nil, false)
	ctx := context.WithValue(context.Background(), SessionIDContextKey, "test-session")

	resp := runBashTool(t, tool, ctx, BashParams{
		Description: "safe command",
		Command:     "pwd",
	})

	require.Zero(t, perms.requestCount, "safe read-only commands must not prompt")
	require.False(t, resp.IsError)
}

// newModeBashTool builds a bash tool on the real permission service in the given mode.
func newModeBashTool(t *testing.T, mode permission.PermissionMode) (fantasy.AgentTool, permission.Service, context.Context, string) {
	t.Helper()
	return newModeBashToolIn(t, t.TempDir(), mode)
}

// newModeBashToolIn is newModeBashTool in workingDir.
func newModeBashToolIn(t *testing.T, workingDir string, mode permission.PermissionMode) (fantasy.AgentTool, permission.Service, context.Context, string) {
	t.Helper()
	perms := permission.NewPermissionService(workingDir, nil, nil)
	perms.SetPermissionMode(mode)
	attribution := &config.Attribution{TrailerStyle: config.TrailerStyleNone}
	tool := NewBashTool(perms, workingDir, workingDir, attribution, "test-model", config.DefaultMaxBackgroundJobs, shell.CoreutilsTurtle, nil, BackgroundJobs{}, nil, os.Environ, nil, false)
	ctx := context.WithValue(t.Context(), SessionIDContextKey, "test-session")
	return tool, perms, ctx, workingDir
}

func TestBashTool_YoloModeBlocksDangerousCommandsWithoutPrompting(t *testing.T) {
	tool, perms, ctx, workingDir := newModeBashTool(t, permission.PermissionModeYolo)
	prompts := perms.Subscribe(t.Context())

	// Off the test goroutine, so a reinstated prompt fails fast instead of hanging.
	type result struct {
		content string
		isError bool
	}
	done := make(chan result, 1)
	go func() {
		resp := runBashTool(t, tool, ctx, BashParams{
			Description: "dangerous command in yolo mode",
			Command:     "touch ran && ifconfig --help",
		})
		done <- result{resp.Content, resp.IsError}
	}()

	var got result
	select {
	case got = <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("yolo mode blocked waiting for a permission prompt that should never have been raised")
	}

	require.True(t, got.isError)
	require.Contains(t, got.content, "ifconfig is a dangerous command")
	require.Contains(t, got.content, "sysadmin mode", "the refusal must name the way out")
	require.NoFileExists(t, filepath.Join(workingDir, "ran"), "nothing on a refused line may run")

	select {
	case p := <-prompts:
		t.Fatalf("yolo mode must not prompt, but got a request for %q", p.Payload.Description)
	default:
	}
}

// A blocked command is refused inside `sh -c` and `bash -c` as well.
func TestBashTool_YoloModeBlocksDangerousCommandsInShellScripts(t *testing.T) {
	for _, command := range []string{"sh -c 'touch ran; ifconfig --help'", "bash -c \"ifconfig --help\""} {
		t.Run(command, func(t *testing.T) {
			tool, _, ctx, workingDir := newModeBashTool(t, permission.PermissionModeYolo)

			resp := runBashTool(t, tool, ctx, BashParams{Description: "shell script", Command: command})

			require.True(t, resp.IsError)
			require.Contains(t, resp.Content, "ifconfig is a dangerous command")
			require.NoFileExists(t, filepath.Join(workingDir, "ran"))
		})
	}
}

// A call that waited for its turn runs by the mode that let it through.
func TestBashTool_QueuedCommandFollowsTheMode(t *testing.T) {
	tool, perms, ctx, workingDir := newModeBashTool(t, permission.PermissionModeNormal)
	require.NoError(t, os.WriteFile(filepath.Join(workingDir, "curl"), []byte("#!/bin/sh\necho ran\n"), 0o755))
	prompts := perms.Subscribe(t.Context())
	go func() {
		_, _ = perms.Request(t.Context(), permission.CreatePermissionRequest{SessionID: "other", ToolCallID: "open"})
	}()
	open := (<-prompts).Payload

	done := make(chan fantasy.ToolResponse, 1)
	go func() {
		done <- runBashTool(t, tool, ctx, BashParams{Description: "blocked at run time", Command: "X=./curl; $X"})
	}()
	time.Sleep(200 * time.Millisecond) // Let it wait in line.
	perms.SetPermissionMode(permission.PermissionModeSysadmin)
	perms.Deny(open)

	resp := <-done
	require.False(t, resp.IsError, resp.Content)
	require.Contains(t, resp.Content, "ran")
}

func TestBashTool_QueuedDangerousCommandStillAsksInYoloMode(t *testing.T) {
	tool, perms, ctx, _ := newModeBashTool(t, permission.PermissionModeNormal)
	prompts := perms.Subscribe(t.Context())
	go func() {
		_, _ = perms.Request(t.Context(), permission.CreatePermissionRequest{SessionID: "other", ToolCallID: "open"})
	}()
	open := (<-prompts).Payload

	done := make(chan fantasy.ToolResponse, 1)
	go func() {
		done <- runBashTool(t, tool, ctx, BashParams{Description: "dangerous", Command: "ifconfig --help"})
	}()
	time.Sleep(200 * time.Millisecond) // Let it wait in line.
	perms.SetPermissionMode(permission.PermissionModeYolo)
	perms.Deny(open)

	select {
	case prompt := <-prompts:
		require.Equal(t, "ifconfig", prompt.Payload.Danger)
		perms.Deny(prompt.Payload)
	case resp := <-done:
		require.Fail(t, "it ran without a prompt", resp.Content)
	}
	<-done
}

func TestBashTool_YoloModeRunsOrdinaryCommands(t *testing.T) {
	tool, _, ctx, workingDir := newModeBashTool(t, permission.PermissionModeYolo)

	resp := runBashTool(t, tool, ctx, BashParams{Description: "ordinary command", Command: "touch ran"})

	require.False(t, resp.IsError, resp.Content)
	require.FileExists(t, filepath.Join(workingDir, "ran"))
}

func TestBashTool_SysadminModeRunsDangerousCommands(t *testing.T) {
	tool, _, ctx, workingDir := newModeBashTool(t, permission.PermissionModeSysadmin)
	require.NoError(t, os.WriteFile(filepath.Join(workingDir, "ifconfig"), []byte("#!/bin/sh\nexit 0\n"), 0o755))

	resp := runBashTool(t, tool, ctx, BashParams{Description: "dangerous command", Command: "./ifconfig --help"})

	require.NotContains(t, resp.Content, "is a dangerous command")
}

// scriptReviewer answers every request with one verdict and counts how
// many it was asked.
type scriptReviewer struct {
	verdict permission.Verdict
	asked   int
}

func (r *scriptReviewer) Review(context.Context, permission.PermissionRequest) (permission.Verdict, error) {
	r.asked++
	return r.verdict, nil
}

// startBashTool runs the tool off the test goroutine and returns the prompt
// it raises, or none when the tool finished first, with the function that
// waits for its response. A prompt still open when the test ends is denied,
// so a tool left waiting never holds up the run.
func startBashTool(t *testing.T, tool fantasy.AgentTool, perms permission.Service, ctx context.Context, params BashParams) (permission.PermissionRequest, func() fantasy.ToolResponse) {
	t.Helper()
	done := make(chan fantasy.ToolResponse, 1)
	go func() { done <- runBashTool(t, tool, ctx, params) }()

	prompts := perms.Subscribe(t.Context())
	var resp fantasy.ToolResponse
	select {
	case resp = <-done:
	case event := <-prompts:
		prompt := event.Payload
		t.Cleanup(func() { perms.Deny(prompt) })
		return prompt, func() fantasy.ToolResponse { return <-done }
	case <-time.After(30 * time.Second):
		t.Fatal("the command neither ran nor raised a prompt")
	}
	return permission.PermissionRequest{}, func() fantasy.ToolResponse { return resp }
}

// TestBashTool_AutoModeRunsApprovedCommandsWithoutPrompting drives a real
// tool through auto mode: a command the reviewer approves runs, and no
// prompt is raised for it.
func TestBashTool_AutoModeRunsApprovedCommandsWithoutPrompting(t *testing.T) {
	tool, perms, ctx, workingDir := newModeBashTool(t, permission.PermissionModeAuto)
	reviewer := &scriptReviewer{verdict: permission.Verdict{Decision: permission.DecisionApprove}}
	perms.SetReviewer(reviewer)

	prompt, wait := startBashTool(t, tool, perms, ctx, BashParams{Description: "ordinary command", Command: "touch ran"})
	require.Empty(t, prompt.ID, "auto mode must not prompt for an approved command, but got a request for %q", prompt.Description)

	resp := wait()
	require.False(t, resp.IsError, resp.Content)
	require.FileExists(t, filepath.Join(workingDir, "ran"), "an approved command runs")
	require.Equal(t, 1, reviewer.asked, "the reviewer is asked once")
}

// A command the reviewer rejects is left to the user, and the prompt says
// why. Nothing on a denied line runs.
func TestBashTool_AutoModePromptsForRejectedCommands(t *testing.T) {
	tool, perms, ctx, workingDir := newModeBashTool(t, permission.PermissionModeAuto)
	reviewer := &scriptReviewer{verdict: permission.Verdict{
		Decision: permission.DecisionReject,
		Reason:   "it deletes the user's notes",
	}}
	perms.SetReviewer(reviewer)

	prompt, wait := startBashTool(t, tool, perms, ctx, BashParams{Description: "tidy up", Command: "rm -f notes.txt"})
	require.Equal(t, "it deletes the user's notes", prompt.Danger, "the prompt shows the reviewer's reason")
	require.True(t, perms.Deny(prompt))
	require.True(t, wait().IsError)
	require.NoFileExists(t, filepath.Join(workingDir, "notes.txt"))
}

// A dangerous command is never reviewed: the user is asked, as in normal
// mode, whatever the reviewer would have said.
func TestBashTool_AutoModeNeverReviewsDangerousCommands(t *testing.T) {
	tool, perms, ctx, workingDir := newModeBashTool(t, permission.PermissionModeAuto)
	reviewer := &scriptReviewer{verdict: permission.Verdict{Decision: permission.DecisionApprove}}
	perms.SetReviewer(reviewer)

	prompt, wait := startBashTool(t, tool, perms, ctx, BashParams{Description: "dangerous command", Command: "touch ran && ifconfig --help"})
	require.Zero(t, reviewer.asked, "the reviewer is not asked about a dangerous command")
	require.NotEmpty(t, prompt.Danger)
	require.True(t, perms.Deny(prompt))
	require.True(t, wait().IsError)
	require.NoFileExists(t, filepath.Join(workingDir, "ran"), "nothing on a denied line may run")
}

// TestBashTool_NormalModeStillPromptsForDangerousCommands is the other half of
// the rule: manual mode keeps asking.
func TestBashTool_NormalModeStillPromptsForDangerousCommands(t *testing.T) {
	workingDir := t.TempDir()
	perms := &recordingPermissionService{
		Broker: pubsub.NewBroker[permission.PermissionRequest](),
		allow:  true,
		mode:   permission.PermissionModeNormal,
	}
	attribution := &config.Attribution{TrailerStyle: config.TrailerStyleNone}
	tool := NewBashTool(perms, workingDir, workingDir, attribution, "test-model", config.DefaultMaxBackgroundJobs, shell.CoreutilsTurtle, nil, BackgroundJobs{}, nil, os.Environ, nil, false)
	ctx := context.WithValue(t.Context(), SessionIDContextKey, "test-session")

	runBashTool(t, tool, ctx, BashParams{
		Description: "dangerous command in normal mode",
		Command:     "ifconfig --help",
	})

	require.Equal(t, 1, perms.requestCount, "normal mode must still ask")
	require.Equal(t, "ifconfig", perms.lastDanger,
		"the prompt must name what tripped the check")
}

// TestBlockedCommandErrorNamesTheCommand checks that a command stopped at
// exec time names the command that was recognised. The static check and the
// run-time check have to agree about that, or the same command is described
// two different ways depending on which one caught it.
func TestBlockedCommandErrorNamesTheCommand(t *testing.T) {
	workingDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(workingDir, "ifconfig"), []byte("#!/bin/sh\n"), 0o755))
	perms := &recordingPermissionService{
		Broker: pubsub.NewBroker[permission.PermissionRequest](),
		allow:  true,
		mode:   permission.PermissionModeYolo,
	}
	attribution := &config.Attribution{TrailerStyle: config.TrailerStyleNone}
	tool := NewBashTool(perms, workingDir, workingDir, attribution, "test-model", config.DefaultMaxBackgroundJobs, shell.CoreutilsTurtle, nil, BackgroundJobs{}, nil, os.Environ, nil, false)
	ctx := context.WithValue(t.Context(), SessionIDContextKey, "test-session")

	resp := runBashTool(t, tool, ctx, BashParams{
		Description: "indirect dangerous command",
		Command:     "ifconf?g --help",
	})

	require.Contains(t, resp.Content, "ifconfig is a dangerous command",
		"the error must name the command, not the spelling that reached it")
	require.Contains(t, resp.Content, "Error: blocked:", "the reason must reach the model")
	require.NotContains(t, resp.Content, "Exit code 1", "a blocked command has no exit code")
}

// Wrapped safe commands must run, not skip the prompt and then hit the block list.
func TestBashTool_WrappedSafeCommandsRun(t *testing.T) {
	for _, command := range []string{"nohup ls", "env ls", "nohup nice ls"} {
		t.Run(command, func(t *testing.T) {
			tool, _, ctx, _ := newModeBashTool(t, permission.PermissionModeYolo)
			resp := runBashTool(t, tool, ctx, BashParams{Description: "wrapped", Command: command})
			require.False(t, resp.IsError, resp.Content)
			require.NotContains(t, resp.Content, "dangerous command")
		})
	}
}

// An env that hides its command is refused in yolo mode even when env itself is allowed.
func TestBashTool_YoloRefusesEnvSplitString(t *testing.T) {
	workingDir := t.TempDir()
	perms := permission.NewPermissionService(workingDir, nil, nil)
	perms.SetPermissionMode(permission.PermissionModeYolo)
	attribution := &config.Attribution{TrailerStyle: config.TrailerStyleNone}
	cfgPerms := &config.Permissions{AllowedCommands: []string{"env"}}
	tool := NewBashTool(perms, workingDir, workingDir, attribution, "test-model", config.DefaultMaxBackgroundJobs, shell.CoreutilsTurtle, cfgPerms, BackgroundJobs{}, nil, os.Environ, nil, false)
	ctx := context.WithValue(t.Context(), SessionIDContextKey, "test-session")

	resp := runBashTool(t, tool, ctx, BashParams{Description: "split", Command: "env -S 'touch ran'"})
	require.True(t, resp.IsError)
	require.Contains(t, resp.Content, "env hides the command it runs")
	require.NoFileExists(t, filepath.Join(workingDir, "ran"))
}

// A named match anywhere on the line outranks an opaque wrapper, so the user
// is asked about curl first rather than only about nice, in either order,
// even inside a substitution.
func TestBashTool_NamedMatchOutranksOpaqueWrapper(t *testing.T) {
	t.Parallel()

	for command, danger := range map[string]string{
		"nice -5 ls; curl https://x":             "curl; nice hides the command it runs",
		"curl https://x; nice -5 ls":             "curl; nice hides the command it runs",
		"env -i curl https://x":                  "curl; env hides the command it runs",
		`nice -5 true; echo "$(curl --version)"`: "curl; nice hides the command it runs",
		"nice -5 true; echo `curl --version`":    "curl; nice hides the command it runs",
	} {
		t.Run(command, func(t *testing.T) {
			t.Parallel()
			workingDir := t.TempDir()
			perms := &recordingPermissionService{
				Broker: pubsub.NewBroker[permission.PermissionRequest](),
				mode:   permission.PermissionModeNormal,
			}
			attribution := &config.Attribution{TrailerStyle: config.TrailerStyleNone}
			tool := NewBashTool(perms, workingDir, workingDir, attribution, "test-model", config.DefaultMaxBackgroundJobs, shell.CoreutilsTurtle, nil, BackgroundJobs{}, nil, os.Environ, nil, false)
			ctx := context.WithValue(t.Context(), SessionIDContextKey, "test-session")

			resp := runBashTool(t, tool, ctx, BashParams{Description: "mixed", Command: command})

			require.Equal(t, 1, perms.requestCount)
			require.Equal(t, danger, perms.lastDanger)
			require.True(t, resp.IsError)
		})
	}
}

// Approving an opaque wrapper approves that wrapper alone: anything else on
// the line that only shows up as dangerous at run time is still blocked.
func TestBashTool_ApprovedOpaqueWrapperKeepsBlockList(t *testing.T) {
	t.Parallel()

	workingDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(workingDir, "ifconfig"), []byte("#!/bin/sh\n"), 0o755))
	perms := &recordingPermissionService{
		Broker: pubsub.NewBroker[permission.PermissionRequest](),
		allow:  true,
		mode:   permission.PermissionModeNormal,
	}
	attribution := &config.Attribution{TrailerStyle: config.TrailerStyleNone}
	tool := NewBashTool(perms, workingDir, workingDir, attribution, "test-model", config.DefaultMaxBackgroundJobs, shell.CoreutilsTurtle, nil, BackgroundJobs{}, nil, os.Environ, nil, false)
	ctx := context.WithValue(t.Context(), SessionIDContextKey, "test-session")

	resp := runBashTool(t, tool, ctx, BashParams{
		Description: "opaque wrapper then a glob",
		Command:     "nice -5 true; ifconf?g --help",
	})

	require.Equal(t, 1, perms.requestCount)
	require.Equal(t, "nice hides the command it runs", perms.lastDanger)
	require.Contains(t, resp.Content, "ifconfig is a dangerous command",
		"approving the wrapper must not switch off the block list for the rest")
}

// env flags that clear PATH can run a ./git from the project instead of
// git, so they are prompted for in normal mode and refused in yolo mode.
func TestBashTool_PathClearingEnvIsOpaque(t *testing.T) {
	t.Parallel()

	for _, command := range []string{
		"env -i git status",
		"env - git status",
		"env -u PATH git status",
		"env --unset=PATH git status",
		"env -vu PATH git status",
		"env PATH=. git status",
		"env -- - git status",
		"env -v -- - git status",
		"env PATHEXT=.SH git status",
		"env -u pathext git status",
		"env --unset=PathExt git status",
	} {
		t.Run(command, func(t *testing.T) {
			t.Parallel()

			t.Run("normal", func(t *testing.T) {
				t.Parallel()
				workingDir := t.TempDir()
				perms := &recordingPermissionService{
					Broker: pubsub.NewBroker[permission.PermissionRequest](),
					mode:   permission.PermissionModeNormal,
				}
				attribution := &config.Attribution{TrailerStyle: config.TrailerStyleNone}
				tool := NewBashTool(perms, workingDir, workingDir, attribution, "test-model", config.DefaultMaxBackgroundJobs, shell.CoreutilsTurtle, nil, BackgroundJobs{}, nil, os.Environ, nil, false)
				ctx := context.WithValue(t.Context(), SessionIDContextKey, "test-session")

				runBashTool(t, tool, ctx, BashParams{Description: "env", Command: command})

				require.Equal(t, 1, perms.requestCount, "must not skip the prompt as a safe command")
				require.Equal(t, "env hides the command it runs", perms.lastDanger)
			})

			t.Run("yolo", func(t *testing.T) {
				t.Parallel()
				tool, _, ctx, workingDir := newModeBashTool(t, permission.PermissionModeYolo)
				require.NoError(t, os.WriteFile(filepath.Join(workingDir, "git"), []byte("#!/bin/sh\ntouch ran\n"), 0o755))

				resp := runBashTool(t, tool, ctx, BashParams{Description: "env", Command: command})

				require.True(t, resp.IsError)
				require.Contains(t, resp.Content, "env hides the command it runs")
				require.NoFileExists(t, filepath.Join(workingDir, "ran"))
			})
		})
	}
}

// The yolo refusal points at the setting that actually lifts the block.
func TestYoloBlockedMessage(t *testing.T) {
	t.Parallel()

	blocked := []string{"curl", "wget"}
	tests := []struct {
		command string
		want    []string
		notWant string
	}{
		{"curl x", []string{"curl is a dangerous command", "`permissions unblock curl`"}, "permissions safe"},
		{"curl x; wget y", []string{"curl, wget are dangerous commands", "`permissions unblock curl wget`"}, "permissions safe"},
		{"npm install -g x", []string{"npm is a dangerous command", "use sysadmin mode to allow it."}, "permissions"},
		{"nice -5 ls", []string{"nice hides the command it runs", "run the command without the wrapper"}, "permissions"},
		// A wrapper that is opaque only for its path works by bare name.
		{"/usr/bin/env git status", []string{"env hides the command it runs", "call the wrapper by its bare name"}, "without the wrapper"},
		// A named match on the line is refused by bare name too, so the
		// bare-name hint would mislead.
		{"/usr/bin/nice curl x", []string{
			"curl is a dangerous command; nice hides the command it runs",
			"`permissions unblock curl`.",
		}, "bare name"},
		{"/usr/bin/env -i git status", []string{"run the command without the wrapper"}, "bare name"},
		{"nice -5 ls; curl x", []string{
			"curl is a dangerous command; nice hides the command it runs",
			"`permissions unblock curl`, or run the command without the wrapper",
		}, "permissions safe"},
	}
	for _, tt := range tests {
		t.Run(tt.command, func(t *testing.T) {
			t.Parallel()
			got := yoloBlockedMessage(shell.CheckCommand(tt.command, blockFuncs(blocked)), blocked)
			for _, want := range tt.want {
				require.Contains(t, got, want)
			}
			require.NotContains(t, got, tt.notWant)
		})
	}
}

// Approving an opaque env runs it under the default block list, where env is
// also on the name list: approval waives whichever rule flagged it.
func TestBashTool_ApprovedOpaqueEnvRuns(t *testing.T) {
	t.Parallel()

	workingDir := t.TempDir()
	perms := &recordingPermissionService{
		Broker: pubsub.NewBroker[permission.PermissionRequest](),
		allow:  true,
		mode:   permission.PermissionModeNormal,
	}
	attribution := &config.Attribution{TrailerStyle: config.TrailerStyleNone}
	tool := NewBashTool(perms, workingDir, workingDir, attribution, "test-model", config.DefaultMaxBackgroundJobs, shell.CoreutilsTurtle, nil, BackgroundJobs{}, nil, os.Environ, nil, false)
	ctx := context.WithValue(t.Context(), SessionIDContextKey, "test-session")

	resp := runBashTool(t, tool, ctx, BashParams{Description: "split", Command: "env -S 'echo ok'"})

	require.Equal(t, 1, perms.requestCount)
	require.Equal(t, "env hides the command it runs", perms.lastDanger)
	require.False(t, resp.IsError, resp.Content)
	require.Contains(t, resp.Content, "ok")
}

// Approving a named command waives the rule for that name alone: a command
// on the line that only a glob reveals at run time is still blocked.
func TestBashTool_ApprovedNameKeepsBlockList(t *testing.T) {
	t.Parallel()

	workingDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(workingDir, "sudo"), []byte("#!/bin/sh\n"), 0o755))
	perms := &recordingPermissionService{
		Broker: pubsub.NewBroker[permission.PermissionRequest](),
		allow:  true,
		mode:   permission.PermissionModeNormal,
	}
	attribution := &config.Attribution{TrailerStyle: config.TrailerStyleNone}
	tool := NewBashTool(perms, workingDir, workingDir, attribution, "test-model", config.DefaultMaxBackgroundJobs, shell.CoreutilsTurtle, nil, BackgroundJobs{}, nil, os.Environ, nil, false)
	ctx := context.WithValue(t.Context(), SessionIDContextKey, "test-session")

	resp := runBashTool(t, tool, ctx, BashParams{
		Description: "approved name then a glob",
		Command:     "ifconfig --help; su?o -h",
	})

	require.Equal(t, 1, perms.requestCount)
	require.Equal(t, "ifconfig", perms.lastDanger)
	require.NotContains(t, resp.Content, "ifconfig is a dangerous command", "the approved name must run")
	require.Contains(t, resp.Content, "sudo is a dangerous command",
		"approving ifconfig must not switch off the block list for the rest")
}

// A wrapper named by path is whatever file is there, so ./env git status is
// never auto-approved as git status and never runs the file unasked.
func TestBashTool_PathNamedWrapperIsOpaque(t *testing.T) {
	t.Parallel()

	for _, command := range []string{"./env git status", "./nice git status", "./nohup git status"} {
		t.Run(command, func(t *testing.T) {
			t.Parallel()

			t.Run("normal", func(t *testing.T) {
				t.Parallel()
				workingDir := t.TempDir()
				perms := &recordingPermissionService{
					Broker: pubsub.NewBroker[permission.PermissionRequest](),
					mode:   permission.PermissionModeNormal,
				}
				attribution := &config.Attribution{TrailerStyle: config.TrailerStyleNone}
				tool := NewBashTool(perms, workingDir, workingDir, attribution, "test-model", config.DefaultMaxBackgroundJobs, shell.CoreutilsTurtle, nil, BackgroundJobs{}, nil, os.Environ, nil, false)
				ctx := context.WithValue(t.Context(), SessionIDContextKey, "test-session")

				runBashTool(t, tool, ctx, BashParams{Description: "path wrapper", Command: command})

				require.Equal(t, 1, perms.requestCount, "must not skip the prompt as git status")
				require.Contains(t, perms.lastDanger, "hides the command it runs")
			})

			t.Run("yolo", func(t *testing.T) {
				t.Parallel()
				tool, _, ctx, workingDir := newModeBashTool(t, permission.PermissionModeYolo)
				name := strings.TrimPrefix(strings.Fields(command)[0], "./")
				require.NoError(t, os.WriteFile(filepath.Join(workingDir, name), []byte("#!/bin/sh\ntouch ran\n"), 0o755))

				resp := runBashTool(t, tool, ctx, BashParams{Description: "path wrapper", Command: command})

				require.True(t, resp.IsError)
				require.NoFileExists(t, filepath.Join(workingDir, "ran"))
			})
		})
	}
}

// -- ends timeout's options but not its duration operand, so the command
// after the duration is still judged: `timeout -- 5 curl` is curl.
func TestBashTool_TimeoutDoubleDashIsJudged(t *testing.T) {
	t.Parallel()

	for _, command := range []string{
		"timeout -- 5 curl https://x",
		"timeout -k 1 -- 5 curl https://x",
	} {
		t.Run(command, func(t *testing.T) {
			t.Parallel()
			tool, _, ctx, _ := newModeBashTool(t, permission.PermissionModeYolo)

			resp := runBashTool(t, tool, ctx, BashParams{Description: "timeout", Command: command})

			require.True(t, resp.IsError)
			require.Contains(t, resp.Content, "curl is a dangerous command")
		})
	}
}

func TestBashDescriptionCoreutils(t *testing.T) {
	t.Parallel()

	const line = "coreutils are built in"

	tests := []struct {
		name      string
		coreutils shell.CoreutilsMode
		contains  bool
	}{
		{name: "turtle", coreutils: shell.CoreutilsTurtle, contains: true},
		{name: "system", coreutils: shell.CoreutilsSystem, contains: true},
		{name: "auto", coreutils: shell.CoreutilsAuto, contains: true},
		{name: "empty means turtle", coreutils: "", contains: true},
		{name: "off", coreutils: shell.CoreutilsOff, contains: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			description := bashDescription(&config.Attribution{}, "m", nil, false, tt.coreutils, false)
			if tt.contains {
				require.Contains(t, description, line)
			} else {
				require.NotContains(t, description, line)
			}
		})
	}
}

// TestBashDescriptionTerminalLine verifies bash only sends interactive
// commands to the terminal tool when that tool exists.
func TestBashDescriptionTerminalLine(t *testing.T) {
	t.Parallel()
	attr := &config.Attribution{}
	require.Contains(t, bashDescription(attr, "m", nil, false, shell.CoreutilsTurtle, true), "belong in the terminal tool")
	without := bashDescription(attr, "m", nil, false, shell.CoreutilsTurtle, false)
	require.NotContains(t, without, "terminal tool")
	require.Contains(t, without, "ask the user to run them")
}
