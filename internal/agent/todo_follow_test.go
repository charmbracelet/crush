package agent

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/agent/notify"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/shell"
	"github.com/stretchr/testify/require"
)

// todoScriptModel plays one step per call: a step starting with "{" calls
// the todos tool with it, "noop" calls the noop tool, anything else is a
// final reply.
type todoScriptModel struct {
	finishStreamModel
	mu      sync.Mutex
	steps   []string
	prompts []string
	// fullAt is the step that reports a nearly full context, if any.
	fullAt int
}

func (m *todoScriptModel) Stream(ctx context.Context, call fantasy.Call) (fantasy.StreamResponse, error) {
	if len(call.Tools) == 0 {
		return (&finishStreamModel{text: "title"}).Stream(ctx, call)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	n := len(m.prompts)
	m.prompts = append(m.prompts, fmt.Sprintf("%+v", call.Prompt[len(call.Prompt)-1]))
	if n >= len(m.steps) {
		return nil, fmt.Errorf("the script has no step %d", n)
	}
	step := m.steps[n]
	name, input := "noop", fmt.Sprintf(`{"n":%d}`, n)
	switch {
	case strings.HasPrefix(step, "{"):
		name, input = tools.TodosToolName, step
	case step != "noop":
		return (&finishStreamModel{text: step}).Stream(ctx, call)
	}
	var usage fantasy.Usage
	if m.fullAt > 0 && n == m.fullAt {
		usage.InputTokens = 190_000
	}
	id := fmt.Sprintf("call-%d", n)
	return func(yield func(fantasy.StreamPart) bool) {
		_ = yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeToolInputStart, ID: id, ToolCallName: name}) &&
			yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeToolInputEnd, ID: id}) &&
			yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeToolCall, ID: id, ToolCallName: name, ToolCallInput: input}) &&
			yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonToolCalls, Usage: usage})
	}, nil
}

func todoAgent(t *testing.T, steps ...string) (*sessionAgent, *todoScriptModel, fakeEnv, session.Session) {
	t.Helper()
	env := testEnv(t)
	noop := fantasy.NewAgentTool("noop", "Do nothing.", func(context.Context, struct{}, fantasy.ToolCall) (fantasy.ToolResponse, error) {
		return fantasy.NewTextResponse("ok"), nil
	})
	model := &todoScriptModel{steps: steps}
	agent := testSessionAgent(env, model, &finishStreamModel{text: "title"}, "system", tools.NewTodosTool(env.sessions), noop).(*sessionAgent)
	sess, err := env.sessions.Create(t.Context(), "session")
	require.NoError(t, err)
	return agent, model, env, sess
}

const twoTodos = `{"todos":[{"content":"first"},{"content":"second"}]}`

func TestFollowUpUntilTodosAreDone(t *testing.T) {
	t.Parallel()
	agent, model, env, sess := todoAgent(
		t,
		twoTodos, "I will stop here.",
		"Still stopping.",
		"Stopping again.",
		`{"done":[1]}`, "Halfway.",
		`{"done":[2]}`,
	)
	_, err := agent.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, Prompt: "do both"})
	require.NoError(t, err)
	require.Len(t, model.prompts, 7, "it is asked to go on until the list is done, then left alone")
	require.Contains(t, model.prompts[2], "2 of 2 todos open")
	require.Contains(t, model.prompts[6], `{"done": [2]}`)

	msgs, err := env.messages.List(t.Context(), sess.ID)
	require.NoError(t, err)
	var visible int
	for _, m := range msgs {
		if m.Role == message.User && !m.Content().Hidden {
			visible++
		}
	}
	require.Equal(t, 1, visible, "only the user's own prompt shows in the transcript")
}

func TestFollowUpLeavesABlockedListAlone(t *testing.T) {
	t.Parallel()
	agent, model, env, sess := todoAgent(
		t,
		twoTodos, `{"blocked":"the API key"}`, "Which key?",
		"Thanks.",
	)
	_, err := agent.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, Prompt: "do both"})
	require.NoError(t, err)
	require.Len(t, model.prompts, 3)

	_, err = agent.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, Prompt: "it is hunter2"})
	require.NoError(t, err)
	got, err := env.sessions.Get(t.Context(), sess.ID)
	require.NoError(t, err)
	require.Empty(t, session.BlockedReason(got.Todos), "the user's reply unblocks the list")
}

