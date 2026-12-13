package agent

import "fmt"

// continuationKind says why Crush queued a call again on its own, rather
// than the user sending it.
type continuationKind int

const (
	continuationNone continuationKind = iota
	// continuationResumed follows auto-compaction cutting a turn short
	// with tool calls still pending.
	continuationResumed
)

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
}

// maxFirstStepCompactions is how many compactions in a row may stop a
// request on its first step before Crush concludes the context window
// cannot hold the prompt, tools, and a summary.
const maxFirstStepCompactions = 2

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

// enqueue queues call after any prompts already waiting for its session.
func (a *sessionAgent) enqueue(call SessionAgentCall) {
	existing, _ := a.messageQueue.Get(call.SessionID)
	a.messageQueue.Set(call.SessionID, append(existing, call))
}
