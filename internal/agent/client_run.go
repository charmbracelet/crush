package agent

import (
	"context"
	"maps"
)

type clientIDContextKey struct{}

type clientEnvironContextKey struct{}

// WithClientEnviron returns ctx carrying the environment of the client whose
// prompt the run under it answers. Commands start from it once the prompt's
// turn runs, which can be long after it was sent.
func WithClientEnviron(ctx context.Context, environ []string) context.Context {
	return context.WithValue(ctx, clientEnvironContextKey{}, environ)
}

func clientEnvironFromContext(ctx context.Context) []string {
	environ, _ := ctx.Value(clientEnvironContextKey{}).([]string)
	return environ
}

// WithClientID returns ctx tagged with the client whose prompt the run under
// it answers, so [Coordinator.CancelClient] can find the run.
func WithClientID(ctx context.Context, clientID string) context.Context {
	return context.WithValue(ctx, clientIDContextKey{}, clientID)
}

func clientIDFromContext(ctx context.Context) string {
	id, _ := ctx.Value(clientIDContextKey{}).(string)
	return id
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

	if l, ok := a.activeRequests.Get(sessionID); ok && l.clientID == clientID {
		l.cancel()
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
	a.setQueue(sessionID, kept)
	a.settleDroppedCalls(dropped)
}

// canceledForClient reports whether CancelClient covers an accepted call.
// Callers must hold the session's dispatch mutex.
func (a *sessionAgent) canceledForClient(call SessionAgentCall) bool {
	marks, _ := a.clientCancelMarks.Get(call.SessionID)
	return call.ClientID != "" && call.Accepted.seq <= marks[call.ClientID]
}
