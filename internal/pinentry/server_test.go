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
	var socketPath string
	for _, kv := range GitWrapperEnv() {
		if v, ok := strings.CutPrefix(kv, "CRUSH_PINENTRY_SOCK="); ok {
			socketPath = v
		}
	}
	require.NotEmpty(t, socketPath)

	// Answer prompts from the default service, as the TUI would.
	prompts := DefaultPrompts()
	sub := prompts.Subscribe(ctx)
	answered := make(chan string, 1)
	go func() {
		ev := <-sub
		require.Equal(t, "GPG is waiting", ev.Payload.Prompt)
		require.True(t, prompts.Respond(ev.Payload.ID, "socket-secret"))
		close(answered)
	}()

	// The git wrapper subcommand fetches the credential over the socket.
	secret, err := AskCredentialOverSocket(ctx, socketPath, PromptRequest{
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
	_, err = AskCredentialOverSocket(ctx, socketPath, PromptRequest{
		Prompt: "GPG is waiting",
	})
	require.ErrorIs(t, err, ErrCancelled)

	// A wrapper that hangs up (its GPG command was cancelled) drops the
	// prompt, so the stale dialog is dismissed and the next can open.
	notifs := prompts.SubscribeNotifications(ctx)
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", socketPath)
	require.NoError(t, err)
	require.NoError(t, json.NewEncoder(conn).Encode(socketRequest{Request: PromptRequest{ID: "gone"}}))
	require.Equal(t, "gone", (<-sub).Payload.ID)
	require.NoError(t, conn.Close())
	require.Equal(t, "gone", (<-notifs).Payload.RequestID)

	cleanup()
	require.False(t, IntegrationEnabled(), "cleanup disables integration")
	require.NoFileExists(t, socketPath, "socket is removed on cleanup")
}

func TestSocketCacheReusesAndForgetsCredentials(t *testing.T) {
	// Not parallel: StartIntegration is process-global, and this test
	// needs its own cache-enabled configuration to win the race with
	// the round-trip test.
	if runtime.GOOS == "windows" {
		t.Skip("socket wrapper uses a POSIX sh script")
	}

	ctx := context.Background()
	cleanup, err := StartIntegration(ctx, os.Args[0], time.Minute)
	require.NoError(t, err)
	defer func() {
		cleanup()
		DisableIntegration()
	}()

	var socketPath string
	for _, kv := range GitWrapperEnv() {
		if v, ok := strings.CutPrefix(kv, "CRUSH_PINENTRY_SOCK="); ok {
			socketPath = v
		}
	}
	require.NotEmpty(t, socketPath)

	prompts := DefaultPrompts()
	sub := prompts.Subscribe(ctx)
	req := PromptRequest{
		Prompt: "GPG is waiting",
		Kind:   KindPassphrase,
		Key:    Key{Fingerprint: "ABC123"},
	}

	// First ask prompts and the answer is stored.
	answered := make(chan string, 1)
	go func() {
		ev := <-sub
		require.True(t, prompts.Respond(ev.Payload.ID, "first-secret"))
		close(answered)
	}()
	secret, err := AskCredentialOverSocket(ctx, socketPath, req)
	require.NoError(t, err)
	require.Equal(t, "first-secret", secret)
	<-answered

	// A second ask for the same key is served from the cache without a
	// prompt.
	secret, err = AskCredentialOverSocket(ctx, socketPath, req)
	require.NoError(t, err)
	require.Equal(t, "first-secret", secret)
	select {
	case ev := <-sub:
		t.Fatalf("unexpected prompt for cached credential: %+v", ev.Payload)
	default:
	}

	// A different key still prompts.
	go func() {
		ev := <-sub
		require.Equal(t, "DEF456", ev.Payload.Key.Fingerprint)
		require.True(t, prompts.Respond(ev.Payload.ID, "other-secret"))
	}()
	other := req
	other.Key = Key{Fingerprint: "DEF456"}
	secret, err = AskCredentialOverSocket(ctx, socketPath, other)
	require.NoError(t, err)
	require.Equal(t, "other-secret", secret)

	// A retry (the wrapper reports the earlier value was rejected)
	// forgets the stale entry and prompts again; the new answer
	// replaces the cache.
	retry := req
	retry.RetryCount = 1
	go func() {
		ev := <-sub
		require.Equal(t, 1, ev.Payload.RetryCount)
		require.True(t, prompts.Respond(ev.Payload.ID, "second-secret"))
	}()
	secret, err = AskCredentialOverSocket(ctx, socketPath, retry)
	require.NoError(t, err)
	require.Equal(t, "second-secret", secret)

	// The replacement is now served from the cache.
	secret, err = AskCredentialOverSocket(ctx, socketPath, req)
	require.NoError(t, err)
	require.Equal(t, "second-secret", secret)

	// A request with no key identity is never cached: the credential
	// cannot be tied to a specific key, so every ask re-prompts.
	noKey := req
	noKey.Key = Key{}
	go func() {
		ev := <-sub
		require.Empty(t, ev.Payload.Key.Fingerprint)
		require.True(t, prompts.Respond(ev.Payload.ID, "anon-secret"))
	}()
	secret, err = AskCredentialOverSocket(ctx, socketPath, noKey)
	require.NoError(t, err)
	require.Equal(t, "anon-secret", secret)
	go func() {
		ev := <-sub
		require.True(t, prompts.Respond(ev.Payload.ID, "anon-secret-2"))
	}()
	secret, err = AskCredentialOverSocket(ctx, socketPath, noKey)
	require.NoError(t, err)
	require.Equal(t, "anon-secret-2", secret)
}
