package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/trace"
)

func dispatchCall(t *testing.T, id, label, access string) message.ToolCall {
	t.Helper()
	input, err := json.Marshal(AgentDispatchParams{Prompt: "do " + label, Label: label, Access: access})
	require.NoError(t, err)
	return message.ToolCall{ID: id, Name: AgentDispatchToolName, Input: string(input), Finished: true}
}

func TestDispatchHistory(t *testing.T) {
	t.Parallel()

	reopenMeta, err := json.Marshal(AgentSendResponseMetadata{Label: "a", Reopened: true})
	require.NoError(t, err)

	msgs := []message.Message{
		{ID: "m1", Role: message.Assistant, Parts: []message.ContentPart{
			dispatchCall(t, "c1", "a", ""),
			dispatchCall(t, "c2", "b", "write"),
		}},
		{ID: "t1", Role: message.Tool, Parts: []message.ContentPart{
			message.ToolResult{ToolCallID: "c1", Name: AgentDispatchToolName, Content: "started"},
			message.ToolResult{ToolCallID: "c2", Name: AgentDispatchToolName, Content: "started"},
		}},
		{ID: "u1", Role: message.User, Parts: []message.ContentPart{
			message.SubAgentReport{Label: "a", Output: "done"},
		}},
		// A refused dispatch under a running label changes nothing.
		{ID: "m2", Role: message.Assistant, Parts: []message.ContentPart{
			dispatchCall(t, "c3", "b", ""),
		}},
		{ID: "t2", Role: message.Tool, Parts: []message.ContentPart{
			message.ToolResult{ToolCallID: "c3", Name: AgentDispatchToolName, Content: "already running", IsError: true},
		}},
		// A follow-up reopens a finished subagent.
		{ID: "t3", Role: message.Tool, Parts: []message.ContentPart{
			message.ToolResult{ToolCallID: "c4", Name: AgentSendToolName, Metadata: string(reopenMeta)},
		}},
	}

	records := dispatchHistory(msgs)
	require.Equal(t, []string{"a", "b"}, records.order, "labels are recorded as names")

	a := records.byLabel["a"]
	require.Equal(t, "c1", a.CallID)
	require.Equal(t, accessRead, a.Access)
	require.True(t, a.Open, "a reopened subagent is open again")
	require.NotNil(t, a.LastReport)

	b := records.byLabel["b"]
	require.Equal(t, "c2", b.CallID, "a refused dispatch must not replace the running one")
	require.Equal(t, "write", b.Access)
	require.True(t, b.Open)

	states := DispatchStates([]*message.Message{&msgs[0], nil, &msgs[1], &msgs[2]})
	require.False(t, states[DispatchRun{"m1", "c1"}].Open)
	require.True(t, states[DispatchRun{"m1", "c2"}].Open)
}

func TestDispatchedAgentStaleRunCannotSettleNewerRun(t *testing.T) {
	t.Parallel()

	entry := newDispatchedAgent("a", accessRead, "child", "parent", nil)
	_, first, ok := entry.claim()
	require.True(t, ok)
	_, _, ok = entry.claim()
	require.False(t, ok, "a running subagent cannot be claimed twice")

	entry.settle(first, runOutcome{})
	_, second, ok := entry.claim()
	require.True(t, ok)

	// The first run's late cleanup must not end the second run.
	entry.settle(first, runOutcome{})
	require.True(t, entry.running())

	entry.settle(second, runOutcome{err: errors.New("failed")})
	require.Equal(t, dispatchFailed, entry.snapshot().State)
}

// A dispatched subagent's run nests under the span that dispatched it and
// shares its conversation id, even though the run's context is detached
// from the turn. A follow-up run on the same subagent reuses the parent
// span.
func TestDispatchedAgentRunNestsUnderDispatchingSpan(t *testing.T) {
	t.Parallel()

	parent := trace.NewSpanContext(trace.SpanContextConfig{
		TraceID: trace.TraceID{1},
		SpanID:  trace.SpanID{2},
	})
	require.True(t, parent.IsValid())

	entry := newDispatchedAgent("a", accessRead, "child", "parent", nil)
	entry.conversation = "conv-1"
	entry.parentSpan = &parent
	ctx, gen, ok := entry.claim()
	require.True(t, ok)
	require.Equal(t, parent, trace.SpanContextFromContext(ctx))

	// With no parent span the run is a root, as before.
	bare := newDispatchedAgent("b", accessRead, "child", "parent", nil)
	ctx, _, ok = bare.claim()
	require.True(t, ok)
	require.False(t, trace.SpanContextFromContext(ctx).IsValid())

	// A follow-up run on the same subagent reuses the parent span.
	entry.settle(gen, runOutcome{})
	ctx, gen, ok = entry.claim()
	require.True(t, ok)
	require.Equal(t, uint64(2), gen)
	require.Equal(t, parent, trace.SpanContextFromContext(ctx))
}