func TestFollowUpIgnoresAListTheRequestDidNotTouch(t *testing.T) {
	t.Parallel()
	agent, model, env, sess := todoAgent(t, "noop", "Here is your answer.")
	sess.Todos = []session.Todo{{Content: "old work", Status: session.TodoStatusInProgress}}
	_, err := env.sessions.Save(t.Context(), sess, 0)
	require.NoError(t, err)
	_, err = agent.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, Prompt: "unrelated question"})
	require.NoError(t, err)
	require.Len(t, model.prompts, 2)
}

func TestFollowUpWaitsForBackgroundWork(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name  string
		work  backgroundWork
		calls int
	}{
		{"a subagent reports by itself", backgroundWork{agents: 1}, 2},
		{"an earlier job is asked about once", backgroundWork{jobs: []runningJob{{name: "job 001 (npm run dev)"}}}, 3},
		{"a job started for this is waited on", backgroundWork{jobs: []runningJob{{"job 002 (go test)", time.Now().Add(time.Hour)}}}, 2},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			agent, model, _, sess := todoAgent(t, twoTodos, "Waiting.", "Waiting on it.")
			agent.backgroundWork = func(context.Context, string) backgroundWork { return tt.work }
			_, err := agent.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, Prompt: "do both"})
			require.NoError(t, err)
			require.Len(t, model.prompts, tt.calls)
		})
	}
}

func TestFollowUpStopsWhenTheUserInterrupts(t *testing.T) {
	t.Parallel()
	agent, model, _, sess := todoAgent(t, twoTodos, "Stopping.", "The report is in.")
	agent.backgroundWork = func(context.Context, string) backgroundWork {
		agent.Cancel(sess.ID)
		return backgroundWork{}
	}
	_, err := agent.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, Prompt: "do both"})
	require.NoError(t, err, "the answer was already complete")
	require.Len(t, model.prompts, 2)
	msgs, err := agent.messages.List(t.Context(), sess.ID)
	require.NoError(t, err)
	last := msgs[len(msgs)-1]
	require.Equal(t, "Stopping.", last.Content().Text)
	require.Equal(t, message.FinishReasonEndTurn, last.FinishReason())

	agent.backgroundWork = nil
	report := message.SubAgentReport{Label: "a", Output: "done"}
	_, err = agent.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, Prompt: report.PromptText(), Report: &report})
	require.NoError(t, err)
	require.Len(t, model.prompts, 3, "a late report does not restart the pushing")
}

func TestStaleTodosAreMentionedOnce(t *testing.T) {
	t.Parallel()
	steps := []string{twoTodos}
	for range staleTodoCalls + 2 {
		steps = append(steps, "noop")
	}
	steps = append(steps, `{"done":[1,2]}`, "Done.")
	agent, model, _, sess := todoAgent(t, steps...)
	_, err := agent.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, Prompt: "do both"})
	require.NoError(t, err)
	var noted []int
	for i, prompt := range model.prompts {
		if strings.Contains(prompt, "still shows item 1") {
			noted = append(noted, i)
		}
	}
	require.Equal(t, []int{staleTodoCalls + 1}, noted)
}

func TestFollowUpKeepsTheAnswerForRunWaiters(t *testing.T) {
	t.Parallel()
	agent, _, _, sess := todoAgent(
		t,
		twoTodos, "The full answer.",
		"noop", `{"done":[1,2]}`, "Also fixed a typo.",
	)
	var completes []notify.RunComplete
	_, err := agent.Run(t.Context(), SessionAgentCall{
		SessionID: sess.ID, RunID: "run", Prompt: "do both",
		OnComplete: func(rc notify.RunComplete) { completes = append(completes, rc) },
	})
	require.NoError(t, err)
	require.Len(t, completes, 1)
	require.Equal(t, "The full answer.\n\nAlso fixed a typo.", completes[0].Text)
}

// A server never finishes, so looking at its output must not earn the model
// another round of the same question.
func TestFollowUpAsksAboutAJobOncePerListChange(t *testing.T) {
	t.Parallel()
	agent, model, _, sess := todoAgent(
		t,
		twoTodos, "Waiting.",
		"noop", "Still waiting.",
		"noop", "Still waiting.",
	)
	agent.backgroundWork = func(context.Context, string) backgroundWork {
		return backgroundWork{jobs: []runningJob{{name: "job 001 (npm run dev)"}}}
	}
	_, err := agent.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, Prompt: "do both"})
	require.NoError(t, err)
	require.Len(t, model.prompts, 4)
}

