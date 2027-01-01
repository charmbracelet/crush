package agent

import (
	"context"
	"encoding/json"
	"sync"
	"testing"

	"charm.land/fantasy/v2"
	"github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/stretchr/testify/require"
)

// killedTurn seeds the shape a process killed mid-tool-call leaves behind: an
// assistant message holding a tool call, no tool result anywhere, and no
// finish part. finished says whether the call's arguments had finished
// arriving before the process died.
func killedTurn(t *testing.T, env fakeEnv, finished bool) (session.Session, message.Message) {
	t.Helper()
	ctx := t.Context()

	sess, err := env.sessions.Create(ctx, "killed")
	require.NoError(t, err)

	_, err = env.messages.Create(ctx, sess.ID, message.CreateMessageParams{
		Role:  message.User,
		Parts: []message.ContentPart{message.TextContent{Text: "run the thing"}},
	})
	require.NoError(t, err)

	input := `{"command":"sleep 30"}`
	if !finished {
		input = ""
	}
	assistant, err := env.messages.Create(ctx, sess.ID, message.CreateMessageParams{
		Role: message.Assistant,
		Parts: []message.ContentPart{
			message.ToolCall{
				ID:       "call_killed",
				Name:     "bash",
				Input:    input,
				Finished: finished,
			},
		},
	})
	require.NoError(t, err)
	return sess, assistant
}

func TestTurnEndReason_Cancelled(t *testing.T) {
	t.Parallel()
	reason, outcome := turnEndReason(&message.Message{}, context.Canceled)
	require.Equal(t, canceledToolCallResult, reason)
	require.Equal(t, message.ToolResultOutcomeCancelled, outcome)
}

func TestRepairInterruptedToolCalls_WritesTheRepair(t *testing.T) {
	env := testEnv(t)
	ctx := t.Context()

	sess, assistant := killedTurn(t, env, false)

	listSettled(t, env, sess.ID)

	stored, err := env.messages.List(ctx, sess.ID)
	require.NoError(t, err)

	var result *message.ToolResult
	for _, msg := range stored {
		for _, tr := range msg.ToolResults() {
			if tr.ToolCallID == "call_killed" {
				tr := tr
				result = &tr
			}
		}
	}
	require.NotNil(t, result, "the orphaned call must be given a stored result")
	require.True(t, result.IsError)
	require.Equal(t, interruptedToolCallResult, result.Content)
	require.Equal(t, message.ToolResultOutcomeInterrupted, result.Outcome)

	reloaded, err := env.messages.Get(ctx, assistant.ID)
	require.NoError(t, err)
	calls := reloaded.ToolCalls()
	require.Len(t, calls, 1)
	require.True(t, calls[0].Finished, "a call that never got its arguments is settled")
	require.Empty(t, calls[0].Input, "arguments that never arrived are not invented")
	require.True(t, reloaded.IsFinished(), "the turn is marked finished")
}

// The finish part records when the turn actually stopped. Stamping it with
// now would tell the response-time statistics that a turn killed months ago
// took months to answer.
func TestRepairInterruptedToolCalls_BackdatesTheFinish(t *testing.T) {
	env := testEnv(t)
	ctx := t.Context()

	sess, assistant := killedTurn(t, env, true)

	before, err := env.messages.Get(ctx, assistant.ID)
	require.NoError(t, err)

	listSettled(t, env, sess.ID)

	reloaded, err := env.messages.Get(ctx, assistant.ID)
	require.NoError(t, err)
	finish := reloaded.FinishPart()
	require.NotNil(t, finish)
	require.Equal(t, before.UpdatedAt, finish.Time, "the finish is stamped with when the turn stopped")
}

