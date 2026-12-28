package backend

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/agent"
	"github.com/charmbracelet/crush/internal/app"
	"github.com/charmbracelet/crush/internal/db"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// insertShellWorkspace installs a synthetic workspace backed by a real
// database, with the given coordinator (or none).
func insertShellWorkspace(t *testing.T, b *Backend, coord agent.Coordinator) *Workspace {
	t.Helper()

	conn, err := db.Connect(t.Context(), t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { conn.Close() })

	q := db.New(conn)
	ws := &Workspace{
		ID:           uuid.New().String(),
		Path:         t.TempDir(),
		resolvedPath: t.TempDir(),
		clients:      make(map[string]*clientState),
		shutdownFn:   func() {},
	}
	ws.App = app.NewForTest(t.Context())
	t.Cleanup(ws.ShutdownForTest)
	ws.Sessions = session.NewService(q, conn)
	ws.Messages = message.NewService(q)
	ws.AgentCoordinator = coord
	ws.ctx, ws.cancel = context.WithCancel(b.ctx)
	InsertWorkspaceForTest(b, ws)
	return ws
}

func TestRunShellCommand_SkipsPersistenceForMissingSession(t *testing.T) {
	t.Parallel()

	b, _ := newTestBackend(t)
	ws := insertShellWorkspace(t, b, nil)

	missingSessionID := uuid.New().String()
	resp, err := b.RunShellCommand(t.Context(), ws.ID, proto.ShellCommandRequest{
		SessionID: missingSessionID,
		Command:   "echo hello",
	})
	require.NoError(t, err)
	require.Equal(t, "hello\n", resp.Output)
	require.Zero(t, resp.ExitCode)

	stored, err := ws.Messages.List(t.Context(), missingSessionID)
	require.NoError(t, err)
	require.Empty(t, stored)
}

// A '!' command runs with the environment of the client that opened the
// workspace, such as its SSH agent socket.
func TestRunShellCommand_UsesClientEnv(t *testing.T) {
	t.Parallel()

	b, _ := newTestBackend(t)
	ws := insertShellWorkspace(t, b, nil)
	ws.Env = []string{"CRUSH_TEST_CLIENT_VAR=client"}

	resp, err := b.RunShellCommand(t.Context(), ws.ID, proto.ShellCommandRequest{
		Command: `echo "$CRUSH_TEST_CLIENT_VAR"`,
	})
	require.NoError(t, err)
	require.Equal(t, "client\n", resp.Output)
}

// A client that sent its full environment gets it for the '!' commands typed
// in it, whichever client opened the workspace.
func TestRunShellCommand_UsesTheEnvOfTheClientItIsFor(t *testing.T) {
	t.Setenv("CRUSH_TEST_CLIENT_VAR", "server")

	b, _ := newTestBackend(t)
	ws := insertShellWorkspace(t, b, nil)
	first, second, remote := newClientID(t), newClientID(t), newClientID(t)
	b.registerClient(ws, first, "CRUSH_TEST_CLIENT_VAR=first")
	b.registerClient(ws, second, "CRUSH_TEST_CLIENT_VAR=second")
	b.registerClient(ws, remote)

	for clientID, want := range map[string]string{first: "first", second: "second", remote: "server"} {
		resp, err := b.RunShellCommand(t.Context(), ws.ID, proto.ShellCommandRequest{
			ClientID: clientID,
			Command:  `echo "$CRUSH_TEST_CLIENT_VAR"`,
		})
		require.NoError(t, err)
		require.Equal(t, want+"\n", resp.Output)
	}
}