func TestFollowUpDoesNotRepeatAChannelReply(t *testing.T) {
	t.Parallel()
	first := SessionAgentCall{}.followUp("go on", "answer")
	first.continuation.completedTools = map[string]struct{}{"mcp_chat_send": {}}
	require.Equal(t, "answer\n\ndone", first.fullReply("done"))
	require.Contains(t, first.deliveredTools(map[string]struct{}{}), "mcp_chat_send")
}

func TestCancelAfterAFinishedReplyLeavesItAlone(t *testing.T) {
	t.Parallel()
	agent, _, _, sess := todoAgent(t)
	agent.todoRequests.join(sess.ID, "", nil)
	_, err := agent.sessions.SetTodos(t.Context(), sess.ID, []session.Todo{{Content: "a", Status: session.TodoStatusPending}})
	require.NoError(t, err)
	reply := &message.Message{Parts: []message.ContentPart{message.TextContent{Text: "Answer."}, message.Finish{Reason: message.FinishReasonEndTurn}}}
	call := SessionAgentCall{SessionID: sess.ID}
	names := []string{tools.TodosToolName}
	require.NotNil(t, agent.continueTurn(t.Context(), call, &todoTurn{a: agent, call: call}, reply, names, false))
	require.Nil(t, agent.continueTurn(t.Context(), call, &todoTurn{a: agent, call: call}, reply, names, true))
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	agent.Cancel(sess.ID)
	require.Nil(t, agent.continueTurn(canceled, call, &todoTurn{a: agent, call: call}, reply, names, false))
	require.Nil(t, agent.continueTurn(t.Context(), call, &todoTurn{a: agent, call: call}, reply, names, false), "a cancel ends the pushing until the next request")
}

func TestAnswerDuringTheTurnUnblocks(t *testing.T) {
	t.Parallel()
	agent, model, env, sess := todoAgent(t, twoTodos, `{"blocked":"the API key"}`, "noop", "Thanks.", `{"done":[1,2]}`)
	queued := false
	noop := fantasy.NewAgentTool("noop", "Do nothing.", func(context.Context, struct{}, fantasy.ToolCall) (fantasy.ToolResponse, error) {
		if !queued {
			queued = true
			agent.enqueueCall(SessionAgentCall{SessionID: sess.ID, Prompt: "it is hunter2"})
		}
		return fantasy.NewTextResponse("ok"), nil
	})
	agent.SetTools([]fantasy.AgentTool{tools.NewTodosTool(env.sessions), noop})
	_, err := agent.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, Prompt: "do both"})
	require.NoError(t, err)
	require.Len(t, model.prompts, 5, "an answered list is followed up again")
}

func TestPromptJoiningAReportTurnIsFollowedUp(t *testing.T) {
	t.Parallel()
	agent, model, env, sess := todoAgent(t, "noop", twoTodos, "Stopping.", `{"done":[1,2]}`)
	noop := fantasy.NewAgentTool("noop", "Do nothing.", func(context.Context, struct{}, fantasy.ToolCall) (fantasy.ToolResponse, error) {
		agent.enqueueCall(SessionAgentCall{SessionID: sess.ID, Prompt: "do both"})
		return fantasy.NewTextResponse("ok"), nil
	})
	agent.SetTools([]fantasy.AgentTool{tools.NewTodosTool(env.sessions), noop})
	report := message.SubAgentReport{Label: "a", Output: "done"}
	_, err := agent.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, Prompt: report.PromptText(), Report: &report})
	require.NoError(t, err)
	require.Len(t, model.prompts, 4)
}

func TestFollowUpMayCompactAgain(t *testing.T) {
	t.Parallel()
	next := SessionAgentCall{Prompt: "go"}.retryAfterOverflow().followUp("more", "")
	require.False(t, next.continuation.overflowRetried)
}

func TestStaleNoteNeedsTheTool(t *testing.T) {
	t.Parallel()
	agent, _, _, sess := todoAgent(t)
	_, err := agent.sessions.SetTodos(t.Context(), sess.ID, []session.Todo{{Content: "a", Status: session.TodoStatusPending}})
	require.NoError(t, err)
	agent.todoRequests.join(sess.ID, "", nil)
	todos := &todoTurn{a: agent, call: SessionAgentCall{SessionID: sess.ID}}
	for range staleTodoCalls {
		todos.toolDone(message.ToolResult{Name: "view"})
	}
	require.Empty(t, todos.staleNote(t.Context(), []string{"view"}))
	require.NotEmpty(t, todos.staleNote(t.Context(), []string{tools.TodosToolName}))
}

