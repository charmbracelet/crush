package agent

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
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

// interruptTimeout bounds the ending hooks left once CancelAll stops waiting
// for runs, so a slow script cannot hold the process open on exit. The hook
// runner adds up to a second for a hook that ignores its cancellation.
const interruptTimeout = 2 * time.Second

// turnHook is a turn's ending hook, which fires once: from the turn itself,
// or from CancelAll when it gives up on the run.
type turnHook struct {
	call SessionAgentCall
	// claimed is set by whoever gets to fire the hook.
	claimed atomic.Bool
	// started is closed once the TurnStart hooks are done.
	started chan struct{}
	// done is closed once nothing is left to fire.
	done chan struct{}
}

func newTurnHook(call SessionAgentCall) *turnHook {
	return &turnHook{call: call, started: make(chan struct{}), done: make(chan struct{})}
}

// claim reports whether the ending hook is the caller's to fire.
func (t *turnHook) claim() bool {
	return t.claimed.CompareAndSwap(false, true)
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

// startTurnHook fires TurnStart and tracks the turn until dropTurnHook.
func (a *sessionAgent) startTurnHook(ctx context.Context, t *turnHook) {
	defer close(t.started)
	a.turnHooks.Set(t, struct{}{})
	a.fireTurnHook(ctx, t.call, hooks.Event{Name: hooks.EventTurnStart})
}

// endTurnHook fires a turn's ending hook unless it is already claimed.
func (a *sessionAgent) endTurnHook(ctx context.Context, t *turnHook, ev hooks.Event) {
	if t.claim() {
		a.fireClaimedHook(ctx, t, ev)
	}
}

// fireClaimedHook fires the ending hook its caller claimed. Once CancelAll
// stops waiting for runs, the hook has interruptTimeout left.
func (a *sessionAgent) fireClaimedHook(ctx context.Context, t *turnHook, ev hooks.Event) {
	defer a.dropTurnHook(t)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(a.quitting, func() { time.AfterFunc(interruptTimeout, cancel) })()
	a.fireTurnHook(ctx, t.call, ev)
}

// dropTurnHook stops tracking a turn. It is safe to repeat.
func (a *sessionAgent) dropTurnHook(t *turnHook) {
	if _, tracked := a.turnHooks.Take(t); tracked {
		close(t.done)
	}
}

// interruptBusyRuns fires Interrupt for every turn that has not claimed its
// ending hook, and waits for the hooks of those that have. They all share one
// deadline, so none adds to the wait.
func (a *sessionAgent) interruptBusyRuns() {
	a.quit()
	ctx, cancel := context.WithTimeout(context.Background(), interruptTimeout)
	defer cancel()
	var wg sync.WaitGroup
	for t := range a.turnHooks.Seq2() {
		wg.Go(func() {
			// Interrupt never precedes the turn's TurnStart.
			select {
			case <-t.started:
			case <-ctx.Done():
				return
			}
			a.endTurnHook(ctx, t, hooks.Event{Name: hooks.EventInterrupt})
			select {
			case <-t.done:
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
