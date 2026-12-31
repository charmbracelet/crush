package agent

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/session"
)

// staleTodoCalls is how many tool calls may pass without a todo update.
const staleTodoCalls = 10

// todoRequests tracks each session's todos over the user's latest request.
type todoRequests struct {
	mu        sync.Mutex
	bySession map[string]*todoRequest
}

type todoRequest struct {
	// clientID is who started the request. Prompts of others may join it.
	clientID string
	started  time.Time
	// before is the list as it was when the request came in.
	before []session.Todo
	// calls counts tool calls since the list was last updated.
	calls int
	// askedAboutJobs is set once the model was asked if it waits on a job.
	askedAboutJobs bool
}

func newTodoRequests() *todoRequests {
	return &todoRequests{bySession: make(map[string]*todoRequest)}
}

// join starts tracking from todos, unless a request is being worked on.
func (r *todoRequests) join(sessionID, clientID string, todos []session.Todo) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.bySession[sessionID] == nil {
		r.bySession[sessionID] = &todoRequest{clientID: clientID, started: time.Now(), before: slices.Clone(todos)}
	}
}

func (r *todoRequests) drop(sessionID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.bySession, sessionID)
}

// dropFor drops the request if clientID started it.
func (r *todoRequests) dropFor(sessionID, clientID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if req := r.bySession[sessionID]; req != nil && req.clientID == clientID {
		delete(r.bySession, sessionID)
	}
}

// changed reports whether the current request has changed the todos.
func (r *todoRequests) changed(sessionID string, todos []session.Todo) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	req, ok := r.bySession[sessionID]
	return ok && !slices.Equal(req.before, todos)
}

func (r *todoRequests) countTool(sessionID string, result message.ToolResult) {
	r.mu.Lock()
	defer r.mu.Unlock()
	req, ok := r.bySession[sessionID]
	switch {
	case !ok:
	case result.Name == tools.TodosToolName && !result.IsError:
		req.calls = 0
		req.askedAboutJobs = false
	default:
		req.calls++
	}
}

// askAboutJobs reports whether to ask, once per list update, if the model is
// waiting on jobs. It surely is on one started for this request.
func (r *todoRequests) askAboutJobs(sessionID string, jobs []runningJob) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	req, ok := r.bySession[sessionID]
	if !ok || req.askedAboutJobs || slices.ContainsFunc(jobs, func(j runningJob) bool { return j.started.After(req.started) }) {
		return false
	}
	req.askedAboutJobs = true
	return true
}

// takeStale reports whether an update is overdue, and restarts the count.
func (r *todoRequests) takeStale(sessionID string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	req, ok := r.bySession[sessionID]
	if !ok || req.calls < staleTodoCalls {
		return false
	}
	req.calls = 0
	return true
}

// joinTodoRequest adds a user's prompt to the current request, or starts one.
// Either way it answers what the agent was blocked on.
func (a *sessionAgent) joinTodoRequest(ctx context.Context, sessionID, clientID string) {
	sess, err := a.sessions.Get(ctx, sessionID)
	if err != nil {
		return
	}
	todos := session.Unblock(sess.Todos)
	if session.BlockedReason(sess.Todos) != "" {
		if _, err := a.sessions.SetTodos(ctx, sessionID, todos); err != nil {
			slog.Error("Failed to unblock todos", "session_id", sessionID, "error", err)
		}
	}
	a.todoRequests.join(sessionID, clientID, todos)
	// Cancel drops the request after canceling ctx, so one of the two sees it.
	if ctx.Err() != nil {
		a.todoRequests.drop(sessionID)
	}
}

// todoTurn follows the todos through one turn. It does nothing for subagents,
// which have none.
type todoTurn struct {
	a    *sessionAgent
	call SessionAgentCall
	// steps counts finished steps, and joined is set once a prompt or report
	// was added to the turn, which then needs a reply.
	steps  int
	joined bool
	// tickedOff is set when a follow-up only had to finish the list. The
	// answer came before it, so the turn ends there.
	tickedOff bool
}

func (a *sessionAgent) beginTodoTurn(ctx context.Context, call SessionAgentCall) *todoTurn {
	if !a.isSubAgent && call.startsRequest() {
		a.todoRequests.drop(call.SessionID)
		a.joinTodoRequest(ctx, call.SessionID, call.ClientID)
	}
	return &todoTurn{a: a, call: call}
}

// join notes a queued call added to the turn.
func (t *todoTurn) join(ctx context.Context, queued SessionAgentCall) {
	t.joined = true
	if !t.a.isSubAgent && queued.startsRequest() {
		t.a.joinTodoRequest(ctx, t.call.SessionID, queued.ClientID)
	}
}

