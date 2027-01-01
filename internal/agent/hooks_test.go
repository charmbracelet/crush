package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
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

// untilCanceledModel streams nothing until its turn is canceled.
type untilCanceledModel struct{ finishStreamModel }

func (*untilCanceledModel) Stream(ctx context.Context, _ fantasy.Call) (fantasy.StreamResponse, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

// slowMessages takes a while to write how a turn ended, whatever the context
// says, like a database that another process has locked.
type slowMessages struct {
	message.Service
	update, flush time.Duration
}

func (s *slowMessages) Update(ctx context.Context, msg message.Message) error {
	if msg.FinishReason() != "" {
		time.Sleep(s.update)
	}
	return s.Service.Update(context.WithoutCancel(ctx), msg)
}

func (s *slowMessages) FlushAll(ctx context.Context) error {
	time.Sleep(s.flush)
	return s.Service.FlushAll(ctx)
}

// sessionLogHook returns a hook that runs script, then logs the event to its
// session's own file in dir, as hooks of several sessions run at once.
func sessionLogHook(dir, script string) []config.HookConfig {
	return []config.HookConfig{{Command: script + `jq -r .hook_event_name >> "` + filepath.ToSlash(dir) + `/$CRUSH_SESSION_ID.log"`}}
}

// sessionLog returns the events [sessionLogHook] logged for a session, in
// order and separated by spaces.
func sessionLog(dir, sessionID string) string {
	data, _ := os.ReadFile(filepath.Join(dir, sessionID+".log"))
	return strings.Join(strings.Fields(string(data)), " ")
}

func TestTurnHooks_CancelAllGivesUp(t *testing.T) {
	t.Parallel()
	// CancelAll polls every 10ms and gives up on the first poll past 5s.
	const givesUp = 5010 * time.Millisecond
	for name, tc := range map[string]struct {
		model          fantasy.LanguageModel
		messages       slowMessages
		sessions       int
		nonInteractive bool
		// interrupt is what the Interrupt hook runs before it logs.
		interrupt string
		// want is what the ending hooks log for each session.
		want string
		// takes is how long CancelAll takes.
		takes time.Duration
	}{
		"blocked final write": {
			model: &untilCanceledModel{}, messages: slowMessages{update: 20 * time.Second}, sessions: 1,
			want: "Interrupt", takes: givesUp,
		},
		"several sessions at once": {
			model: &untilCanceledModel{}, messages: slowMessages{update: 20 * time.Second}, sessions: 3,
			interrupt: "sleep 1.5; ",
			want:      "Interrupt", takes: givesUp + 1500*time.Millisecond,
		},
		"hanging hooks": {
			model: &untilCanceledModel{}, messages: slowMessages{update: 20 * time.Second}, sessions: 3,
			interrupt: "sleep 20; ",
			takes:     givesUp + interruptTimeout,
		},
		"run unwinds meanwhile": {
			model: &untilCanceledModel{}, messages: slowMessages{update: givesUp}, sessions: 8,
			want: "Interrupt", takes: givesUp,
		},
		"run's own hook still running": {
			model: &untilCanceledModel{}, messages: slowMessages{update: 4900 * time.Millisecond}, sessions: 3,
			interrupt: "sleep 1; ",
			want:      "Interrupt", takes: 5900 * time.Millisecond,
		},
		"run's own hook hanging": {
			model: &untilCanceledModel{}, messages: slowMessages{update: 4900 * time.Millisecond}, sessions: 3,
			interrupt: "sleep 20; ",
			takes:     givesUp + interruptTimeout,
		},
		"run ends normally afterwards": {
			model: &finishStreamModel{text: "done"}, messages: slowMessages{update: 20 * time.Second}, sessions: 1,
			want: "Interrupt", takes: givesUp,
		},
		"finished turn still flushing": {
			model: &finishStreamModel{}, messages: slowMessages{flush: 20 * time.Second}, sessions: 1,
			want: "TurnEnd", takes: givesUp + interruptTimeout,
		},
		"subagent": {
			model: &untilCanceledModel{}, messages: slowMessages{update: 20 * time.Second}, sessions: 1,
			nonInteractive: true,
			takes:          givesUp,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				env := testEnv(t)
				tc.messages.Service = env.messages
				env.messages = &tc.messages
				sa := testSessionAgent(env, tc.model, fastModel{}, "system").(*sessionAgent)
				c := &coordinator{mainAgent: sa, dispatched: csync.NewMap[string, *dispatchedAgent]()}
				dir := t.TempDir()
				sa.hooks = hooks.NewRunner(hooks.Static(map[string][]config.HookConfig{
					hooks.EventInterrupt:   sessionLogHook(dir, tc.interrupt),
					hooks.EventTurnEnd:     sessionLogHook(dir, ""),
					hooks.EventStopFailure: sessionLogHook(dir, ""),
				}), dir, dir)

				var ids []string
				var runs sync.WaitGroup
				t.Cleanup(runs.Wait)
				for range tc.sessions {
					sess, err := env.sessions.Create(t.Context(), "session")
					require.NoError(t, err)
					ids = append(ids, sess.ID)
					runs.Go(func() {
						_, _ = sa.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, Prompt: "hi", NonInteractive: tc.nonInteractive})
					})
				}
				synctest.Wait()

				start := time.Now()
				c.CancelAll()
				require.Equal(t, tc.takes, time.Since(start))
				synctest.Wait()             // A run that unwound meanwhile may still log its own.
				if tc.messages.flush == 0 { // Otherwise TurnEnd is still to come.
					for _, id := range ids {
						require.Equal(t, tc.want, sessionLog(dir, id), "logged by the time CancelAll returns")
					}
				}

				runs.Wait()
				c.CancelAll()
				for _, id := range ids {
					require.Equal(t, tc.want, sessionLog(dir, id), "the run and a second CancelAll add nothing")
				}
				require.Zero(t, sa.turnHooks.Len())
			})
		})
	}
}

