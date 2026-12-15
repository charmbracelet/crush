package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/hooks"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/stretchr/testify/require"
)

// errorStreamModel fails the stream with the given error so Run takes
// the provider-error path.
type errorStreamModel struct {
	finishStreamModel
	err error
}

func (m *errorStreamModel) Stream(context.Context, fantasy.Call) (fantasy.StreamResponse, error) {
	return nil, m.err
}

// recordingHooks installs hooks for the given events on the agent that
// append "event [last_assistant_message|error|trigger]" to a log, and
// returns a reader for it.
func recordingHooks(t *testing.T, sa *sessionAgent, events ...string) func() []string {
	t.Helper()
	dir := t.TempDir()
	logPath := filepath.ToSlash(filepath.Join(dir, "hooks.log"))
	record := config.HookConfig{Command: `jq -r '[.hook_event_name, (.last_assistant_message // .error // .trigger // empty)] | join(" ")' >> ` + logPath}
	cfg := make(map[string][]config.HookConfig, len(events))
	for _, ev := range events {
		cfg[ev] = []config.HookConfig{record}
	}
	sa.hooks = hooks.NewRunner(hooks.Static(cfg), dir, dir)
	return func() []string {
		data, _ := os.ReadFile(logPath)
		text := strings.TrimSpace(string(data))
		if text == "" {
			return nil
		}
		return strings.Split(text, "\n")
	}
}

var turnEvents = []string{hooks.EventTurnStart, hooks.EventTurnEnd, hooks.EventInterrupt, hooks.EventStopFailure}

func TestTurnHooks_StartAndEnd(t *testing.T) {
	t.Parallel()
	sa, env := newStreamTestAgent(t)
	read := recordingHooks(t, sa, turnEvents...)

	sess, err := env.sessions.Create(t.Context(), "session")
	require.NoError(t, err)
	_, err = sa.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, Prompt: "hi"})
	require.NoError(t, err)

	require.Equal(t, []string{"TurnStart", "TurnEnd done"}, read())
}

func TestTurnHooks_SubAgentFiresNone(t *testing.T) {
	t.Parallel()
	sa, env := newStreamTestAgent(t)
	read := recordingHooks(t, sa, turnEvents...)

	sess, err := env.sessions.Create(t.Context(), "session")
	require.NoError(t, err)
	_, err = sa.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, Prompt: "hi", NonInteractive: true})
	require.NoError(t, err)

	require.Empty(t, read())
}

func TestTurnHooks_ProviderErrorFiresStopFailureOnly(t *testing.T) {
	t.Parallel()
	env := testEnv(t)
	model := &errorStreamModel{err: errors.New("the provider fell over")}
	sa := testSessionAgent(env, model, model, "system").(*sessionAgent)
	read := recordingHooks(t, sa, turnEvents...)

	sess, err := env.sessions.Create(t.Context(), "session")
	require.NoError(t, err)
	_, err = sa.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, Prompt: "hi"})
	require.Error(t, err)

	lines := read()
	require.Len(t, lines, 2)
	require.Equal(t, "TurnStart", lines[0])
	require.True(t, strings.HasPrefix(lines[1], "StopFailure "), lines[1])
	require.Contains(t, lines[1], "fell over")
}

func TestTurnHooks_CancelFiresInterruptOnly(t *testing.T) {
	t.Parallel()
	env := testEnv(t)
	model := &errorStreamModel{err: context.Canceled}
	sa := testSessionAgent(env, model, model, "system").(*sessionAgent)
	read := recordingHooks(t, sa, turnEvents...)

	sess, err := env.sessions.Create(t.Context(), "session")
	require.NoError(t, err)
	_, err = sa.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, Prompt: "hi"})
	require.ErrorIs(t, err, context.Canceled)

	require.Equal(t, []string{"TurnStart", "Interrupt"}, read())
}

// blockingMessages holds the first assistant Update until gate is closed,
// simulating a turn's final database write blocked on a locked store.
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

