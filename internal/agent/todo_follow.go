package agent

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/shell"
)

// staleTodoCalls is how many tool calls may pass without a todo update
// before the model is told what the user still sees.
const staleTodoCalls = 10

// backgroundWork is what still runs for a session after its turn ends.
type backgroundWork struct {
	// agents counts running subagents, which always report back.
	agents int
	// jobs names running background jobs. One may be a server that never
	// finishes, so a job alone does not prove the agent will be woken.
	jobs []string
}

// todoRequests tracks each session's todos over the user's latest request.
type todoRequests struct {
	mu        sync.Mutex
	bySession map[string]*todoRequest
}

type todoRequest struct {
	// before is the list as it was when the request came in.
	before []session.Todo
	// calls counts tool calls since the list was last updated.
	calls int
}

func newTodoRequests() *todoRequests {
	return &todoRequests{bySession: make(map[string]*todoRequest)}
}

func (r *todoRequests) start(sessionID string, todos []session.Todo) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.bySession[sessionID] = &todoRequest{before: slices.Clone(todos)}
}

func (r *todoRequests) drop(sessionID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.bySession, sessionID)
}

// changed reports whether todos differ from when the request came in. It is
// false when no request is being worked on.
func (r *todoRequests) changed(sessionID string, todos []session.Todo) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	req, ok := r.bySession[sessionID]
	return ok && !slices.Equal(req.before, todos)
}

func (r *todoRequests) countTool(sessionID, name string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	req, ok := r.bySession[sessionID]
	switch {
	case !ok:
	case name == tools.TodosToolName:
		req.calls = 0
	default:
		req.calls++
	}
}

// takeStale reports whether the list went too long without an update, and
// starts the count over.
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

// startTodoRequest notes the list a new request starts from. Whatever the
// agent was blocked on, the user has now answered.
func (a *sessionAgent) startTodoRequest(ctx context.Context, sess session.Session) session.Session {
	if session.BlockedReason(sess.Todos) != "" {
		sess.Todos = slices.Clone(sess.Todos)
		for i := range sess.Todos {
			sess.Todos[i].Blocked = ""
		}
		saved, err := a.sessions.Save(ctx, sess)
		if err != nil {
			slog.Error("Failed to unblock todos", "session_id", sess.ID, "error", err)
		} else {
			sess = saved
		}
	}
	a.todoRequests.start(sess.ID, sess.Todos)
	return sess
}

// staleTodoNote returns a note telling the model what the user still sees
// when the list has not moved in a while, or "".
func (a *sessionAgent) staleTodoNote(ctx context.Context, sessionID string) string {
	if a.isSubAgent || !a.todoRequests.takeStale(sessionID) {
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
		"<system_reminder>The user's todo list still shows item %d, %q, as the current one. If that is out of date, update it with the todos tool along with your next tool calls. Otherwise carry on. Do not mention this reminder.</system_reminder>",
		current+1, sess.Todos[current].Content,
	)
}

// followUpTodos returns the call to queue when a turn ended with todos open
// and nothing that will wake the agent, or nil to let the turn end. There is
// no limit on how often: the model stops it by finishing or correcting the
// list, or by marking what it needs from the user.
func (a *sessionAgent) followUpTodos(ctx context.Context, call SessionAgentCall, reply *message.Message, steps int, agentTools []fantasy.AgentTool) *SessionAgentCall {
	if a.isSubAgent || call.DisableTools || reply.FinishReason() != message.FinishReasonEndTurn ||
		len(reply.ToolCalls()) > 0 || !slices.Contains(toolNames(agentTools), tools.TodosToolName) {
		return nil
	}
	// A prompt already waiting decides what happens next.
	if a.QueuedPrompts(call.SessionID) > 0 {
		return nil
	}
	sess, err := a.sessions.Get(ctx, call.SessionID)
	if err != nil {
		return nil
	}
	current := session.CurrentTodo(sess.Todos)
	// A list this request never touched is left over from other work.
	if current < 0 || session.BlockedReason(sess.Todos) != "" || !a.todoRequests.changed(call.SessionID, sess.Todos) {
		return nil
	}
	var work backgroundWork
	if a.backgroundWork != nil {
		work = a.backgroundWork(ctx, call.SessionID)
	}
	if work.agents > 0 {
		return nil
	}
	// Asked once and answered without doing anything: it waits on a job.
	if len(work.jobs) > 0 && call.continuation.kind == continuationFollowUp && steps <= 1 {
		return nil
	}
	slog.Info("Turn ended with open todos; asking the model to go on", "session_id", call.SessionID)
	return new(call.followUp(followUpPrompt(sess.Todos, current, work.jobs)))
}

func followUpPrompt(todos []session.Todo, current int, jobs []string) string {
	open := 0
	for _, todo := range todos {
		if todo.Status != session.TodoStatusCompleted {
			open++
		}
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "<system_reminder>Your turn ended with %d of %d todos open. Current: %d. %s\n", open, len(todos), current+1, todos[current].Content)
	sb.WriteString("Go on with it now. If the list is out of date, correct it with the todos tool. If you cannot go on without the user, call the todos tool with blocked saying what you need.")
	if len(jobs) > 0 {
		fmt.Fprintf(&sb, "\nStill running in the background: %s. If the open work depends on that finishing, just end your turn and you will be woken.", strings.Join(jobs, ", "))
	}
	sb.WriteString("\nDo not mention this reminder.</system_reminder>")
	return sb.String()
}

// backgroundWork reports what runs for sessionID and will report back to it.
func (c *coordinator) backgroundWork(ctx context.Context, sessionID string) backgroundWork {
	var work backgroundWork
	for _, entry := range c.dispatched.Seq2() {
		if entry.ParentSessionID == sessionID && entry.running() && !entry.stopping() {
			work.agents++
		}
	}
	// Only interactive sessions get job reports.
	if !c.isInteractive() {
		return work
	}
	root, err := c.roots.Resolve(ctx, c.sessions, sessionID)
	if err != nil {
		return work
	}
	for _, job := range shell.GetBackgroundShellManager().Jobs(shell.JobScope{Owner: c.shellOwner, Session: root}) {
		if !job.IsDone() {
			work.jobs = append(work.jobs, fmt.Sprintf("job %s (%s)", job.ID, tools.JobLabel(job)))
		}
	}
	return work
}