// A sender is counted until its report is, so no read finds neither.
func TestReportsLeaveNoGap(t *testing.T) {
	t.Parallel()
	c, env := newDispatchTestCoordinator(t)
	c.shellOwner, c.roots = c, &session.Roots{}
	parent, err := env.sessions.Create(t.Context(), "parent")
	require.NoError(t, err)

	for range 300 {
		entry := newDispatchedAgent("a", accessRead, "child", parent.ID, nil)
		_, gen, ok := entry.claim()
		require.True(t, ok)
		c.dispatched.Set(dispatchKey(parent.ID, "a"), entry)
		var handedOver func()
		done := make(chan struct{})
		go func() {
			defer close(done)
			entry.settle(gen, runOutcome{}, func() { handedOver = c.reports.add(parent.ID) })
		}()
		for running := true; running; {
			select {
			case <-done:
				running = false
			default:
			}
			require.NotZero(t, c.backgroundWork(t.Context(), parent.ID).agents)
		}
		handedOver()
		handedOver()
		require.Zero(t, c.backgroundWork(t.Context(), parent.ID).agents)
	}
}

func TestCoordinatorBackgroundWork(t *testing.T) {
	t.Parallel()
	c, env := newDispatchTestCoordinator(t)
	c.shellOwner, c.roots = c, &session.Roots{}
	parent, err := env.sessions.Create(t.Context(), "parent")
	require.NoError(t, err)
	require.Zero(t, c.backgroundWork(t.Context(), parent.ID))

	jobs := shell.GetBackgroundShellManager()
	scope := shell.JobScope{Owner: c, Session: parent.ID}
	job, err := jobs.Start(t.Context(), scope, &shell.Options{WorkingDir: t.TempDir()}, "sleep 30", "", 5)
	require.NoError(t, err)
	t.Cleanup(func() { _ = jobs.Kill(context.Background(), job.ID) })
	job.MarkBackground(parent.ID)
	require.Empty(t, c.backgroundWork(t.Context(), parent.ID).jobs, "a job that never reports wakes nobody")
	job.ReportWhenDone(func() {})
	require.Len(t, c.backgroundWork(t.Context(), parent.ID).jobs, 1)

	entry := startBlockingDispatch(t, c, parent.ID, "a")
	require.Equal(t, 1, c.backgroundWork(t.Context(), parent.ID).agents)
	entry.stop("done")
	require.Zero(t, c.backgroundWork(t.Context(), parent.ID).agents)
}

func TestFollowUpYieldsToAQueuedPrompt(t *testing.T) {
	t.Parallel()
	agent, _, _, sess := todoAgent(t)
	agent.todoRequests.join(sess.ID, "", nil)
	_, err := agent.sessions.SetTodos(t.Context(), sess.ID, []session.Todo{{Content: "a", Status: session.TodoStatusPending}})
	require.NoError(t, err)
	require.NotEmpty(t, (&todoTurn{a: agent, call: SessionAgentCall{SessionID: sess.ID}}).followUp(t.Context()))
	agent.enqueueCall(SessionAgentCall{SessionID: sess.ID, RunID: "r", Prompt: "next"})
	require.Empty(t, (&todoTurn{a: agent, call: SessionAgentCall{SessionID: sess.ID}}).followUp(t.Context()))
}

func TestTickingOffAfterTheAnswerNeedsNoReply(t *testing.T) {
	t.Parallel()
	agent, model, env, sess := todoAgent(t, twoTodos, "The full answer.", `{"done":[1,2]}`)
	var text string
	_, err := agent.Run(t.Context(), SessionAgentCall{
		SessionID: sess.ID, RunID: "run", Prompt: "do both",
		OnComplete: func(rc notify.RunComplete) { text = rc.Text },
	})
	require.NoError(t, err)
	require.Len(t, model.prompts, 3)
	require.Equal(t, "The full answer.", text)
	msgs, err := env.messages.List(t.Context(), sess.ID)
	require.NoError(t, err)
	var last message.Message
	for _, m := range msgs {
		if m.Role == message.Assistant {
			last = m
		}
	}
	require.Equal(t, message.FinishReasonEndTurn, last.FinishReason())
}