// newDispatchTestCoordinator returns a coordinator with just enough wiring to
// run detached subagents whose work is a stand-in function.
func newDispatchTestCoordinator(t *testing.T) (*coordinator, fakeEnv) {
	t.Helper()
	sa, env := newStreamTestAgent(t)
	c := &coordinator{
		sessions:   env.sessions,
		messages:   env.messages,
		mainAgent:  sa,
		dispatched: csync.NewMap[string, *dispatchedAgent](),
	}
	stopBackgroundOnCleanup(t, c)
	return c, env
}

// stopBackgroundOnCleanup stops the subagents a test leaves running, and the
// titles their sessions generate, and waits for their last database write
// before the test's database is closed. A straggler would otherwise hold the
// file open, which Windows refuses to delete. Call it after the database is
// set up, so this cleanup runs first.
func stopBackgroundOnCleanup(t *testing.T, c *coordinator) {
	t.Helper()
	t.Cleanup(func() {
		c.stopAllDispatched("test done", 10*time.Second)
		c.titles.shutdown()
		if !c.titles.wait(10 * time.Second) {
			t.Error("session titles still generating after the test")
		}
	})
}

// startBlockingDispatch registers a running subagent whose run blocks until
// it is stopped.
func startBlockingDispatch(t *testing.T, c *coordinator, parentID, label string) *dispatchedAgent {
	t.Helper()
	entry := newDispatchedAgent(label, accessRead, "child-"+label, parentID, nil)
	ctx, gen, ok := entry.claim()
	require.True(t, ok)
	c.dispatched.Set(dispatchKey(parentID, label), entry)
	c.runDispatched(ctx, entry, gen, func(ctx context.Context) (fantasy.ToolResponse, error) {
		<-ctx.Done()
		return fantasy.NewTextErrorResponse("canceled"), nil
	})
	return entry
}

func TestCancelLeavesDispatchedSubAgentsRunning(t *testing.T) {
	t.Parallel()
	c, env := newDispatchTestCoordinator(t)
	parent, err := env.sessions.Create(t.Context(), "parent")
	require.NoError(t, err)

	entry := startBlockingDispatch(t, c, parent.ID, "a")
	require.True(t, c.IsSessionBusy(entry.SessionID), "a running subagent's session is busy")

	c.Cancel(parent.ID)
	time.Sleep(100 * time.Millisecond)
	require.True(t, entry.running(), "interrupting the parent's turn must not stop its subagents")

	// Stopping it explicitly ends the run and records why, without a turn.
	require.True(t, entry.stop("not needed"))
	require.True(t, entry.awaitSettled(2*time.Second))
	require.False(t, c.IsSessionBusy(entry.SessionID))
	require.Equal(t, dispatchStopped, entry.snapshot().State)

	require.Eventually(t, func() bool {
		msgs, err := env.messages.List(t.Context(), parent.ID)
		if err != nil || len(msgs) != 1 {
			return false
		}
		reports := msgs[0].SubAgentReports()
		return len(reports) == 1 && reports[0].Failed && strings.Contains(reports[0].Output, "not needed")
	}, 2*time.Second, 20*time.Millisecond)
}

func TestCancelOnSubAgentSessionStopsIt(t *testing.T) {
	t.Parallel()
	c, env := newDispatchTestCoordinator(t)
	parent, err := env.sessions.Create(t.Context(), "parent")
	require.NoError(t, err)

	entry := startBlockingDispatch(t, c, parent.ID, "a")
	c.Cancel(entry.SessionID)
	require.True(t, entry.awaitSettled(2*time.Second))
	require.Equal(t, dispatchStopped, entry.snapshot().State)

	// The stopped sub-agent reports to the parent in the background. Wait
	// for that write, so it does not land on a database being torn down,
	// which Windows refuses to delete while it is still open.
	require.Eventually(t, func() bool {
		msgs, err := env.messages.List(t.Context(), parent.ID)
		return err == nil && len(msgs) == 1 && len(msgs[0].SubAgentReports()) == 1
	}, 2*time.Second, 20*time.Millisecond)
}

