package agent

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"

	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/message"
)

// continuationKind says why Crush queued a call again on its own, rather
// than the user sending it.
type continuationKind int

const (
	continuationNone continuationKind = iota
	// continuationResumed follows auto-compaction cutting a turn short
	// with tool calls still pending.
	continuationResumed
	// continuationNudged follows a reply that was only a tool call written
	// as text, so nothing ran.
	continuationNudged
	// continuationFollowUp follows a turn that left todos open.
	continuationFollowUp
)

// textToolCallNudge is the prompt of a nudged call.
const textToolCallNudge = "Your last reply wrote a tool call as plain text, so nothing ran. Make the tool call itself, then continue the task."

// continuation is what a call carries when Crush queues it again.
type continuation struct {
	kind continuationKind
	// stepsTaken counts the model steps earlier continuations of this call
	// already used, so MaxSteps bounds the whole turn across compactions.
	stepsTaken int
	// overflowRetried marks a call re-queued after the provider rejected the
	// request as too large, so a second rejection is reported, not retried.
	overflowRetried bool
	// firstStepCompactions counts compactions in a row that stopped this
	// request on its very first step.
	firstStepCompactions int
	// recall is the memory block recalled for this request.
	recall string
	// nudged is set once the request was nudged, which happens only once.
	nudged bool
	// followUp is the prompt of a continuationFollowUp call.
	followUp string
	// question is set while followUp asks the agent something about its work,
	// which its reply answers. joined is set once a prompt or report was added.
	question, joined bool
	// fromReport is set when a report started the turn, not the user.
	fromReport bool
	// replies are the answers given before each follow-up.
	replies []string
	// completedTools are the tools that succeeded in earlier turns.
	completedTools map[string]struct{}
}

// startsRequest reports whether the user sent the call, rather than Crush.
func (c SessionAgentCall) startsRequest() bool {
	return c.Report == nil && c.continuation.kind == continuationNone
}

// fullReply is last with the answers given before a follow-up ahead of it.
func (c SessionAgentCall) fullReply(last string) string {
	replies := slices.DeleteFunc(append(slices.Clone(c.continuation.replies), last), func(s string) bool {
		return strings.TrimSpace(s) == ""
	})
	return strings.Join(replies, "\n\n")
}

// deliveredTools is completed plus what succeeded in earlier turns.
func (c SessionAgentCall) deliveredTools(completed map[string]struct{}) map[string]struct{} {
	all := make(map[string]struct{}, len(completed)+len(c.continuation.completedTools))
	maps.Copy(all, completed)
	maps.Copy(all, c.continuation.completedTools)
	return all
}

// continueTurn returns the call to queue when a turn that ended by itself has
// more to do, or nil to let it end.
func (a *sessionAgent) continueTurn(genCtx context.Context, call SessionAgentCall, todos *todoTurn, reply *message.Message, toolNames []string, mustStop bool) *SessionAgentCall {
	if genCtx.Err() != nil {
		return nil
	}
	text := reply.Content().Text
	if !call.continuation.nudged && len(reply.ToolCalls()) == 0 && textToolCall(text, toolNames) {
		slog.Info("Reply was a tool call written as text; asking the model to make the call", "session_id", call.SessionID)
		return new(call.nudge())
	}
	if mustStop || call.DisableTools || !slices.Contains(toolNames, tools.TodosToolName) ||
		len(reply.ToolCalls()) > 0 || reply.FinishReason() != message.FinishReasonEndTurn {
		return nil
	}
	prompt := todos.followUp(genCtx)
	if prompt == "" {
		return nil
	}
	slog.Info("Turn ended with open todos; asking the model to go on", "session_id", call.SessionID)
	return new(call.followUp(prompt, text))
}

// maxFirstStepCompactions is how many compactions in a row may stop a
// request on its first step before Crush concludes the context window
// cannot hold the prompt, tools, and a summary.
const maxFirstStepCompactions = 2

// nudge returns the call to queue after a reply that only wrote a tool call
// as text. Attachments were already sent, so they are not sent again.
func (c SessionAgentCall) nudge() SessionAgentCall {
	next := c.continueAs(continuationNudged)
	next.continuation.nudged = true
	next.Attachments = nil
	return next
}

// followUp returns a call that continues open todos.
func (c SessionAgentCall) followUp(prompt, reply string) SessionAgentCall {
	next := c.continueAs(continuationFollowUp)
	next.continuation.followUp = prompt
	next.continuation.overflowRetried = false
	next.continuation.replies = append(slices.Clone(c.continuation.replies), reply)
	next.Attachments = nil
	return next
}

// ask returns a call that asks the agent about its work.
func (c SessionAgentCall) ask(question string) SessionAgentCall {
	next := c.followUp(question, "")
	next.continuation.question = true
	next.continuation.joined = false
	next.continuation.completedTools = nil
	return next
}

// resumeAfterCompaction returns the call to queue after compaction cut its
// turn short, counting compactions that left no room for even one step.
func (c SessionAgentCall) resumeAfterCompaction(firstStep bool) SessionAgentCall {
	next := c.continueAs(continuationResumed)
	next.continuation.firstStepCompactions = 0
	if firstStep && c.continuation.kind == continuationResumed {
		next.continuation.firstStepCompactions = c.continuation.firstStepCompactions + 1
	}
	return next
}

// retryAfterOverflow returns the call to queue after compacting a session
// whose request the provider rejected as too large.
func (c SessionAgentCall) retryAfterOverflow() SessionAgentCall {
	next := c.continueAs(continuationResumed)
	next.continuation.overflowRetried = true
	return next
}

// contextTooSmall reports whether a resumed request that overflowed on its
// first step should stop instead of compacting yet again.
func (c SessionAgentCall) contextTooSmall(firstStep bool) bool {
	return firstStep && c.continuation.kind == continuationResumed &&
		c.continuation.firstStepCompactions >= maxFirstStepCompactions
}

// modelPrompt is the prompt text the model sees. Prompt stays the user's
// request through every continuation.
func (c SessionAgentCall) modelPrompt() string {
	switch c.continuation.kind {
	case continuationNudged:
		return textToolCallNudge
	case continuationFollowUp:
		return c.continuation.followUp
	case continuationResumed:
		if c.continuation.question {
			return c.continuation.followUp
		}
		if c.continuation.fromReport {
			return "The session got too long and was summarized. Go on with the work that is left."
		}
		return fmt.Sprintf("The previous session was interrupted because it got too long, the initial user request was: `%s`", c.Prompt)
	default:
		return c.Prompt
	}
}

// continueAs returns the call queued again as kind: a new message, not the
// reply the original caller waits on. Crush wrote it, so it is hidden.
func (c SessionAgentCall) continueAs(kind continuationKind) SessionAgentCall {
	c.HiddenUserMessage = true
	c.continuation.kind = kind
	c.continuation.fromReport = c.continuation.fromReport || c.Report != nil
	c.Report = nil
	c.storePrompt, c.recovery = nil, nil
	return c
}

// enqueue queues a continuation ahead of the prompts already waiting, as they
// wait for the turn it continues to end, unless ctx, the context of that turn,
// was canceled. Cancel takes the same lock, so it either stops the turn here
// or clears the continuation.
func (a *sessionAgent) enqueue(ctx context.Context, call SessionAgentCall) error {
	mu := a.sessionMu(call.SessionID)
	mu.Lock()
	defer mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	waiting, _ := a.messageQueue.Get(call.SessionID)
	a.messageQueue.Set(call.SessionID, append([]SessionAgentCall{call}, waiting...))
	return nil
}
