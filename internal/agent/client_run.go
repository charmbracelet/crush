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

// runQueuedAfterClient runs the prompts other clients queued behind a turn
// CancelClient cancelled, which ends without handing off to them.
func (a *sessionAgent) runQueuedAfterClient(ctx context.Context, sessionID string, owner *runOwner) {
	if !owner.left.Load() || ctx.Err() != nil {
		return
	}
	mu := a.sessionMu(sessionID)
	mu.Lock()
	queued, _ := a.messageQueue.Get(sessionID)
	if len(queued) == 0 || a.HasActiveTurn(sessionID) {
		mu.Unlock()
		return
	}
	next := queued[0]
	a.messageQueue.Set(sessionID, queued[1:])
	next.Accepted = a.BeginAccepted(sessionID)
	mu.Unlock()
	if _, err := a.Run(ctx, next); err != nil {
		slog.Error("Failed to run a prompt queued behind a cancelled turn", "session_id", sessionID, "error", err)
	}
}