// Deleting a session stops the subagents working for it too, and waits for
// them. Nothing is reported, since the transcript goes away with the session.
func TestStopSessionStopsItsSubAgents(t *testing.T) {
	t.Parallel()
	c, env := newDispatchTestCoordinator(t)
	parent, err := env.sessions.Create(t.Context(), "parent")
	require.NoError(t, err)
	bystander, err := env.sessions.Create(t.Context(), "bystander")
	require.NoError(t, err)
	other := startBlockingDispatch(t, c, bystander.ID, "b")

	entry := newDispatchedAgent("a", accessRead, "child-a", parent.ID, nil)
	runCtx, gen, ok := entry.claim()
	require.True(t, ok)
	c.dispatched.Set(dispatchKey(parent.ID, "a"), entry)
	unwind := make(chan struct{})
	c.runDispatched(runCtx, entry, gen, func(ctx context.Context) (fantasy.ToolResponse, error) {
		<-ctx.Done()
		<-unwind
		return fantasy.NewTextErrorResponse("canceled"), nil
	})

	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	require.ErrorIs(t, c.StopSession(ctx, parent.ID), context.DeadlineExceeded,
		"the subagent has not stopped yet")
	close(unwind)
	require.NoError(t, c.StopSession(t.Context(), parent.ID))
	require.False(t, entry.running())
	require.True(t, other.running(), "another session's subagent must keep running")

	time.Sleep(100 * time.Millisecond)
	msgs, err := env.messages.List(t.Context(), parent.ID)
	require.NoError(t, err)
	require.Empty(t, msgs, "a deleted session gets no report")
}

func TestCancelAllStopsSubAgentsWithoutReporting(t *testing.T) {
	t.Parallel()
	c, env := newDispatchTestCoordinator(t)
	parent, err := env.sessions.Create(t.Context(), "parent")
	require.NoError(t, err)

	a := startBlockingDispatch(t, c, parent.ID, "a")
	b := startBlockingDispatch(t, c, parent.ID, "b")

	c.CancelAll()
	require.False(t, a.running())
	require.False(t, b.running())

	time.Sleep(100 * time.Millisecond)
	msgs, err := env.messages.List(t.Context(), parent.ID)
	require.NoError(t, err)
	require.Empty(t, msgs, "shutdown must not write reports into a closing database")
}

// A subagent stopped just before shutdown records its report after it has
// settled. CancelAll must wait for that write: the database closes right after.
func TestCancelAllWaitsForStoppedSubAgentReports(t *testing.T) {
	t.Parallel()
	c, env := newDispatchTestCoordinator(t)
	parent, err := env.sessions.Create(t.Context(), "parent")
	require.NoError(t, err)

	entry := startBlockingDispatch(t, c, parent.ID, "a")
	// Hold the run between settling and recording its report.
	c.dispatchMu.Lock()
	require.True(t, entry.stop("not needed"))
	require.True(t, entry.awaitSettled(2*time.Second))

	cancelled := make(chan struct{})
	go func() {
		c.CancelAll()
		close(cancelled)
	}()
	select {
	case <-cancelled:
		c.dispatchMu.Unlock()
		t.Fatal("CancelAll returned before the stopped subagent recorded its report")
	case <-time.After(200 * time.Millisecond):
	}
	c.dispatchMu.Unlock()
	select {
	case <-cancelled:
	case <-time.After(5 * time.Second):
		t.Fatal("CancelAll did not return")
	}

	msgs, err := env.messages.List(t.Context(), parent.ID)
	require.NoError(t, err)
	require.Len(t, msgs, 1, "the report is written before CancelAll returns")
	require.Len(t, msgs[0].SubAgentReports(), 1)
}

