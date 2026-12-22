package agent

import (
	"context"
	"log/slog"
	"maps"
	"sync/atomic"
)

type clientIDContextKey struct{}

// WithClientID returns ctx tagged with the client whose prompt the run under
// it answers, so [Coordinator.CancelClient] can find the run.
func WithClientID(ctx context.Context, clientID string) context.Context {
	return context.WithValue(ctx, clientIDContextKey{}, clientID)
}

func clientIDFromContext(ctx context.Context) string {
	id, _ := ctx.Value(clientIDContextKey{}).(string)
	return id
}

// runOwner is the client a turn runs for. The turn and the compactions it
// makes share one.
type runOwner struct {
	clientID string
	// left is set once CancelClient cancelled the turn.
	left atomic.Bool
}

type runOwnerContextKey struct{}

func runOwnerFromContext(ctx context.Context) *runOwner {
	owner, _ := ctx.Value(runOwnerContextKey{}).(*runOwner)
	return owner
}

// CancelClient cancels what clientID started in the session: its running
// turn, the prompts it queued and those not running yet. Unlike Cancel it
// leaves the turns and prompts of other clients alone.
func (a *sessionAgent) CancelClient(sessionID, clientID string) {
	if clientID == "" {
		return
	}
	mu := a.sessionMu(sessionID)
	mu.Lock()
	defer mu.Unlock()

	if ac, ok := a.activeRequests.Get(sessionID); ok && ac != nil && ac.owner != nil && ac.owner.clientID == clientID {
		ac.owner.left.Store(true)
		ac.cancel()
	}

	// As Cancel does, cover the prompts accepted but not running yet.
	a.acceptedMu.Lock()
	count, _ := a.acceptedRuns.Get(sessionID)
	mark := a.acceptSeqGen
	a.acceptedMu.Unlock()
	if count > 0 {
		existing, _ := a.clientCancelMarks.Get(sessionID)
		marks := maps.Clone(existing)
		if marks == nil {
			marks = make(map[string]uint64)
		}
		marks[clientID] = mark
		a.clientCancelMarks.Set(sessionID, marks)
	}

	queued, _ := a.messageQueue.Get(sessionID)
	var kept, dropped []SessionAgentCall
	for _, call := range queued {
		if call.ClientID == clientID {
			dropped = append(dropped, call)
		} else {
			kept = append(kept, call)
		}
	}
	if len(dropped) == 0 {
		return
	}
	if len(kept) == 0 {
		a.messageQueue.Del(sessionID)
	} else {
		a.messageQueue.Set(sessionID, kept)
	}
	a.settleDroppedCalls(dropped)
}

// canceledForClient reports whether CancelClient covers an accepted call.
// Callers must hold the session's dispatch mutex.
func (a *sessionAgent) canceledForClient(call SessionAgentCall) bool {
	marks, _ := a.clientCancelMarks.Get(call.SessionID)
	return call.ClientID != "" && call.Accepted.seq <= marks[call.ClientID]
}

// endTurn frees the session of the turn registered as ac, unless a newer
// turn holds it by now. A turn CancelClient cut short ends without handing
// off to the prompts other clients queued behind it, so the first of them
// takes the session over here, before a prompt sent meanwhile can.
func (a *sessionAgent) endTurn(ctx context.Context, sessionID string, ac *activeCancel) {
	mu := a.sessionMu(sessionID)
	mu.Lock()
	queued, _ := a.messageQueue.Get(sessionID)
	if len(queued) == 0 || !ac.owner.left.Load() || ctx.Err() != nil || a.heldByOther(sessionID, ac) {
		a.activeRequests.CompareAndDelete(sessionID, ac)
		mu.Unlock()
		return
	}
	runNext := a.startNext(ctx, queued)
	mu.Unlock()
	if _, err := runNext(); err != nil {
		slog.Error("Failed to run a prompt queued behind a cancelled turn", "session_id", sessionID, "error", err)
	}
}

// heldByOther reports whether the session's active turn is one other than ac.
func (a *sessionAgent) heldByOther(sessionID string, ac *activeCancel) bool {
	holder, held := a.activeRequests.Get(sessionID)
	return held && holder != ac
}