// A turn can end cleanly and still lose a tool result, so a present finish
// part must not be taken as proof that nothing is dangling.
func TestRepairInterruptedToolCalls_RepairsFinishedTurn(t *testing.T) {
	env := testEnv(t)
	ctx := t.Context()

	sess, err := env.sessions.Create(ctx, "finished-but-orphaned")
	require.NoError(t, err)

	assistant, err := env.messages.Create(ctx, sess.ID, message.CreateMessageParams{
		Role: message.Assistant,
		Parts: []message.ContentPart{
			message.ToolCall{ID: "call_a", Name: "bash", Input: "{}", Finished: true},
			message.Finish{Reason: message.FinishReasonEndTurn, Time: 1000},
		},
	})
	require.NoError(t, err)

	listSettled(t, env, sess.ID)

	stored, err := env.messages.List(ctx, sess.ID)
	require.NoError(t, err)
	var found bool
	for _, msg := range stored {
		for _, tr := range msg.ToolResults() {
			found = found || tr.ToolCallID == "call_a"
		}
	}
	require.True(t, found, "an orphan on a finished turn is still repaired")

	reloaded, err := env.messages.Get(ctx, assistant.ID)
	require.NoError(t, err)
	require.Equal(t, int64(1000), reloaded.FinishPart().Time, "an existing finish is left alone")
}

func TestRepairInterruptedToolCalls_LeavesSettledCallsAlone(t *testing.T) {
	env := testEnv(t)
	ctx := t.Context()

	sess, err := env.sessions.Create(ctx, "healthy")
	require.NoError(t, err)

	_, err = env.messages.Create(ctx, sess.ID, message.CreateMessageParams{
		Role: message.Assistant,
		Parts: []message.ContentPart{
			message.ToolCall{ID: "call_ok", Name: "bash", Input: `{"command":"ls"}`, Finished: true},
			message.Finish{Reason: message.FinishReasonEndTurn, Time: 1000},
		},
	})
	require.NoError(t, err)
	_, err = env.messages.Create(ctx, sess.ID, message.CreateMessageParams{
		Role:  message.Tool,
		Parts: []message.ContentPart{message.ToolResult{ToolCallID: "call_ok", Name: "bash", Content: "ok"}},
	})
	require.NoError(t, err)

	before, err := env.messages.List(ctx, sess.ID)
	require.NoError(t, err)

	listSettled(t, env, sess.ID)
	msgs, err := env.messages.List(ctx, sess.ID)
	require.NoError(t, err)
	require.Len(t, msgs, len(before), "a healthy session gains no rows")

	after, err := env.messages.List(ctx, sess.ID)
	require.NoError(t, err)
	require.Len(t, after, len(before))
}

// Repairing twice must not stack up results, since every turn re-reads the
// session.
func TestRepairInterruptedToolCalls_IsIdempotent(t *testing.T) {
	env := testEnv(t)
	ctx := t.Context()

	sess, _ := killedTurn(t, env, true)

	listSettled(t, env, sess.ID)
	first, err := env.messages.List(ctx, sess.ID)
	require.NoError(t, err)

	listSettled(t, env, sess.ID)
	second, err := env.messages.List(ctx, sess.ID)
	require.NoError(t, err)

	require.Len(t, second, len(first), "a second pass adds nothing")
}

// Parallel tool calls die together, and each needs its own result or the
// provider rejects the whole message.
func TestRepairInterruptedToolCalls_HandlesParallelCalls(t *testing.T) {
	env := testEnv(t)
	ctx := t.Context()

	sess, err := env.sessions.Create(ctx, "parallel")
	require.NoError(t, err)

	_, err = env.messages.Create(ctx, sess.ID, message.CreateMessageParams{
		Role: message.Assistant,
		Parts: []message.ContentPart{
			message.ToolCall{ID: "call_1", Name: "bash", Input: `{"command":"ls"}`, Finished: true},
			message.ToolCall{ID: "call_2", Name: "view", Input: "", Finished: false},
			message.ToolCall{ID: "call_3", Name: "grep", Input: `{"pattern":"x"}`, Finished: true},
		},
	})
	require.NoError(t, err)
	// Only the middle call got an answer before the process died.
	_, err = env.messages.Create(ctx, sess.ID, message.CreateMessageParams{
		Role:  message.Tool,
		Parts: []message.ContentPart{message.ToolResult{ToolCallID: "call_2", Name: "view", Content: "file"}},
	})
	require.NoError(t, err)

	listSettled(t, env, sess.ID)

	stored, err := env.messages.List(ctx, sess.ID)
	require.NoError(t, err)
	results := map[string]message.ToolResult{}
	for _, msg := range stored {
		for _, tr := range msg.ToolResults() {
			results[tr.ToolCallID] = tr
		}
	}
	require.Len(t, results, 3, "every call ends up with exactly one result")
	require.Equal(t, "file", results["call_2"].Content, "the real result is left alone")
	require.True(t, results["call_1"].IsError)
	require.True(t, results["call_3"].IsError)
}