func TestReconcileDispatchesReportsInterruptedOnce(t *testing.T) {
	t.Parallel()
	c, env := newDispatchTestCoordinator(t)
	ctx := t.Context()
	parent, err := env.sessions.Create(ctx, "parent")
	require.NoError(t, err)

	_, err = env.messages.Create(ctx, parent.ID, message.CreateMessageParams{
		Role: message.Assistant,
		Parts: []message.ContentPart{
			dispatchCall(t, "c1", "cut-off", ""),
			dispatchCall(t, "c2", "reported", ""),
		},
	})
	require.NoError(t, err)
	_, err = env.messages.Create(ctx, parent.ID, message.CreateMessageParams{
		Role: message.Tool,
		Parts: []message.ContentPart{
			message.ToolResult{ToolCallID: "c1", Name: AgentDispatchToolName, Content: "started"},
			message.ToolResult{ToolCallID: "c2", Name: AgentDispatchToolName, Content: "started"},
		},
	})
	require.NoError(t, err)
	_, err = env.messages.Create(ctx, parent.ID, message.CreateMessageParams{
		Role:  message.User,
		Parts: []message.ContentPart{message.SubAgentReport{Label: "reported", Output: "all good"}},
	})
	require.NoError(t, err)

	c.reconcileDispatches(ctx, c.mainAgent, parent.ID)
	c.reconcileDispatches(ctx, c.mainAgent, parent.ID)

	msgs, err := env.messages.List(ctx, parent.ID)
	require.NoError(t, err)
	require.Len(t, msgs, 4, "exactly one interrupted report is written")
	reports := msgs[3].SubAgentReports()
	require.Len(t, reports, 1)
	require.Equal(t, "cut-off", reports[0].Label)
	require.True(t, reports[0].Failed)
	require.Contains(t, reports[0].Output, "Interrupted")

	// The parent's history now closes the dispatch.
	require.False(t, dispatchHistory(msgs).byLabel["cut-off"].Open)
}

func TestAgentStatusToolReportsLiveAndInterruptedSubAgents(t *testing.T) {
	t.Parallel()
	c, env := newDispatchTestCoordinator(t)
	ctx := t.Context()
	parent, err := env.sessions.Create(ctx, "parent")
	require.NoError(t, err)

	assistant, err := env.messages.Create(ctx, parent.ID, message.CreateMessageParams{
		Role: message.Assistant,
		Parts: []message.ContentPart{
			dispatchCall(t, "c1", "live", ""),
			dispatchCall(t, "c2", "dead", "write"),
		},
	})
	require.NoError(t, err)

	// The live one is running in this process and has made a tool call.
	childID := env.sessions.CreateAgentToolSessionID(assistant.ID, "c1")
	_, err = env.sessions.CreateTaskSession(ctx, childID, parent.ID, "Subagent: live")
	require.NoError(t, err)
	_, err = env.messages.Create(ctx, childID, message.CreateMessageParams{
		Role: message.Assistant,
		Parts: []message.ContentPart{
			message.TextContent{Text: "looking around"},
			message.ToolCall{ID: "x0", Name: "bash", Finished: true},
			message.ToolCall{ID: "x1", Name: "grep", Input: `{"pattern": "foo"}`, Finished: true},
		},
	})
	require.NoError(t, err)
	// A call the provider cut off before any input was written.
	_, err = env.messages.Create(ctx, childID, message.CreateMessageParams{
		Role:  message.Tool,
		Parts: []message.ContentPart{message.ToolResult{ToolCallID: "x0", Name: "bash", Content: "refused", IsError: true}},
	})
	require.NoError(t, err)
	entry := newDispatchedAgent("live", accessRead, childID, parent.ID, nil)
	_, _, ok := entry.claim()
	require.True(t, ok)
	c.dispatched.Set(dispatchKey(parent.ID, "live"), entry)

	tool := c.agentStatusTool()
	toolCtx := context.WithValue(ctx, tools.SessionIDContextKey, parent.ID)

	resp, err := tool.Run(toolCtx, fantasy.ToolCall{ID: "s1", Name: AgentStatusToolName, Input: `{}`})
	require.NoError(t, err)
	require.False(t, resp.IsError, resp.Content)
	require.Contains(t, resp.Content, "- live: running")
	require.Contains(t, resp.Content, `grep {"pattern":"foo"} [running]`)
	require.Contains(t, resp.Content, "- dead: interrupted")
	require.Contains(t, resp.Content, "write access")

	resp, err = tool.Run(toolCtx, fantasy.ToolCall{ID: "s2", Name: AgentStatusToolName, Input: `{"label":"live"}`})
	require.NoError(t, err)
	require.Contains(t, resp.Content, "Task:\ndo live")
	require.Contains(t, resp.Content, "Latest output:\nlooking around")
	require.Contains(t, resp.Content, "\n- bash [error]\n")

	resp, err = tool.Run(toolCtx, fantasy.ToolCall{ID: "s3", Name: AgentStatusToolName, Input: `{"label":"nope"}`})
	require.NoError(t, err)
	require.True(t, resp.IsError)
}

