package agent

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/charmbracelet/crush/internal/hooks"
)

// ErrCompactionBlocked is returned by Summarize when a PreCompact hook
// blocks compaction. The conversation is left as it was.
var ErrCompactionBlocked = errors.New("compaction blocked by hook")

// Compaction triggers reported to PreCompact and PostCompact hooks.
const (
	compactTriggerAuto   = "auto"
	compactTriggerManual = "manual"
)

// interruptTimeout bounds the Interrupt hooks of every run CancelAll gives
// up on, so a slow script cannot hold the process open on exit.
const interruptTimeout = 2 * time.Second

// turnHook is a turn's ending hook, which fires once: from the turn itself,
// or from CancelAll when it gives up on the run. Removing it from turnHooks
// claims it.
type turnHook struct {
	call SessionAgentCall
	// started is closed once the TurnStart hooks are done.
	started chan struct{}
}

// fireTurnHook runs one hook for a top-level turn. Subagent turns (the
// task tool, agentic_fetch, etc.) are skipped so a delegated turn does
// not fire the user's hook N times, matching the subagent exclusion
// applied to tool hooks.
func (a *sessionAgent) fireTurnHook(ctx context.Context, call SessionAgentCall, ev hooks.Event) {
	if call.NonInteractive {
		return
	}
	ev.SessionID = call.SessionID
	a.hooks.Run(ctx, ev)
}

// startTurnHook fires TurnStart and tracks the turn until its ending hook is
// claimed.
func (a *sessionAgent) startTurnHook(ctx context.Context, call SessionAgentCall) *turnHook {
	t := &turnHook{call: call, started: make(chan struct{})}
	defer close(t.started)
	a.turnHooks.Set(call.SessionID, t)
	a.fireTurnHook(ctx, call, hooks.Event{Name: hooks.EventTurnStart})
	return t
}

// endTurnHook fires a turn's ending hook unless it is already claimed.
func (a *sessionAgent) endTurnHook(ctx context.Context, t *turnHook, ev hooks.Event) {
	if a.claimTurnHook(t) {
		a.fireTurnHook(ctx, t.call, ev)
	}
}

// claimTurnHook reports whether a turn's ending hook is the caller's to fire.
func (a *sessionAgent) claimTurnHook(t *turnHook) bool {
	return a.turnHooks.CompareAndDelete(t.call.SessionID, t)
}

// interruptBusyRuns fires Interrupt for every turn still waiting for its
// ending hook. The runs share one deadline, so none adds to the wait.
func (a *sessionAgent) interruptBusyRuns() {
	ctx, cancel := context.WithTimeout(context.Background(), interruptTimeout)
	defer cancel()
	var wg sync.WaitGroup
	for t := range a.turnHooks.Seq() {
		wg.Go(func() {
			// Interrupt never precedes the turn's TurnStart.
			select {
			case <-t.started:
				a.endTurnHook(ctx, t, hooks.Event{Name: hooks.EventInterrupt})
			case <-ctx.Done():
			}
		})
	}
	wg.Wait()
}

// turnEndEvent names how a turn ended so exactly one hook fires for it:
// Interrupt when the user cancelled, StopFailure when the provider
// failed, and TurnEnd otherwise.
func turnEndEvent(err error, reply string) hooks.Event {
	switch {
	case errors.Is(err, context.Canceled):
		return hooks.Event{Name: hooks.EventInterrupt}
	case err != nil:
		return hooks.Event{Name: hooks.EventStopFailure, Error: err.Error()}
	}
	return hooks.Event{Name: hooks.EventTurnEnd, LastAssistantMessage: &reply}
}
