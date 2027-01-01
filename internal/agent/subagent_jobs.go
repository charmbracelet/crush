package agent

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/charmbracelet/crush/internal/shell"
)

// runKeeper sees every turn of a run and says when the run is over, so that
// it can stay open between turns.
type runKeeper interface {
	turnEnded(call SessionAgentCall, out turnOutcome)
	// next returns a call that follows call, or whether to wait for one.
	next(ctx context.Context, call SessionAgentCall) (next *SessionAgentCall, wait bool)
}

// keepOpenPoll is how often a waiting run looks for work. A killed job ends
// without a report, so nothing would announce it.
const keepOpenPoll = 100 * time.Millisecond

// keepOpen holds the session after call until another is queued, or keeper
// says that none will come.
func (a *sessionAgent) keepOpen(ctx context.Context, keeper runKeeper, call SessionAgentCall) {
	ticker := time.NewTicker(keepOpenPoll)
	defer ticker.Stop()
	for ctx.Err() == nil && a.QueuedPrompts(call.SessionID) == 0 {
		next, wait := keeper.next(ctx, call)
		if next != nil {
			// This only fails once ctx is canceled, which ends the run.
			_ = a.enqueue(ctx, *next)
			return
		}
		if !wait {
			return
		}
		select {
		case <-ctx.Done():
		case <-ticker.C:
		}
	}
}

type keeperPhase int

const (
	keeperWorking keeperPhase = iota
	// keeperWaiting follows the subagent saying that it needs its jobs.
	keeperWaiting
	keeperOver
)

// subAgentKeeper keeps a subagent's run open while a job it needs is running.
type subAgentKeeper struct {
	c     *coordinator
	phase keeperPhase
	// turn and err are how the last turn that gave an answer, or failed to,
	// ended. answer is the last full one.
	turn   subAgentTurn
	err    error
	answer string
	turns  int
	// unclear is set once a reply to the question could not be read.
	unclear bool
}

func (k *subAgentKeeper) turnEnded(call SessionAgentCall, out turnOutcome) {
	if call.continuation.question && k.readReply(call, out) {
		return
	}
	turn := subAgentTurn{result: out.result, stepLimited: call.stepLimit != nil && call.stepLimit.Load()}
	_, stop := classifySubAgentStop(turn)
	k.turns++
	k.unclear = false
	k.phase = keeperOver
	if k.err = out.err; k.err != nil || stop != subAgentStopReport {
		k.turn = turn
		k.turn.earlier = k.answer
		return
	}
	k.phase = keeperWorking
	// A turn that says nothing does not take the answer back.
	if text := replyText(out); text != "" || k.answer == "" {
		k.turn, k.answer = turn, text
	}
}

// readReply takes a reply to [stillWaitingPrompt]. It returns false for one
// that is an answer of its own, which takes more than the question to prompt.
func (k *subAgentKeeper) readReply(call SessionAgentCall, out turnOutcome) bool {
	if out.err != nil {
		k.phase = keeperOver
		return !out.joined
	}
	text := replyText(out)
	reply, bare := readJobReply(text)
	worked := len(call.deliveredTools(out.completedTools)) > 0
	switch {
	case reply == jobReplyWaiting:
		k.phase, k.unclear = keeperWaiting, false
	case reply == jobReplyDone && (bare || !out.joined):
		k.phase = keeperOver
	case text != "" && (out.joined || worked):
		return false
	case k.unclear:
		k.phase = keeperOver
	default:
		k.phase, k.unclear = keeperWorking, true
	}
	return true
}

func (k *subAgentKeeper) next(ctx context.Context, call SessionAgentCall) (*SessionAgentCall, bool) {
	if k.phase == keeperOver {
		return nil, false
	}
	work := k.c.backgroundWork(ctx, call.SessionID)
	switch {
	case work.agents > 0:
		return nil, true
	case len(work.jobs) == 0:
		return nil, false
	case k.phase == keeperWaiting:
		return nil, true
	}
	return new(call.ask(stillWaitingPrompt(work.jobs))), false
}

func replyText(out turnOutcome) string {
	if out.result == nil {
		return ""
	}
	return strings.TrimSpace(out.result.Response.Content.Text())
}

// runSubAgentToEnd runs a subagent until it has its answer, and stops the jobs
// it leaves behind.
func (c *coordinator) runSubAgentToEnd(ctx context.Context, agent SessionAgent, call SessionAgentCall) (subAgentTurn, error) {
	if !c.isInteractive() {
		return c.runSubAgentTurn(ctx, agent, call)
	}
	defer c.stopJobsOf(call.SessionID)
	keeper := &subAgentKeeper{c: c}
	call.keeper = keeper
	turn, err := c.runSubAgentTurn(ctx, agent, call)
	if keeper.turns == 0 {
		return turn, err
	}
	return keeper.turn, keeper.err
}

// turnRecorder is a keeper that ends the run as usual and keeps every turn.
type turnRecorder struct{ turns []subAgentTurn }

func (r *turnRecorder) turnEnded(_ SessionAgentCall, out turnOutcome) {
	if out.err == nil {
		r.turns = append(r.turns, subAgentTurn{result: out.result})
	}
}

func (r *turnRecorder) next(context.Context, SessionAgentCall) (*SessionAgentCall, bool) {
	return nil, false
}

// stopJobsOf stops what a subagent left running.
func (c *coordinator) stopJobsOf(sessionID string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	shell.GetBackgroundShellManager().KillStartedIn(ctx, sessionID)
}

type jobReply int

const (
	jobReplyUnclear jobReply = iota
	jobReplyWaiting
	jobReplyDone
)

var (
	waitingReply = regexp.MustCompile(`^(i('m| am|'ll| will) )?(still )?wait(ing)?( (for|on|until)\b|[.,:;!]|$)`)
	doneReply    = regexp.MustCompile(`^((i'm|i am|all) )?done\b`)
)

// readJobReply reads a reply to [stillWaitingPrompt]. Models dress the word up,
// as in "Still waiting for the tests." It is bare when nothing else is said.
func readJobReply(text string) (reply jobReply, bare bool) {
	text = strings.ToLower(strings.Trim(strings.ReplaceAll(text, "’", "'"), " \n\t.!`*\"'"))
	switch {
	case waitingReply.MatchString(text):
		return jobReplyWaiting, text == "waiting"
	case doneReply.MatchString(text):
		return jobReplyDone, text == "done"
	}
	return jobReplyUnclear, false
}

// stillWaitingPrompt asks about jobs that outlive a turn, as a server would
// otherwise keep the subagent open forever.
func stillWaitingPrompt(jobs []runningJob) string {
	names := make([]string, len(jobs))
	for i, job := range jobs {
		names[i] = job.name
	}
	return fmt.Sprintf(`<system_reminder>Your turn ended while this is still running: %s.
- If you need its result, reply with only the word: waiting. You will get its report when it finishes.
- If your answer is complete without it, reply with only the word: done. It is stopped, and your previous message is what the parent agent gets.</system_reminder>`, strings.Join(names, ", "))
}