// Finished subagents past the cap are forgotten, newest kept; running ones
// are never touched.
func TestPruneDispatchedKeepsRunningAndNewest(t *testing.T) {
	t.Parallel()
	c, _ := newDispatchTestCoordinator(t)
	base := time.Now()
	for i := range keptFinishedDispatches + 3 {
		entry := newDispatchedAgent(fmt.Sprintf("done-%02d", i), accessRead, "s", "p", nil)
		entry.ended = base.Add(time.Duration(i) * time.Second)
		c.dispatched.Set(dispatchKey("p", entry.Label), entry)
	}
	live := newDispatchedAgent("live", accessRead, "s", "p", nil)
	_, _, ok := live.claim()
	require.True(t, ok)
	c.dispatched.Set(dispatchKey("p", "live"), live)

	c.pruneDispatched()

	require.Equal(t, keptFinishedDispatches+1, c.dispatched.Len())
	_, ok = c.dispatched.Get(dispatchKey("p", "live"))
	require.True(t, ok, "a running subagent is never forgotten")
	_, ok = c.dispatched.Get(dispatchKey("p", "done-00"))
	require.False(t, ok, "the oldest finished subagent goes first")
	_, ok = c.dispatched.Get(dispatchKey("p", fmt.Sprintf("done-%02d", keptFinishedDispatches+2)))
	require.True(t, ok)
}

// A follow-up to a subagent pruned from the registry puts it back, so stop
// and status still reach it while it runs.
func TestReopenRestoresPrunedEntry(t *testing.T) {
	t.Parallel()
	c, env := newOverrideTestCoordinator(t)
	parent, err := env.sessions.Create(t.Context(), "parent")
	require.NoError(t, err)
	release := make(chan struct{})
	agent := newMockAgent("mock", 4096, func(context.Context, SessionAgentCall) (*fantasy.AgentResult, error) {
		<-release
		return agentResultWithText("done"), nil
	})
	entry := newDispatchedAgent("betty-pruned", accessRead, "child", parent.ID, agent)

	require.True(t, c.reopen(entry, "more please", nil))
	got, ok := c.dispatched.Get(dispatchKey(parent.ID, "betty-pruned"))
	require.True(t, ok, "a reopened subagent is registered again")
	require.Same(t, entry, got)
	require.True(t, got.running())

	require.False(t, c.reopen(entry, "again", nil), "a second follow-up does not start a second run")
	// Stopped rather than finished, so no report turn starts on the parent.
	entry.stop("test done")
	close(release)
	require.True(t, entry.awaitSettled(5*time.Second))
}

// A reopened subagent that hits its step limit gets the same wrap-up turn
// as a fresh run.
func TestReopenWrapsUpStepLimitedSubagent(t *testing.T) {
	t.Parallel()
	c, env := newOverrideTestCoordinator(t)
	parent, err := env.sessions.Create(t.Context(), "parent")
	require.NoError(t, err)

	wrapCall := make(chan SessionAgentCall, 1)
	agent := newMockAgent("mock", 4096, func(ctx context.Context, call SessionAgentCall) (*fantasy.AgentResult, error) {
		if call.Prompt == subAgentWrapUpPrompt {
			wrapCall <- call
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return hitStepLimit(call, stepLimitedResult()), nil
	})
	entry := newDispatchedAgent("betty-wrap", accessRead, "child", parent.ID, agent)

	require.True(t, c.reopen(entry, "keep going", nil))
	var got SessionAgentCall
	select {
	case got = <-wrapCall:
	case <-time.After(2 * time.Second):
		t.Fatal("reopen did not run a wrap-up turn")
	}
	require.True(t, got.DisableTools)
	require.Equal(t, subAgentWrapUpSteps, got.MaxSteps)

	// Stopping during the wrap-up keeps the report from starting a parent turn.
	require.True(t, entry.stop("test done"))
	require.True(t, entry.awaitSettled(5*time.Second))
	require.Equal(t, dispatchStopped, entry.snapshot().State)
}
