package workspace_test

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/client"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/stretchr/testify/require"
)

// TestServer_TellsClientsOfAGPGTouch runs a gpg that waits for a security key
// to be touched through the real server: its workspace's clients are told that
// it waits, also one that connects meanwhile, and that it is over.
func TestServer_TellsClientsOfAGPGTouch(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake gpg is a POSIX sh script")
	}
	xdgIsolate(t)
	rt := newRuntimeServer(t)
	open := func(cwd string) (*client.Client, *proto.Workspace) {
		c := rt.newClient(t, cwd)
		ws, err := c.CreateWorkspace(t.Context(), proto.Workspace{Path: cwd, DataDir: filepath.Join(cwd, "data")})
		require.NoError(t, err)
		return c, ws
	}
	watch := func(c *client.Client, ws *proto.Workspace) <-chan any {
		events, err := c.SubscribeEvents(t.Context(), ws.ID, client.HostTerminals())
		require.NoError(t, err)
		return events
	}
	bin := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(bin, "gpg"), []byte("#!/bin/sh\nuntil [ -e touched ]; do sleep 0.05; done\n"), 0o755))
	t.Setenv("PATH", bin+string(filepath.ListSeparator)+os.Getenv("PATH"))
	cwd := t.TempDir()
	c, ws := open(cwd)
	events := watch(c, ws)
	_, elsewhere := open(t.TempDir())

	var runErr error
	over := make(chan struct{})
	go func() {
		defer close(over)
		_, runErr = rt.srv.Backend().RunShellCommand(t.Context(), ws.ID, proto.ShellCommandRequest{Command: "gpg --sign"})
	}()
	touchKey := func() { require.NoError(t, os.WriteFile(filepath.Join(cwd, "touched"), nil, 0o600)) }
	// Never leave a gpg behind: the tests of the gpg watcher would see it.
	defer func() { touchKey(); <-over }()
	touch := nextEvent[proto.PinentryPromptRequest](t, events)
	require.Equal(t, "touch", touch.Kind)
	require.NotEmpty(t, touch.Prompt)

	later, _ := open(cwd)
	laterEvents := watch(later, ws)
	require.Equal(t, touch, nextEvent[proto.PinentryPromptRequest](t, laterEvents))
	pending, err := rt.srv.Backend().PendingPromptEvents(elsewhere.ID)
	require.NoError(t, err)
	require.Empty(t, pending, "another workspace was told")

	touchKey()
	for _, events := range []<-chan any{events, laterEvents} {
		require.Equal(t, touch.ID, nextEvent[proto.PinentryNotification](t, events).RequestID)
	}
	<-over
	require.NoError(t, runErr)
}

// nextEvent waits for the next event with a payload of type T.
func nextEvent[T any](t *testing.T, events <-chan any) T {
	t.Helper()
	timeout := time.After(10 * time.Second)
	for {
		select {
		case ev, ok := <-events:
			require.True(t, ok, "the stream ended")
			if ev, ok := ev.(pubsub.Event[T]); ok {
				return ev.Payload
			}
		case <-timeout:
			var none T
			require.FailNow(t, "timed out", "no %T came", none)
			return none
		}
	}
}