// A subagent that does not stop either must not hold up the Interrupt.
func TestTurnHooks_InterruptBeforeSubAgentsStop(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		env := testEnv(t)
		env.messages = &slowMessages{Service: env.messages, update: 20 * time.Second}
		sa := testSessionAgent(env, &untilCanceledModel{}, fastModel{}, "system").(*sessionAgent)
		c := &coordinator{mainAgent: sa, dispatched: csync.NewMap[string, *dispatchedAgent]()}
		dir := t.TempDir()
		sa.hooks = hooks.NewRunner(hooks.Static(map[string][]config.HookConfig{
			hooks.EventInterrupt: sessionLogHook(dir, ""),
		}), dir, dir)
		sess, err := env.sessions.Create(t.Context(), "session")
		require.NoError(t, err)
		stuck := newDispatchedAgent("a", accessRead, "child", sess.ID, nil)
		_, _, ok := stuck.claim()
		require.True(t, ok)
		c.dispatched.Set(dispatchKey(sess.ID, "a"), stuck)

		var work sync.WaitGroup
		t.Cleanup(work.Wait)
		work.Go(func() {
			_, _ = sa.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, Prompt: "hi"})
		})
		synctest.Wait()
		start := time.Now()
		var canceled time.Duration
		work.Go(func() {
			c.CancelAll()
			canceled = time.Since(start)
		})
		time.Sleep(6 * time.Second)
		require.Equal(t, "Interrupt", sessionLog(dir, sess.ID))
		work.Wait()
		require.Greater(t, canceled, 10*time.Second, "CancelAll was still waiting for the subagent")
	})
}

// Workspace shutdown cancels the run's context first. A turn that had already
// finished still gets its TurnEnd, which must not hold up quitting either.
func TestTurnHooks_TurnEndOutlivesTheRunContext(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		turnEnd, want string
		// takes is how long the run has left, which a workspace waits for.
		takes time.Duration
	}{
		"finishes": {"sleep 1; ", "TurnEnd", 2 * time.Second},
		"hangs":    {"sleep 20; ", "", time.Second + interruptTimeout},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				env := testEnv(t)
				env.messages = &slowMessages{Service: env.messages, flush: time.Second}
				sa := testSessionAgent(env, &finishStreamModel{text: "done"}, fastModel{}, "system").(*sessionAgent)
				dir := t.TempDir()
				sa.hooks = hooks.NewRunner(hooks.Static(map[string][]config.HookConfig{
					hooks.EventTurnEnd: sessionLogHook(dir, tc.turnEnd),
				}), dir, dir)
				sess, err := env.sessions.Create(t.Context(), "session")
				require.NoError(t, err)

				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				var run sync.WaitGroup
				t.Cleanup(run.Wait)
				run.Go(func() { _, _ = sa.Run(ctx, SessionAgentCall{SessionID: sess.ID, Prompt: "hi"}) })
				synctest.Wait()

				start := time.Now()
				cancel()
				sa.CancelAll()
				require.InDelta(t, tc.takes, time.Since(start), float64(10*time.Millisecond), "CancelAll polls every 10ms")
				run.Wait()
				require.InDelta(t, tc.takes, time.Since(start), float64(10*time.Millisecond))
				require.Equal(t, tc.want, sessionLog(dir, sess.ID))
			})
		})
	}
}