func TestPromptJoiningAFollowUpGetsAReply(t *testing.T) {
	t.Parallel()
	agent, model, _, sess := todoAgent(t, `{"done":[1]}`, "It is 4.")
	_, err := agent.sessions.SetTodos(t.Context(), sess.ID, []session.Todo{{Content: "a", Status: session.TodoStatusPending}})
	require.NoError(t, err)
	agent.enqueueCall(SessionAgentCall{SessionID: sess.ID, Prompt: "what is 2+2?"})
	_, err = agent.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, Prompt: "do it"}.followUp("go on", "answer"))
	require.NoError(t, err)
	require.Len(t, model.prompts, 2, "the turn goes on to answer the prompt that joined it")
}

func TestTickingOffAFullSessionDoesNotResumeIt(t *testing.T) {
	t.Parallel()
	agent, model, env, sess := todoAgent(t, twoTodos, "The full answer.", `{"done":[1,2]}`)
	model.fullAt = 2
	_, err := agent.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, Prompt: "do both"})
	require.NoError(t, err)
	require.Len(t, model.prompts, 3)
	got, err := env.sessions.Get(t.Context(), sess.ID)
	require.NoError(t, err)
	require.NotEmpty(t, got.SummaryMessageID, "it is still compacted")
}

func TestFailedFollowUpKeepsTheAnswer(t *testing.T) {
	t.Parallel()
	agent, _, _, sess := todoAgent(t, twoTodos, "The full answer.") // The follow-up has no step, so it fails.
	var got notify.RunComplete
	_, err := agent.Run(t.Context(), SessionAgentCall{
		SessionID: sess.ID, RunID: "run", Prompt: "do both",
		OnComplete: func(rc notify.RunComplete) { got = rc },
	})
	require.Error(t, err)
	require.NotEmpty(t, got.Error)
	require.Contains(t, got.Text, "The full answer.")
}

// A stopped subagent never wakes its parent, so nothing may wait for it.
func TestStoppedSubAgentIsNotAReportUnderway(t *testing.T) {
	t.Parallel()
	entry := newDispatchedAgent("a", accessRead, "child", "parent", nil)
	_, gen, ok := entry.claim()
	require.True(t, ok)
	entry.stop("no longer needed")
	entry.settle(gen, runOutcome{}, func() { t.Error("counted as underway") })
}

// A report's turn has no client, but works on for the one that asked.
func TestCancelClientStopsFollowUpsAReportStarted(t *testing.T) {
	t.Parallel()
	agent, model, env, sess := todoAgent(t, twoTodos, "Waiting for the report.", "noop", "Read it.")
	agent.backgroundWork = func(context.Context, string) backgroundWork { return backgroundWork{agents: 1} }
	_, err := agent.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, ClientID: "c", Prompt: "do both"})
	require.NoError(t, err)
	agent.backgroundWork = nil
	noop := fantasy.NewAgentTool("noop", "Do nothing.", func(context.Context, struct{}, fantasy.ToolCall) (fantasy.ToolResponse, error) {
		agent.CancelClient(sess.ID, "c")
		return fantasy.NewTextResponse("ok"), nil
	})
	agent.SetTools([]fantasy.AgentTool{tools.NewTodosTool(env.sessions), noop})
	report := message.SubAgentReport{Label: "a", Output: "done"}
	_, err = agent.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, Prompt: report.PromptText(), Report: &report})
	require.NoError(t, err)
	require.Len(t, model.prompts, 4)
}

// The hook that reads a reply aloud needs the answer, which came before the
// step that only finished the list.
func TestTurnEndCarriesTheAnswerBeforeAFollowUp(t *testing.T) {
	t.Parallel()
	call := SessionAgentCall{}.followUp("go on", "The full answer.")
	event := turnEndEvent(nil, call.fullReply(""))
	require.Equal(t, "The full answer.", *event.LastAssistantMessage)
}

// A prompt of another client that joins a request does not take it over.
func TestTodoRequestStaysWithWhoStartedIt(t *testing.T) {
	t.Parallel()
	todos := []session.Todo{{Content: "a", Status: session.TodoStatusPending}}
	for _, joining := range []string{"b", ""} {
		r := newTodoRequests()
		r.join("s", "a", nil)
		r.join("s", joining, todos)
		r.dropFor("s", "b")
		require.True(t, r.changed("s", todos), "b cannot stop a's request")
		r.dropFor("s", "a")
		require.False(t, r.changed("s", todos), "a can")
	}
}