// The viewers of a session see what a '!' command prints while it runs. That
// changes nothing about its result, also when it is cancelled.
func TestRunShellCommand_SendsItsOutputAsItRuns(t *testing.T) {
	t.Parallel()

	for name, tt := range map[string]struct {
		cancel bool
		output string
	}{
		"finished":  {output: "one\nthree\n\ntwo\n"},
		"cancelled": {cancel: true, output: "one\n\ntwo\n"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			b, _ := newTestBackend(t)
			ws := insertShellWorkspace(t, b, nil)
			sess, err := ws.Sessions.Create(t.Context(), "New Session")
			require.NoError(t, err)
			events, err := b.SubscribeEvents(t.Context(), ws.ID)
			require.NoError(t, err)

			release := filepath.Join(t.TempDir(), "release")
			command := "echo one; echo two >&2; until [ -e " + shellQuote(release) + " ]; do sleep 0.05; done; echo three"
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan proto.ShellCommandResponse, 1)
			go func() {
				resp, err := b.RunShellCommand(ctx, ws.ID, proto.ShellCommandRequest{SessionID: sess.ID, RunID: "run", Command: command})
				if err != nil {
					resp.Output = "error: " + err.Error()
				}
				done <- resp
			}()

			// It waits for the release, so this can only come while it runs.
			want := proto.ShellProgress{SessionID: sess.ID, RunID: "run", Command: command, Output: "one\ntwo"}
			timeout := time.After(10 * time.Second)
			for got := (proto.ShellProgress{}); got != want; {
				select {
				case ev := <-events:
					if progress, ok := ev.Payload.(pubsub.Event[proto.ShellProgress]); ok {
						got = progress.Payload
					}
				case <-timeout:
					t.Fatalf("the output never came while the command ran; last: %+v", got)
				}
			}

			if tt.cancel {
				cancel()
			} else {
				require.NoError(t, os.WriteFile(release, nil, 0o600))
			}
			var resp proto.ShellCommandResponse
			select {
			case resp = <-done:
			case <-time.After(10 * time.Second):
				t.Fatal("the command never returned")
			}
			require.Equal(t, tt.output, resp.Output)
			require.Equal(t, tt.cancel, resp.ExitCode != 0)

			stored, err := ws.Messages.List(t.Context(), sess.ID)
			require.NoError(t, err)
			require.Len(t, stored, 1)
			require.Equal(t, []message.ShellCommand{{Command: command, Output: tt.output, ExitCode: resp.ExitCode}}, stored[0].ShellCommands())
		})
	}
}

// What a '!' command prints goes to every client that views the session, so a
// secret in it is hidden from them, as in the stored message.
func TestRunShellCommand_HidesSecretsAsItRuns(t *testing.T) {
	t.Parallel()

	b, _ := newTestBackend(t)
	ws := insertShellWorkspace(t, b, nil)
	sess, err := ws.Sessions.Create(t.Context(), "New Session")
	require.NoError(t, err)
	events, err := b.SubscribeEvents(t.Context(), ws.ID)
	require.NoError(t, err)

	secret := "ghp_" + strings.Repeat("a1B2", 9)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = b.RunShellCommand(ctx, ws.ID, proto.ShellCommandRequest{SessionID: sess.ID, Command: "echo token " + secret + "; sleep 30"})
	}()
	defer func() { cancel(); <-done }()
	for timeout := time.After(10 * time.Second); ; {
		select {
		case ev := <-events:
			if progress, ok := ev.Payload.(pubsub.Event[proto.ShellProgress]); ok {
				require.Contains(t, progress.Payload.Output, "token ")
				require.NotContains(t, progress.Payload.Command+progress.Payload.Output, secret)
				return
			}
		case <-timeout:
			t.Fatal("the output never came while the command ran")
		}
	}
}

// titleCoordinator reports the titles it is asked to generate on titles,
// once release is closed. Any other call panics.
type titleCoordinator struct {
	agent.Coordinator
	release chan struct{}
	titles  chan [2]string
}

func (c *titleCoordinator) GenerateTitle(_ context.Context, sessionID, prompt string) {
	<-c.release
	c.titles <- [2]string{sessionID, prompt}
}