// The session is idle while TurnEnd runs, so the user can switch agents. The
// hook of the one they left must not hold up quitting.
func TestTurnHooks_CancelAllReachesTheAgentSwitchedFrom(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		env := testEnv(t)
		left := testSessionAgent(env, &finishStreamModel{text: "done"}, fastModel{}, "system").(*sessionAgent)
		dir := t.TempDir()
		left.hooks = hooks.NewRunner(hooks.Static(map[string][]config.HookConfig{
			hooks.EventTurnEnd: sessionLogHook(dir, "sleep 20; "),
		}), dir, dir)
		c := &coordinator{
			mainAgent: testSessionAgent(env, fastModel{}, fastModel{}, "system"),
			agents:    map[string]SessionAgent{config.AgentCoder: left},
		}
		c.agents[config.AgentPlan] = c.mainAgent
		c.dispatched = csync.NewMap[string, *dispatchedAgent]()
		sess, err := env.sessions.Create(t.Context(), "session")
		require.NoError(t, err)

		var run sync.WaitGroup
		t.Cleanup(run.Wait)
		run.Go(func() { _, _ = left.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, Prompt: "hi"}) })
		synctest.Wait()
		require.False(t, left.IsBusy())

		start := time.Now()
		c.CancelAll()
		run.Wait()
		require.InDelta(t, interruptTimeout, time.Since(start), float64(10*time.Millisecond))
	})
}

func TestTurnHooks_PanicLeavesNothingToInterrupt(t *testing.T) {
	t.Parallel()
	sa, _, sid, _ := newLeaseTestAgent(t, &scriptedModel{
		turn: func(context.Context) (fantasy.StreamResponse, error) { panic("boom") },
	})
	require.PanicsWithValue(t, "boom", func() {
		_, _ = sa.Run(t.Context(), SessionAgentCall{SessionID: sid, Prompt: "go"})
	})
	require.Zero(t, sa.turnHooks.Len())
}

// A turn that compacts halfway leaves its ending to the turn that goes on.
func TestTurnHooks_ContinuedTurnEndsOnce(t *testing.T) {
	t.Parallel()
	sa, _, sid, _ := newLeaseTestAgent(t, &scriptedModel{turn: once(fullWindowToolCall)})
	read := recordingHooks(t, sa, turnEvents...)
	_, err := sa.Run(t.Context(), SessionAgentCall{SessionID: sid, Prompt: "go"})
	require.NoError(t, err)
	require.Equal(t, []string{"TurnStart", "TurnStart", "TurnEnd done"}, read())
	require.Zero(t, sa.turnHooks.Len())
}

func TestTurnHooks_FailedCompactionFiresStopFailure(t *testing.T) {
	t.Parallel()
	failed := errors.New("no summary")
	sa, _, sid, _ := newLeaseTestAgent(t, &scriptedModel{
		turn:    fullWindowToolCall,
		summary: func(context.Context) (fantasy.StreamResponse, error) { return nil, failed },
	})
	read := recordingHooks(t, sa, turnEvents...)
	_, err := sa.Run(t.Context(), SessionAgentCall{SessionID: sid, Prompt: "go"})
	require.ErrorIs(t, err, failed)
	sa.interruptBusyRuns()
	require.Equal(t, []string{"TurnStart", "StopFailure no summary"}, read())
}

// A turn that starts just as CancelAll gives up is still in its TurnStart
// hook, which nothing cancels anymore.
func TestTurnHooks_InterruptFollowsTurnStart(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		turnStart string
		takes     time.Duration
		want      string
	}{
		"waits for it":     {"sleep 1; ", time.Second, "TurnStart Interrupt"},
		"but not for long": {"sleep 20; ", interruptTimeout, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				dir := t.TempDir()
				sa := NewSessionAgent(SessionAgentOptions{
					Hooks: hooks.NewRunner(hooks.Static(map[string][]config.HookConfig{
						hooks.EventTurnStart: sessionLogHook(dir, tc.turnStart),
						hooks.EventInterrupt: sessionLogHook(dir, ""),
					}), dir, dir),
				}).(*sessionAgent)
				turn := newTurnHook(SessionAgentCall{SessionID: "s"})
				var starting sync.WaitGroup
				t.Cleanup(starting.Wait)
				starting.Go(func() { sa.startTurnHook(context.Background(), turn) })
				synctest.Wait()

				start := time.Now()
				sa.interruptBusyRuns()
				require.Equal(t, tc.takes, time.Since(start))
				require.Equal(t, tc.want, sessionLog(dir, "s"))

				starting.Wait()
				require.Equal(t, tc.want == "", turn.claim(), "a hook that did not fire is left to the turn")
			})
		})
	}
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
