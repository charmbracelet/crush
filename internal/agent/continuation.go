package agent

import (
	"context"
	"fmt"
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
	// continuationFollowUp follows a turn that ended with open todos and
	// nothing running that would wake the agent.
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
	// nudged is set once the request was nudged, which happens only once.
	nudged bool
	// followUp is the prompt of a continuationFollowUp call.
	followUp string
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

// followUp returns the call to queue after a turn that left todos open. The
// prompt is Crush's own, so it stays out of the visible transcript.
func (c SessionAgentCall) followUp(prompt string) SessionAgentCall {
	next := c.continueAs(continuationFollowUp)
	next.continuation.followUp = prompt
	next.Attachments = nil
	next.HiddenUserMessage = true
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

// modelPrompt is the prompt text the model and the transcript see. Prompt
// stays the user's request through every continuation.
func (c SessionAgentCall) modelPrompt() string {
	switch c.continuation.kind {
	case continuationNudged:
		return textToolCallNudge
	case continuationFollowUp:
		return c.continuation.followUp
	case continuationResumed:
		return fmt.Sprintf("The previous session was interrupted because it got too long, the initial user request was: `%s`", c.Prompt)
	default:
		return c.Prompt
	}
}

// continueAs returns the call queued again as kind: a new message, not the
// reply the original caller waits on.
func (c SessionAgentCall) continueAs(kind continuationKind) SessionAgentCall {
	c.continuation.kind = kind
	c.Report = nil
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