// finishStep reports whether the turn may end with step.
func (t *todoTurn) finishStep(ctx context.Context, step fantasy.StepResult) bool {
	t.steps++
	t.tickedOff = t.steps == 1 && !t.joined && t.call.continuation.kind == continuationFollowUp &&
		t.a.onlyFinishedTodos(ctx, t.call.SessionID, step)
	return t.tickedOff
}

// toolDone counts a finished tool call.
func (t *todoTurn) toolDone(result message.ToolResult) {
	t.a.todoRequests.countTool(t.call.SessionID, result)
}

// staleNote returns a reminder when an update is overdue, or "".
func (t *todoTurn) staleNote(ctx context.Context, toolNames []string) string {
	a, sessionID := t.a, t.call.SessionID
	if a.isSubAgent || !slices.Contains(toolNames, tools.TodosToolName) || !a.todoRequests.takeStale(sessionID) {
		return ""
	}
	sess, err := a.sessions.Get(ctx, sessionID)
	if err != nil {
		return ""
	}
	current := session.CurrentTodo(sess.Todos)
	if current < 0 {
		return ""
	}
	return fmt.Sprintf(
		"<system_reminder>The user's todo list still shows item %d, %q, as current. If it is finished, call the todos tool with {\"done\": [%d]} alongside your next tool calls. Otherwise carry on. Do not mention this reminder.</system_reminder>",
		current+1, sess.Todos[current].Content, current+1,
	)
}

// followUp returns a prompt to continue open todos, or "". It has no
// limit: the model ends it by finishing the list or setting blocked.
func (t *todoTurn) followUp(ctx context.Context) string {
	a, sessionID := t.a, t.call.SessionID
	if a.isSubAgent {
		return ""
	}
	sess, err := a.sessions.Get(ctx, sessionID)
	if err != nil || !session.HasIncompleteTodos(sess.Todos) || session.BlockedReason(sess.Todos) != "" ||
		!a.todoRequests.changed(sessionID, sess.Todos) {
		return ""
	}
	var work backgroundWork
	if a.backgroundWork != nil {
		work = a.backgroundWork(ctx, sessionID)
	}
	// The queue comes last: reports and accepted prompts join it before they
	// stop counting elsewhere.
	if a.hasAccepted(sessionID) || a.QueuedPrompts(sessionID) > 0 {
		return ""
	}
	if work.agents > 0 || len(work.jobs) > 0 && !a.todoRequests.askAboutJobs(sessionID, work.jobs) {
		return ""
	}
	return followUpPrompt(sess.Todos, work.jobs)
}

// onlyFinishedTodos reports whether a step did nothing but complete the list.
func (a *sessionAgent) onlyFinishedTodos(ctx context.Context, sessionID string, step fantasy.StepResult) bool {
	calls := step.Content.ToolCalls()
	if len(calls) == 0 || slices.ContainsFunc(calls, func(c fantasy.ToolCallContent) bool { return c.ToolName != tools.TodosToolName }) {
		return false
	}
	sess, err := a.sessions.Get(ctx, sessionID)
	return err == nil && !session.HasIncompleteTodos(sess.Todos)
}

// followUpPrompt spells out the call because small models need it.
func followUpPrompt(todos []session.Todo, jobs []runningJob) string {
	var open strings.Builder
	var numbers []string
	for i, todo := range todos {
		if todo.Status != session.TodoStatusCompleted {
			fmt.Fprintf(&open, "%d. %s\n", i+1, todo.Content)
			numbers = append(numbers, strconv.Itoa(i+1))
		}
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "<system_reminder>Your turn ended with %d of %d todos open:\n%s\n", len(numbers), len(todos), open.String())
	sb.WriteString("Keep working on them now.\n")
	fmt.Fprintf(&sb, "- Already finished: call the todos tool with the finished numbers, as in {\"done\": [%s]}. No reply is needed, and text does not update the list.\n", strings.Join(numbers, ", "))
	sb.WriteString("- Need the user: call the todos tool with what you need, as in {\"blocked\": \"which API key to use\"}.")
	if len(jobs) > 0 {
		names := make([]string, len(jobs))
		for i, job := range jobs {
			names[i] = job.name
		}
		fmt.Fprintf(&sb, "\n- Waiting for %s: end your turn. You will be woken when it finishes.", strings.Join(names, ", "))
	}
	sb.WriteString("\nDo not mention this reminder.</system_reminder>")
	return sb.String()
}