// A '!' command that starts a session titles it, as it does in local mode,
// without holding back the command's output until the title is done.
func TestRunShellCommand_TitlesTheSessionItStarted(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		first     bool
		noAgent   bool
		wantTitle bool
	}{
		{name: "first message", first: true, wantTitle: true},
		{name: "later message"},
		{name: "no agent", first: true, noAgent: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			coord := &titleCoordinator{
				release: make(chan struct{}),
				titles:  make(chan [2]string, 1),
			}
			var c agent.Coordinator = coord
			if tt.noAgent {
				c = nil
			}
			b, _ := newTestBackend(t)
			ws := insertShellWorkspace(t, b, c)
			sess, err := ws.Sessions.Create(t.Context(), "New Session")
			require.NoError(t, err)

			// The output must come back while the title is still being
			// generated.
			type result struct {
				resp proto.ShellCommandResponse
				err  error
			}
			done := make(chan result, 1)
			go func() {
				resp, err := b.RunShellCommand(t.Context(), ws.ID, proto.ShellCommandRequest{
					SessionID:      sess.ID,
					Command:        "echo hello",
					IsFirstMessage: tt.first,
				})
				done <- result{resp, err}
			}()
			select {
			case r := <-done:
				require.NoError(t, r.err)
				require.Equal(t, "hello\n", r.resp.Output)
			case <-time.After(5 * time.Second):
				close(coord.release)
				t.Fatal("the output waited for the title")
			}
			close(coord.release)

			if !tt.wantTitle {
				select {
				case got := <-coord.titles:
					t.Fatalf("unexpected title request %v", got)
				case <-time.After(100 * time.Millisecond):
				}
				return
			}
			select {
			case got := <-coord.titles:
				require.Equal(t, [2]string{sess.ID, "$ echo hello"}, got)
			case <-time.After(5 * time.Second):
				t.Fatal("the session was never titled")
			}
		})
	}
}

// TestRunShellCommand_ShutdownWaitsAndRecords guards a '!' command running
// while its workspace shuts down: the database used to be closed under it,
// losing its record, and the client got an empty exit-1 result as if the
// command had failed.
func TestRunShellCommand_ShutdownWaitsAndRecords(t *testing.T) {
	t.Parallel()

	b, _ := newTestBackend(t)
	ws := insertShellWorkspace(t, b, nil)
	// The synthetic workspace cannot run the app cleanup, so shut down
	// only its runs; the database must still be usable afterwards.
	ws.shutdownFn = ws.stopRuns
	sess, err := ws.Sessions.Create(t.Context(), "New Session")
	require.NoError(t, err)

	marker := filepath.Join(t.TempDir(), "started")
	done := make(chan error, 1)
	go func() {
		_, err := b.RunShellCommand(t.Context(), ws.ID, proto.ShellCommandRequest{
			SessionID: sess.ID,
			Command:   "touch " + shellQuote(marker) + " && sleep 30",
		})
		done <- err
	}()
	require.Eventually(t, func() bool {
		_, err := os.Stat(marker)
		return err == nil
	}, 5*time.Second, 10*time.Millisecond, "the command never started")

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	require.NoError(t, b.ShutdownWorkspaces(ctx))

	// The record is written before the run ticket is released, so it must exist the moment shutdown returns.
	stored, err := ws.Messages.List(t.Context(), sess.ID)
	require.NoError(t, err)
	require.Len(t, stored, 1, "the workspace shut down without waiting for the command to be recorded")

	select {
	case err := <-done:
		require.ErrorIs(t, err, ErrServerShuttingDown)
	case <-time.After(5 * time.Second):
		t.Fatal("the interrupted command never returned")
	}
}

// shellQuote single-quotes s for the shell.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// teardownOnCreate starts workspace teardown as soon as a message is recorded.
type teardownOnCreate struct {
	message.Service
	cancel context.CancelFunc
}

func (s teardownOnCreate) Create(ctx context.Context, sessionID string, params message.CreateMessageParams) (message.Message, error) {
	msg, err := s.Service.Create(ctx, sessionID, params)
	s.cancel()
	return msg, err
}

// TestRunShellCommand_FinishedBeforeTeardownKeepsResult guards discarding
// the result of a '!' command that finished and was recorded just before
// its workspace began tearing down.
func TestRunShellCommand_FinishedBeforeTeardownKeepsResult(t *testing.T) {
	t.Parallel()

	b, _ := newTestBackend(t)
	ws := insertShellWorkspace(t, b, nil)
	sess, err := ws.Sessions.Create(t.Context(), "New Session")
	require.NoError(t, err)
	ws.Messages = teardownOnCreate{Service: ws.Messages, cancel: ws.cancel}

	rsp, err := b.RunShellCommand(t.Context(), ws.ID, proto.ShellCommandRequest{
		SessionID: sess.ID,
		Command:   "echo done",
	})
	require.NoError(t, err)
	require.Contains(t, rsp.Output, "done")
	require.Error(t, ws.ctx.Err(), "teardown must have begun before the command returned")
}
