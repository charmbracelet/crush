package pinentry

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/credprompt"
	"github.com/stretchr/testify/require"
)

func TestStartIntegrationAndSocketRoundTrip(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("socket wrapper uses a POSIX sh script")
	}

	ctx := context.Background()

	cleanup, err := StartIntegration(ctx, os.Args[0], 0)
	require.NoError(t, err)
	defer func() {
		cleanup()
		DisableIntegration()
	}()
	require.True(t, IntegrationEnabled())

	// The socket path is exported to spawned git processes via
	// GitWrapperEnv.
	socketPath := wrapperSocket(t)

	// Answer prompts from the scope's service, as the TUI would.
	prompts := NewPrompts()
	defer RegisterScope("server-test", prompts)()
	sub := prompts.Subscribe(ctx)
	answered := make(chan string, 1)
	go func() {
		ev := <-sub
		require.Equal(t, "GPG is waiting", ev.Payload.Prompt)
		require.True(t, prompts.Respond(ev.Payload.ID, "socket-secret"))
		close(answered)
	}()

	// The git wrapper subcommand fetches the credential over the socket.
	secret, err := AskCredentialOverSocket(ctx, socketPath, "server-test", PromptRequest{
		Prompt: "GPG is waiting",
		Kind:   KindPassphrase,
	})
	require.NoError(t, err)
	require.Equal(t, "socket-secret", secret)
	<-answered

	// Cancellation round-trips as ErrCancelled.
	go func() {
		ev := <-sub
		require.True(t, prompts.Cancel(ev.Payload.ID))
	}()
	_, err = AskCredentialOverSocket(ctx, socketPath, "server-test", PromptRequest{
		Prompt: "GPG is waiting",
	})
	require.ErrorIs(t, err, ErrCancelled)

	// A wrapper that hangs up (its GPG command was cancelled) drops the
	// prompt, so the stale dialog is dismissed and the next can open.
	notifs := prompts.SubscribeNotifications(ctx)
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", socketPath)
	require.NoError(t, err)
	require.NoError(t, json.NewEncoder(conn).Encode(socketRequest{Request: PromptRequest{ID: "gone"}, Scope: "server-test"}))
	require.Equal(t, "gone", (<-sub).Payload.ID)
	require.NoError(t, conn.Close())
	require.Equal(t, "gone", (<-notifs).Payload.RequestID)

	cleanup()
	require.False(t, IntegrationEnabled(), "cleanup disables integration")
	require.NoFileExists(t, socketPath, "socket is removed on cleanup")
}

func TestGitWrapperSharesHostCache(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("socket wrapper uses a POSIX sh script")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cleanup, err := StartIntegration(ctx, os.Args[0], time.Minute)
	require.NoError(t, err)
	defer func() {
		cleanup()
		DisableIntegration()
	}()
	for _, kv := range GitWrapperEnv() {
		if k, v, ok := strings.Cut(kv, "="); ok && strings.HasPrefix(k, "CRUSH_") {
			t.Setenv(k, v)
		}
	}
	// Answer the scope's prompts, as the TUI would; the wrapper's gpg
	// command carries the scope in its environment.
	const scope = "wrapper-cache-test"
	t.Setenv(credprompt.ScopeEnv, scope)
	gpg := writeFakeGPG(t)
	prompts := NewPrompts()
	defer RegisterScope(scope, prompts)()
	sub := prompts.Subscribe(ctx)
	answer := func(secrets ...string) {
		for _, s := range secrets {
			ev := <-sub
			prompts.Respond(ev.Payload.ID, s)
		}
	}
	sign := func() error {
		r := WrapperRunner()
		r.GPGPath = gpg
		return r.Run(ctx, testOptions("locked", "data"))
	}

	// Git runs a fresh wrapper per signature; only the accepted answer
	// is cached on the host, and it outlives the wrapper.
	go answer("wrong", "secret")
	require.NoError(t, sign())
	require.NoError(t, sign(), "the second signature is served from the host cache")

	// The in-process runner reads the same cache.
	inProcess := DefaultRunner()
	inProcess.GPGPath = gpg
	require.NoError(t, inProcess.Run(ctx, testOptions("locked", "data")))

	// A cached secret GPG rejects is forgotten over the socket, so a
	// cancelled re-prompt leaves nothing to replay.
	key := scopedCacheKey(scope, PromptRequest{Kind: KindPassphrase, Key: Key{KeyID: "ABC123"}}.cacheKey())
	hostCache().set(ctx, key, "stale")
	go func() {
		ev := <-sub
		prompts.Cancel(ev.Payload.ID)
	}()
	require.ErrorIs(t, sign(), ErrCancelled)
	_, ok := hostCache().get(key)
	require.False(t, ok)

	select {
	case ev := <-sub:
		t.Fatalf("unexpected prompt: %+v", ev.Payload)
	default:
	}
}

func TestOlderHostGetsNoCacheOps(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("socket wrapper uses a POSIX sh script")
	}
	cleanup, err := StartIntegration(context.Background(), os.Args[0], 0)
	require.NoError(t, err)
	defer func() {
		cleanup()
		DisableIntegration()
	}()
	require.NotContains(t, strings.Join(GitWrapperEnv(), " "), envCache, "a cacheless host advertises no cache")

	t.Setenv(envSocket, wrapperSocket(t))
	t.Setenv(envCache, "")
	require.Nil(t, WrapperRunner().store)
}

func TestUnknownSocketOp(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("socket wrapper uses a POSIX sh script")
	}
	cleanup, err := StartIntegration(context.Background(), os.Args[0], 0)
	require.NoError(t, err)
	defer func() {
		cleanup()
		DisableIntegration()
	}()
	_, err = roundTrip(context.Background(), wrapperSocket(t), socketRequest{Op: "get", Key: "passphrase:ABC123"})
	require.ErrorContains(t, err, "unknown socket op")
}

func wrapperSocket(t *testing.T) string {
	t.Helper()
	for _, kv := range GitWrapperEnv() {
		if v, ok := strings.CutPrefix(kv, envSocket+"="); ok {
			return v
		}
	}
	t.Fatal("no CRUSH_PINENTRY_SOCK in the wrapper env")
	return ""
}
