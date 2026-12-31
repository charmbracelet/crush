package backend

import (
	"context"
	"errors"
	"testing"
	"time"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/agent"
	"github.com/charmbracelet/crush/internal/app"
	"github.com/charmbracelet/crush/internal/compaction"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// errorCoordinator is a minimal agent.Coordinator whose RunAccepted
// returns a configurable error. When markPublished is true it stamps
// the run-complete marker on the context before returning, simulating a
// real coordinator that already published the run's authoritative
// terminal RunComplete (so runAgent must not emit a duplicate fallback).
type errorCoordinator struct {
	err           error
	markPublished bool
}

func (c *errorCoordinator) Run(ctx context.Context, sessionID, prompt string, attachments ...message.Attachment) (*fantasy.AgentResult, error) {
	return nil, c.err
}

func (c *errorCoordinator) RunAccepted(ctx context.Context, accept *agent.AcceptedRun, sessionID, prompt string, attachments ...message.Attachment) (*fantasy.AgentResult, error) {
	if c.markPublished {
		agent.MarkRunCompletePublished(ctx)
	}
	return nil, c.err
}

func (c *errorCoordinator) BeginAccepted(sessionID string) *agent.AcceptedRun { return nil }
func (c *errorCoordinator) CancelClient(string, string)                       {}

func (c *errorCoordinator) Cancel(string)                                   {}
func (c *errorCoordinator) CancelAll()                                      {}
func (c *errorCoordinator) IsBusy() bool                                    { return false }
func (c *errorCoordinator) IsSessionBusy(string) bool                       { return false }
func (c *errorCoordinator) QueuedPrompts(string) int                        { return 0 }
func (c *errorCoordinator) QueuedPromptsList(string) []message.QueuedPrompt { return nil }
func (c *errorCoordinator) ClearQueue(string)                               {}
func (c *errorCoordinator) AddNote(string, string)                          {}
func (c *errorCoordinator) Summarize(context.Context, string, string) error { return nil }
func (c *errorCoordinator) RestoreSummarize(context.Context, string) error  { return nil }
func (c *errorCoordinator) Model() agent.Model                              { return agent.Model{} }
func (c *errorCoordinator) UpdateModels(context.Context) error              { return nil }
func (c *errorCoordinator) SetMainAgent(string) error                       { return nil }
func (c *errorCoordinator) MainAgent() string                               { return "" }
func (c *errorCoordinator) GenerateTitle(context.Context, string, string)   {}
func (c *errorCoordinator) SetHostContext(proto.HostContext)                {}
func (c *errorCoordinator) HostContext() proto.HostContext                  { return proto.HostContext{} }

func (c *errorCoordinator) SummarizePreview(context.Context, string, string) (compaction.Preview, error) {
	return compaction.Preview{}, nil
}

func (c *errorCoordinator) ConfirmSummarize(context.Context, string, compaction.Preview) error {
	return nil
}
func (c *errorCoordinator) DiscardSummarize(context.Context, string, string) error { return nil }

func (c *errorCoordinator) SessionModel(context.Context, string) (agent.Model, error) {
	return agent.Model{}, nil
}

func (c *errorCoordinator) SetSessionModel(context.Context, string, config.SelectedModel) error {
	return nil
}

func (c *errorCoordinator) SetSessionSmallModel(context.Context, string, config.SelectedModel) error {
	return nil
}

// insertRunCompleteWorkspace installs a workspace backed by a real
// app.App (so the runCompletions broker exists) with the given
// coordinator and a workspace run context derived from base.
func insertRunCompleteWorkspace(t *testing.T, b *Backend, base context.Context, coord agent.Coordinator) *Workspace {
	t.Helper()
	a := app.NewForTest(base)
	a.AgentCoordinator = coord
	t.Cleanup(a.ShutdownForTest)
	ws := &Workspace{
		ID:           uuid.New().String(),
		Path:         t.TempDir(),
		resolvedPath: t.TempDir(),
		clients:      make(map[string]*clientState),
		shutdownFn:   func() {},
	}
	ws.App = a
	ws.ctx, ws.cancel = context.WithCancel(base)
	b.mu.Lock()
	b.workspaces.Set(ws.ID, ws)
	b.pathIndex[ws.resolvedPath] = ws.ID
	b.mu.Unlock()
	return ws
}

// TestRunAgent_PreRunErrorPublishesTerminalRunComplete proves that an
// error returned from RunAccepted before the coordinator could publish
// its own terminal event (e.g. a readyWg or UpdateModels failure,
// modeled here by a stub coordinator) still yields a reliable terminal
// RunComplete for the run's RunID. Without it, a `crush run` caller
// blocking on that RunID would hang because the lossy TypeAgentError
// event is not a guaranteed terminal signal.
func TestRunAgent_PreRunErrorPublishesTerminalRunComplete(t *testing.T) {
	t.Parallel()
	b, _ := newTestBackend(t)
	runErr := errors.New("update models failed")
	ws := insertRunCompleteWorkspace(t, b, context.Background(), &errorCoordinator{err: runErr})

	subCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch := ws.RunCompletions().Subscribe(subCtx)

	err := b.SendMessage(ws.ID, proto.AgentMessage{SessionID: "S1", RunID: "run-1", Prompt: "hi"})
	require.NoError(t, err)

	select {
	case ev := <-ch:
		require.Equal(t, "run-1", ev.Payload.RunID,
			"the terminal RunComplete must carry the dispatched RunID")
		require.Equal(t, "S1", ev.Payload.SessionID)
		require.Equal(t, runErr.Error(), ev.Payload.Error,
			"the fallback terminal event must be marked errored")
		require.False(t, ev.Payload.Cancelled)
	case <-time.After(2 * time.Second):
		t.Fatal("no terminal RunComplete published for a pre-run error; a run waiter would hang")
	}
}

// TestRunAgent_NoFallbackWhenCoordinatorPublished ensures the fallback
// is suppressed when the coordinator already emitted the run's
// authoritative terminal RunComplete, so callers never observe a
// duplicate terminal event for the same RunID.
func TestRunAgent_NoFallbackWhenCoordinatorPublished(t *testing.T) {
	t.Parallel()
	b, _ := newTestBackend(t)
	runErr := errors.New("stream failed after publishing terminal event")
	ws := insertRunCompleteWorkspace(t, b, context.Background(),
		&errorCoordinator{err: runErr, markPublished: true})

	subCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch := ws.RunCompletions().Subscribe(subCtx)

	err := b.SendMessage(ws.ID, proto.AgentMessage{SessionID: "S1", RunID: "run-1", Prompt: "hi"})
	require.NoError(t, err)

	// Wait for the dispatched run goroutine to return so any publish
	// has already happened.
	ws.runWG.Wait()

	select {
	case ev := <-ch:
		t.Fatalf("runAgent published a duplicate terminal RunComplete: %+v", ev.Payload)
	case <-time.After(200 * time.Millisecond):
	}
}

// TestRunAgent_ReportsAFailureUnderItsRunID verifies that the error of a
// prompt queued behind the run is not reported as the run's own. The agent has
// reported it already when the prompt has a RunID.
func TestRunAgent_SubmissionDoesNotRequestCompletion(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		err  error
		want string
	}{
		"before a turn":  {context.DeadlineExceeded, "first"},
		"queued turn":    {&agent.TurnError{SubmissionID: "later", Err: context.DeadlineExceeded}, "later"},
		"untracked turn": {&agent.TurnError{Err: context.DeadlineExceeded}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b, _ := newTestBackend(t)
			ws := insertRunCompleteWorkspace(t, b, t.Context(), &errorCoordinator{err: tc.err})
			notifications := ws.AgentNotifications().Subscribe(t.Context())
			completions := ws.RunCompletions().Subscribe(t.Context())
			require.NoError(t, b.SendMessage(ws.ID, proto.AgentMessage{SessionID: "s", SubmissionID: "first", Prompt: "hi"}))
			ws.runWG.Wait()
			select {
			case ev := <-notifications:
				require.Empty(t, ev.Payload.RunID)
				require.Equal(t, tc.want, ev.Payload.SubmissionID)
				if tc.want != "" {
					require.Equal(t, "timeout", ev.Payload.ErrorCategory)
				} else {
					require.Empty(t, ev.Payload.ErrorCategory)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("missing error notification")
			}
			select {
			case <-completions:
				t.Fatal("unexpected terminal event")
			default:
			}
		})
	}
}

