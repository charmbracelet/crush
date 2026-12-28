package pinentry

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/credprompt"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/stretchr/testify/require"
)

// touchGPG installs a gpg that has its credential and then waits, saying
// nothing, until the key is touched.
func touchGPG(t *testing.T) (path string, touch func()) {
	t.Helper()
	dir := t.TempDir()
	path, touched := filepath.Join(dir, "gpg"), filepath.Join(dir, "touched")
	require.NoError(t, os.WriteFile(path, []byte(`#!/bin/sh
echo "[GNUPG:] KEY_CONSIDERED 0995DB5DE156832F8E063193C2E661E4E4BA9F53 2" >&2
until [ -e "`+touched+`" ]; do sleep 0.05; done
`), 0o755))
	return path, func() { require.NoError(t, os.WriteFile(touched, nil, 0o600)) }
}

func next[T any](t *testing.T, ch <-chan pubsub.Event[T], what string) T {
	t.Helper()
	select {
	case ev := <-ch:
		return ev.Payload
	case <-time.After(10 * time.Second):
		t.Fatal(what)
		panic("unreachable")
	}
}

// TestTouchIsShownWhileGPGWaits checks that a gpg waiting for a touch, run by
// Crush's shell or by git through the wrapper, is shown until it is over, to
// the app that ran it and no other.
func TestTouchIsShownWhileGPGWaits(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake gpg is a POSIX sh script")
	}
	cleanup, err := StartIntegration(t.Context(), os.Args[0], 0)
	require.NoError(t, err)
	defer func() {
		cleanup()
		DisableIntegration()
	}()
	for _, kv := range GitWrapperEnv(nil) {
		if k, v, ok := strings.Cut(kv, "="); ok && strings.HasPrefix(k, "CRUSH_") {
			t.Setenv(k, v)
		}
	}
	prompts, others := NewPrompts(), NewPrompts()
	defer RegisterScope("touch-test", prompts)()
	defer RegisterScope("touch-test-other", others)()
	_ = others.Subscribe(t.Context())
	requests, ends := prompts.Subscribe(t.Context()), prompts.SubscribeNotifications(t.Context())
	// Nobody is there to see it at first.
	var attached atomic.Bool
	prompts.SetCanAnswer(attached.Load)

	for name, runner := range map[string]*Runner{"the shell": DefaultRunner(), "git": WrapperRunner()} {
		t.Run(name, func(t *testing.T) {
			attached.Store(false)
			gpg, touch := touchGPG(t)
			var runErr error
			over := make(chan struct{})
			go func() {
				defer close(over)
				runErr = runner.Run(t.Context(), RunOptions{
					Args: []string{gpg, "--sign"},
					Env:  append(os.Environ(), credprompt.ScopeEnv+"=touch-test"),
				})
			}()
			// Never leave a gpg behind: the watcher's tests would see it.
			defer func() { touch(); <-over }()
			time.Sleep(defaultTouchGrace + 200*time.Millisecond)
			require.Empty(t, prompts.Pending())

			attached.Store(true)
			req := next(t, requests, "a client that came while gpg waited was not told")
			require.Equal(t, KindTouch, req.Kind)
			require.Equal(t, "0995DB5DE156832F8E063193C2E661E4E4BA9F53", req.Key.Fingerprint)
			require.Equal(t, []PromptRequest{req}, prompts.Pending(), "it is there for clients still to come")
			require.Empty(t, others.Pending())

			touch()
			<-over
			require.NoError(t, runErr)
			require.Equal(t, req.ID, next(t, ends, "nobody was told the touch is over").RequestID)
			require.Empty(t, prompts.Pending())
		})
	}
}
