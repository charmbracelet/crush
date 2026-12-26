package agent

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/session"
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
	id := fmt.Sprintf("call-%d", n)
	return func(yield func(fantasy.StreamPart) bool) {
		_ = yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeToolInputStart, ID: id, ToolCallName: name}) &&
			yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeToolInputEnd, ID: id}) &&
			yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeToolCall, ID: id, ToolCallName: name, ToolCallInput: input}) &&
			yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonToolCalls})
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
		`{"done":[2]}`, "All done.",
	)
	_, err := agent.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, Prompt: "do both"})
	require.NoError(t, err)
	require.Len(t, model.prompts, 8, "it is asked to go on until the list is done, then left alone")
	require.Contains(t, model.prompts[2], "2 of 2 todos open")
	require.Contains(t, model.prompts[6], "Current: 2. second")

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
	_, err := env.sessions.Save(t.Context(), sess)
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
		{"a job is asked about once", backgroundWork{jobs: []string{"job 001 (go test)"}}, 3},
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
	require.ErrorIs(t, err, context.Canceled)
	require.Len(t, model.prompts, 2)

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