// A reader of the transcript settles orphans too, not just the next run.
// Without this a session opened after a crash shows the call as still in
// flight, and the first message of the next run rewrites the transcript
// under the user.
func TestListSettledMessages_SettlesBeforeAnyRun(t *testing.T) {
	env := testEnv(t)
	ctx := t.Context()

	sess, assistant := killedTurn(t, env, false)

	listSettled(t, env, sess.ID)

	stored, err := env.messages.List(ctx, sess.ID)
	require.NoError(t, err)
	var result *message.ToolResult
	for _, msg := range stored {
		for _, tr := range msg.ToolResults() {
			if tr.ToolCallID == "call_killed" {
				tr := tr
				result = &tr
			}
		}
	}
	require.NotNil(t, result, "opening the session must settle the orphan")

	reloaded, err := env.messages.Get(ctx, assistant.ID)
	require.NoError(t, err)
	require.Empty(t, reloaded.ToolCalls()[0].Input)
	require.True(t, reloaded.IsFinished())
}

// Arguments can stop arriving halfway through. What the model managed to
// write stays in the transcript; only what goes to the provider is repaired.
func TestListSettledMessages_KeepsHalfWrittenArguments(t *testing.T) {
	env := testEnv(t)
	ctx := t.Context()

	const partial = `{"command":"sleep 3`

	sess, err := env.sessions.Create(ctx, "half-written")
	require.NoError(t, err)
	assistant, err := env.messages.Create(ctx, sess.ID, message.CreateMessageParams{
		Role:  message.Assistant,
		Parts: []message.ContentPart{message.ToolCall{ID: "call_partial", Name: "bash", Input: partial}},
	})
	require.NoError(t, err)

	listSettled(t, env, sess.ID)

	reloaded, err := env.messages.Get(ctx, assistant.ID)
	require.NoError(t, err)
	call := reloaded.ToolCalls()[0]
	require.True(t, call.Finished, "the call is settled")
	require.Equal(t, partial, call.Input, "the transcript keeps what the model wrote")

	for _, part := range reloaded.ToAIMessage()[0].Parts {
		if part.Kind == fantasy.PartToolCall && part.ToolCall != nil {
			require.True(t, json.Valid(part.ToolCall.Input), "the send path is what makes it valid JSON")
		}
	}
}

func TestListSettledMessages_HealthySessionIsUntouched(t *testing.T) {
	env := testEnv(t)
	ctx := t.Context()

	sess, err := env.sessions.Create(ctx, "healthy")
	require.NoError(t, err)
	_, err = env.messages.Create(ctx, sess.ID, message.CreateMessageParams{
		Role: message.Assistant,
		Parts: []message.ContentPart{
			message.ToolCall{ID: "call_ok", Name: "bash", Input: `{"command":"ls"}`, Finished: true},
			message.Finish{Reason: message.FinishReasonEndTurn, Time: 1000},
		},
	})
	require.NoError(t, err)
	_, err = env.messages.Create(ctx, sess.ID, message.CreateMessageParams{
		Role:  message.Tool,
		Parts: []message.ContentPart{message.ToolResult{ToolCallID: "call_ok", Name: "bash", Content: "ok"}},
	})
	require.NoError(t, err)

	before, err := env.messages.List(ctx, sess.ID)
	require.NoError(t, err)
	listSettled(t, env, sess.ID)
	after, err := env.messages.List(ctx, sess.ID)
	require.NoError(t, err)
	require.Len(t, after, len(before), "settling a healthy session writes nothing")
}

