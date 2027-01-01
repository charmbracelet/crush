package backend

import (
	"context"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/app"
	"github.com/charmbracelet/crush/internal/credprompt"
	"github.com/charmbracelet/crush/internal/pinentry"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/sshaskpass"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// addCredentialTestWorkspace adds a workspace backed by a minimal
// in-process app to b.
func addCredentialTestWorkspace(t *testing.T, b *Backend) *Workspace {
	t.Helper()
	a := app.NewForTest(t.Context())
	t.Cleanup(a.ShutdownForTest)
	ws := &Workspace{ID: uuid.New().String(), Path: t.TempDir(), App: a}
	InsertWorkspaceForTest(b, ws)
	return ws
}

// attachTUI attaches an event stream from a TUI client to ws.
func attachTUI(t *testing.T, b *Backend, ws *Workspace) {
	t.Helper()
	cid := uuid.New().String()
	require.NoError(t, b.AttachClient(ws.ID, cid))
	b.AttachTerminalHost(ws.ID, cid)
}

// nextSSHPrompt waits for an ssh prompt on events, or reports none
// within wait.
func nextSSHPrompt(events <-chan pubsub.Event[tea.Msg], wait time.Duration) (sshaskpass.PromptRequest, bool) {
	timer := time.NewTimer(wait)
	defer timer.Stop()
	for {
		select {
		case ev := <-events:
			if p, ok := ev.Payload.(pubsub.Event[sshaskpass.PromptRequest]); ok {
				return p.Payload, true
			}
		case <-timer.C:
			return sshaskpass.PromptRequest{}, false
		}
	}
}

// TestCredentialPromptsStayInTheirWorkspace guards against an ssh prompt
// raised by a command of one workspace reaching, or being answered by,
// the clients of another.
func TestCredentialPromptsStayInTheirWorkspace(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("askpass wrapper uses a POSIX sh script")
	}
	ctx := t.Context()
	b := New(ctx, nil, "", nil)
	wsA, wsB := addCredentialTestWorkspace(t, b), addCredentialTestWorkspace(t, b)
	attachTUI(t, b, wsA)
	attachTUI(t, b, wsB)
	eventsA, err := b.SubscribeEvents(ctx, wsA.ID)
	require.NoError(t, err)
	eventsB, err := b.SubscribeEvents(ctx, wsB.ID)
	require.NoError(t, err)

	cleanup, err := sshaskpass.StartIntegration(ctx, os.Args[0])
	require.NoError(t, err)
	t.Cleanup(cleanup)
	var socketPath, scopeA string
	for _, kv := range sshaskpass.AskpassEnv() {
		if v, ok := strings.CutPrefix(kv, "CRUSH_SSH_SOCK="); ok {
			socketPath = v
		}
	}
	for _, kv := range wsA.ShellEnv() {
		if v, ok := strings.CutPrefix(kv, credprompt.ScopeEnv+"="); ok {
			scopeA = v
		}
	}
	require.NotEmpty(t, socketPath)
	require.NotEmpty(t, scopeA)

	// The askpass wrapper of a command workspace A ran asks for a
	// password.
	secret := make(chan string, 1)
	go func() {
		s, err := sshaskpass.AskCredentialOverSocket(ctx, socketPath, scopeA, sshaskpass.PromptRequest{Prompt: "user@host's password: "})
		if err != nil {
			s = "error: " + err.Error()
		}
		secret <- s
	}()

	req, ok := nextSSHPrompt(eventsA, 10*time.Second)
	require.True(t, ok, "workspace A never got its prompt")
	_, leaked := nextSSHPrompt(eventsB, 200*time.Millisecond)
	require.False(t, leaked, "workspace B got workspace A's prompt")

	pendingB, err := b.PendingPromptEvents(wsB.ID)
	require.NoError(t, err)
	require.Empty(t, pendingB)
	pendingA, err := b.PendingPromptEvents(wsA.ID)
	require.NoError(t, err)
	require.Len(t, pendingA, 1, "a reconnecting client of A is shown the prompt")

	// Workspace B's client cannot answer or cancel it.
	resolved, err := b.AnswerSSH(wsB.ID, proto.SSHAnswer{RequestID: req.ID, Secret: "stolen"})
	require.NoError(t, err)
	require.False(t, resolved)
	cancelled, err := b.CancelSSH(wsB.ID, proto.SSHCancel{RequestID: req.ID})
	require.NoError(t, err)
	require.False(t, cancelled)

	resolved, err = b.AnswerSSH(wsA.ID, proto.SSHAnswer{RequestID: req.ID, Secret: "s3cret"})
	require.NoError(t, err)
	require.True(t, resolved)
	select {
	case got := <-secret:
		require.Equal(t, "s3cret", got)
	case <-time.After(10 * time.Second):
		t.Fatal("the answer never reached the askpass wrapper")
	}
}

// TestCredentialPromptsNeedAttachedTUI guards against ssh and gpg
// waiting out the whole request timeout when no client that can answer
// them is attached: the app's own event forwarding must not count.
func TestCredentialPromptsNeedAttachedTUI(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	b := New(ctx, nil, "", nil)
	ws := addCredentialTestWorkspace(t, b)

	noPrompter := func() {
		t.Helper()
		// Bounded, so a prompt that waits fails instead of hanging.
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		_, err := ws.SSHPrompts.Prompt(ctx, sshaskpass.PromptRequest{Prompt: "password: "})
		require.ErrorIs(t, err, sshaskpass.ErrNoPrompter)
		_, err = ws.PinentryPrompts.Prompt(ctx, pinentry.PromptRequest{Prompt: "Unlock"})
		require.ErrorIs(t, err, pinentry.ErrNoPrompter)
	}

	// No client at all, as on a headless server.
	noPrompter()

	// A client that cannot show the prompts, such as `crush run`.
	require.NoError(t, b.AttachClient(ws.ID, uuid.New().String()))
	noPrompter()

	// An editor that signs in to MCP servers is only asked for that.
	const thread = "sign-in-only-thread"
	editor := uuid.New().String()
	require.NoError(t, b.AttachClient(ws.ID, editor))
	require.NoError(t, b.SetSessionHost(ws.ID, thread, editor, []string{string(tools.HostSignIn)}))
	t.Cleanup(func() { tools.SetHost(thread, nil) })
	noPrompter()
	_, asks := ws.signInSession(context.WithValue(ctx, tools.SessionIDContextKey, thread))
	require.True(t, asks)
	_, asks = ws.signInSession(context.WithValue(ctx, tools.SessionIDContextKey, "another-thread"))
	require.False(t, asks)

	// A TUI can.
	attachTUI(t, b, ws)
	events, err := b.SubscribeEvents(ctx, ws.ID)
	require.NoError(t, err)
	promptCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := ws.SSHPrompts.Prompt(promptCtx, sshaskpass.PromptRequest{Prompt: "password: "})
		done <- err
	}()
	_, ok := nextSSHPrompt(events, 10*time.Second)
	require.True(t, ok, "the prompt never reached the attached TUI")
	cancel()
	require.ErrorIs(t, <-done, context.Canceled)
}