func TestTurnHooks_ShutdownFiresInterruptForBusyRunOnce(t *testing.T) {
	originalWait := cancelAllWait
	cancelAllWait = 100 * time.Millisecond
	t.Cleanup(func() { cancelAllWait = originalWait })

	env := testEnv(t)
	model := &errorStreamModel{err: context.Canceled}
	blocked := &blockingMessages{
		Service: env.messages,
		entered: make(chan struct{}),
		gate:    make(chan struct{}),
	}
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(blocked.gate) }) }
	t.Cleanup(release)
	env.messages = blocked
	sa := testSessionAgent(env, model, fastModel{}, "system").(*sessionAgent)
	read := recordingHooks(t, sa, turnEvents...)

	sess, err := env.sessions.Create(t.Context(), "session")
	require.NoError(t, err)

	runDone := make(chan error, 1)
	go func() {
		_, err := sa.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, Prompt: "hi"})
		runDone <- err
	}()
	waitClosed(t, blocked.entered, "the turn's final write")

	// CancelAll gives up while the write is still blocked, the window in
	// which Interrupt used to be skipped.
	sa.CancelAll()
	sa.InterruptBusyRuns()

	require.Equal(t, []string{"TurnStart", "Interrupt"}, read())

	release()
	require.ErrorIs(t, <-runDone, context.Canceled)
	require.Equal(t, []string{"TurnStart", "Interrupt"}, read(),
		"Run must skip its own ending hook once shutdown claimed it")

	sa.InterruptBusyRuns()
	require.Equal(t, []string{"TurnStart", "Interrupt"}, read(),
		"a second shutdown pass must not fire Interrupt again")
	require.False(t, sa.IsBusy())
}

func TestTurnHooks_ShutdownAfterFinishedRunFiresNothing(t *testing.T) {
	t.Parallel()
	sa, env := newStreamTestAgent(t)
	read := recordingHooks(t, sa, turnEvents...)

	sess, err := env.sessions.Create(t.Context(), "session")
	require.NoError(t, err)
	_, err = sa.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, Prompt: "hi"})
	require.NoError(t, err)

	sa.InterruptBusyRuns()
	require.Equal(t, []string{"TurnStart", "TurnEnd done"}, read())
}

func TestTurnHooks_ShutdownDoesNotDuplicateInterrupt(t *testing.T) {
	t.Parallel()
	env := testEnv(t)
	model := &errorStreamModel{err: context.Canceled}
	sa := testSessionAgent(env, model, fastModel{}, "system").(*sessionAgent)
	read := recordingHooks(t, sa, turnEvents...)

	sess, err := env.sessions.Create(t.Context(), "session")
	require.NoError(t, err)
	_, err = sa.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, Prompt: "hi"})
	require.ErrorIs(t, err, context.Canceled)
	require.Equal(t, []string{"TurnStart", "Interrupt"}, read())

	sa.InterruptBusyRuns()
	require.Equal(t, []string{"TurnStart", "Interrupt"}, read())
}

func TestCompactHooks_PreCompactBlocks(t *testing.T) {
	t.Parallel()
	sa, env := newStreamTestAgent(t)
	dir := t.TempDir()
	sa.hooks = hooks.NewRunner(hooks.Static(map[string][]config.HookConfig{
		hooks.EventPreCompact:  {{Command: `jq -e '.trigger == "manual"' >/dev/null || exit 1; echo "not now" >&2; exit 2`}},
		hooks.EventPostCompact: {{Command: `touch ` + filepath.Join(dir, "post")}},
	}), dir, dir)

	sess, err := env.sessions.Create(t.Context(), "session")
	require.NoError(t, err)
	_, err = sa.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, Prompt: "hi"})
	require.NoError(t, err)

	err = sa.Summarize(t.Context(), sess.ID, sa.Model(), "", nil, nil)
	require.ErrorIs(t, err, ErrCompactionBlocked)
	require.Contains(t, err.Error(), "not now")
	require.NoFileExists(t, filepath.Join(dir, "post"))
	require.False(t, sa.HasActiveTurn(sess.ID))
}

func TestCompactHooks_PostCompactFires(t *testing.T) {
	t.Parallel()
	sa, env := newStreamTestAgent(t)
	read := recordingHooks(t, sa, hooks.EventPreCompact, hooks.EventPostCompact)

	sess, err := env.sessions.Create(t.Context(), "session")
	require.NoError(t, err)
	_, err = sa.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, Prompt: "hi"})
	require.NoError(t, err)

	require.NoError(t, sa.Summarize(t.Context(), sess.ID, sa.Model(), "", nil, nil))
	require.Equal(t, []string{"PreCompact manual", "PostCompact manual"}, read())
}