// listSettled reads a session through the coordinator, which settles orphans
// first.
func listSettled(t *testing.T, env fakeEnv, sessionID string) []message.Message {
	t.Helper()
	msgs, err := settlingCoordinator(env).ListSettledMessages(t.Context(), sessionID)
	require.NoError(t, err)
	return msgs
}

// The returned transcript is the stored one, so callers need no second read.
func TestListSettledMessages_ReturnsWhatWasStored(t *testing.T) {
	env := testEnv(t)
	ctx := t.Context()

	sess, _ := killedTurn(t, env, true)

	got := listSettled(t, env, sess.ID)
	stored, err := env.messages.List(ctx, sess.ID)
	require.NoError(t, err)
	require.Len(t, got, len(stored))
	for i := range stored {
		require.Equal(t, stored[i].ID, got[i].ID)
		require.Equal(t, stored[i].Parts, got[i].Parts)
	}
}

func settlingCoordinator(env fakeEnv) *coordinator {
	main := NewSessionAgent(SessionAgentOptions{MCP: mcp.NewManager(nil), Models: noModels, Sessions: env.sessions, Messages: env.messages})
	return &coordinator{mainAgent: main, agents: map[string]SessionAgent{config.AgentCoder: main}, messages: env.messages}
}

// A live run's unanswered call is not an orphan yet, so it is left alone,
// whether the main agent is running it or a subagent on its own instance.
func TestListSettledMessages_SkipsBusySessions(t *testing.T) {
	for name, markBusy := range map[string]func(t *testing.T, c *coordinator, sessionID string){
		"main agent": func(_ *testing.T, c *coordinator, sessionID string) {
			c.mainAgent.(*sessionAgent).activeRequests.Set(sessionID, &sessionLease{cancel: func() {}})
		},
		"subagent": func(t *testing.T, c *coordinator, sessionID string) {
			t.Cleanup(c.trackSubSession(sessionID))
		},
	} {
		t.Run(name, func(t *testing.T) {
			env := testEnv(t)
			sess, _ := killedTurn(t, env, true)
			c := settlingCoordinator(env)
			markBusy(t, c, sess.ID)

			msgs, err := c.ListSettledMessages(t.Context(), sess.ID)
			require.NoError(t, err)
			for _, m := range msgs {
				require.Empty(t, m.ToolResults(), "a live run's unanswered call must be left alone")
			}
		})
	}
}

// Switching coder to plan must not make a run still going on coder look idle,
// or a reader would settle its in-flight calls.
func TestCoordinatorIsSessionBusy_SeesEveryMainAgent(t *testing.T) {
	env := testEnv(t)
	coder := NewSessionAgent(SessionAgentOptions{MCP: mcp.NewManager(nil), Models: noModels, Sessions: env.sessions, Messages: env.messages}).(*sessionAgent)
	plan := NewSessionAgent(SessionAgentOptions{MCP: mcp.NewManager(nil), Models: noModels, Sessions: env.sessions, Messages: env.messages})
	c := &coordinator{mainAgent: plan, agents: map[string]SessionAgent{"coder": coder, "plan": plan}}

	coder.activeRequests.Set("sess", &sessionLease{cancel: func() {}})
	require.True(t, c.IsSessionBusy("sess"))
	require.False(t, c.IsSessionBusy("other"))
}

// Several clients can reload one session at once, say after a reconnect.
// Each must not settle the same orphan, or the call ends up with two results.
func TestListSettledMessages_ConcurrentReadersSettleOnce(t *testing.T) {
	env := testEnv(t)
	sess, _ := killedTurn(t, env, true)
	c := settlingCoordinator(env)

	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			_, err := c.ListSettledMessages(t.Context(), sess.ID)
			require.NoError(t, err)
		})
	}
	wg.Wait()

	stored, err := env.messages.List(t.Context(), sess.ID)
	require.NoError(t, err)
	var results int
	for _, m := range stored {
		results += len(m.ToolResults())
	}
	require.Equal(t, 1, results, "the orphan must be settled exactly once")
}
