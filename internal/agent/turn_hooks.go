package agent

import (
	"context"
	"errors"
	"log/slog"
	"sync"

	"github.com/charmbracelet/crush/internal/hooks"
	"github.com/charmbracelet/crush/internal/message"
)

// ErrCompactionBlocked is returned by Summarize when a PreCompact hook
// blocks compaction. The conversation is left as it was.
var ErrCompactionBlocked = errors.New("compaction blocked by hook")

// Compaction triggers reported to PreCompact and PostCompact hooks.
const (
	compactTriggerAuto   = "auto"
	compactTriggerManual = "manual"
)

// turnHook tracks one top-level turn that fired TurnStart and has not
// yet fired its ending hook. Shutdown can claim it to fire Interrupt
// when the run is still busy after CancelAll gives up, and Run then
// skips its own ending hook for that turn.
type turnHook struct {
	call SessionAgentCall

	mu    sync.Mutex
	ended bool
}

// claim marks the turn's ending hook as spoken for and reports whether
// the caller won the claim.
func (t *turnHook) claim() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.ended {
		return false
	}
	t.ended = true
	return true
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

// startTurnHook fires TurnStart for a top-level turn and registers it so
// Shutdown can interrupt the run if it outlives CancelAll.
func (a *sessionAgent) startTurnHook(ctx context.Context, call SessionAgentCall) *turnHook {
	if call.NonInteractive {
		return nil
	}
	t := &turnHook{call: call}
	// Hold the lock across TurnStart so a concurrent shutdown interrupt
	// waits for it and cannot fire before TurnStart.
	t.mu.Lock()
	a.turnHooks.Set(call.SessionID, t)
	func() {
		defer t.mu.Unlock()
		a.fireTurnHook(ctx, call, hooks.Event{Name: hooks.EventTurnStart})
	}()
	return t
}

// endTurnHook fires a turn's ending hook unless Shutdown already claimed
// it, and stops tracking the turn.
func (a *sessionAgent) endTurnHook(ctx context.Context, t *turnHook, ev hooks.Event) {
	if !a.claimTurnHook(t) {
		return
	}
	a.fireTurnHook(ctx, t.call, ev)
}

// claimTurnHook marks the turn's ending hook as claimed and stops
// tracking it. It reports whether the caller won the claim.
func (a *sessionAgent) claimTurnHook(t *turnHook) bool {
	if t == nil || !t.claim() {
		return false
	}
	a.turnHooks.CompareAndDelete(t.call.SessionID, t)
	return true
}

// discardTurnHook stops tracking a turn that returned without firing an
// ending hook of its own. It yields to Shutdown if Shutdown claimed the
// turn first.
func (a *sessionAgent) discardTurnHook(t *turnHook) {
	a.claimTurnHook(t)
}

// interruptBusyRuns fires Interrupt for every top-level turn that has
// started and not yet fired an ending hook. Shutdown calls it after
// CancelAll gives up waiting so Interrupt still precedes SessionEnd even
// when a run is stuck on a final write.
func (a *sessionAgent) interruptBusyRuns() {
	for t := range a.turnHooks.Seq() {
		if !a.claimTurnHook(t) {
			continue
		}
		slog.Warn("Firing Interrupt hook on shutdown for agent run still busy",
			"session_id", t.call.SessionID)
		a.fireTurnHook(context.Background(), t.call, hooks.Event{Name: hooks.EventInterrupt})
	}
}

// turnEndEvent names how a turn ended so exactly one hook fires for it:
// Interrupt when the user cancelled, StopFailure when the provider
// failed, and TurnEnd otherwise.
func turnEndEvent(err error, assistant *message.Message) hooks.Event {
	switch {
	case errors.Is(err, context.Canceled):
		return hooks.Event{Name: hooks.EventInterrupt}
	case err != nil:
		return hooks.Event{Name: hooks.EventStopFailure, Error: err.Error()}
	}
	ev := hooks.Event{Name: hooks.EventTurnEnd}
	if assistant != nil {
		ev.LastAssistantMessage = new(assistant.Content().String())
	}
	return ev
}