func TestRunAgent_ReportsAFailureUnderItsRunID(t *testing.T) {
	t.Parallel()
	failure := errors.New("the provider fell over")
	for name, tc := range map[string]struct {
		err  error
		want []string
	}{
		"before a turn":                 {failure, []string{"run-1"}},
		"a prompt with a RunID":         {&agent.TurnError{RunID: "run-2", Err: failure}, nil},
		"a prompt sent without a RunID": {&agent.TurnError{Err: failure}, []string{""}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b, _ := newTestBackend(t)
			ws := insertRunCompleteWorkspace(t, b, context.Background(), &errorCoordinator{err: tc.err, markPublished: true})
			ch := ws.AgentNotifications().Subscribe(t.Context())
			require.NoError(t, b.SendMessage(ws.ID, proto.AgentMessage{SessionID: "S1", RunID: "run-1", Prompt: "hi"}))
			ws.runWG.Wait()

			var got []string
			for wait := time.After(200 * time.Millisecond); wait != nil; {
				select {
				case ev := <-ch:
					require.Equal(t, failure.Error(), ev.Payload.Message)
					got = append(got, ev.Payload.RunID)
				case <-wait:
					wait = nil
				}
			}
			require.Equal(t, tc.want, got)
		})
	}
}

// TestRunAgent_CancellationPublishesNoErrorTerminal verifies that a
// context.Canceled result from RunAccepted produces no errored terminal
// RunComplete from runAgent: cancellation is sessionAgent.Run's
// responsibility (it publishes the cancelled marker) and the dispatcher
// must not synthesize an error terminal for it.
func TestRunAgent_CancellationPublishesNoErrorTerminal(t *testing.T) {
	t.Parallel()
	b, _ := newTestBackend(t)
	ws := insertRunCompleteWorkspace(t, b, context.Background(),
		&errorCoordinator{err: context.Canceled})

	subCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch := ws.RunCompletions().Subscribe(subCtx)

	err := b.SendMessage(ws.ID, proto.AgentMessage{SessionID: "S1", RunID: "run-1", Prompt: "hi"})
	require.NoError(t, err)

	ws.runWG.Wait()

	select {
	case ev := <-ch:
		t.Fatalf("cancellation must not publish a terminal RunComplete: %+v", ev.Payload)
	case <-time.After(200 * time.Millisecond):
	}
}

func (*errorCoordinator) SetInteractive() {}

func (*errorCoordinator) ListSettledMessages(context.Context, string) ([]message.Message, error) {
	return nil, nil
}

func (*errorCoordinator) StopSession(context.Context, string) error { return nil }
