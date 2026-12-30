package agent

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"charm.land/fantasy"

	"github.com/charmbracelet/crush/internal/agent/notify"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/redact"
)

// sessionLease marks a session as being worked on. One lease covers a turn,
// its compaction, and every queued turn after it, so the session never looks
// idle in between. clientID, ctx and cancel belong to the work in progress
// and change only under the session's dispatch mutex.
type sessionLease struct {
	sessionID string
	// clientID names the client whose prompt is being worked on, if one is.
	clientID string
	ctx      context.Context
	cancel   context.CancelFunc
}

// lease registers an idle session as being worked on. The caller holds the
// session's dispatch mutex and has checked that it is idle.
func (a *sessionAgent) lease(ctx context.Context, sessionID, clientID string) *sessionLease {
	l := &sessionLease{sessionID: sessionID, clientID: clientID}
	l.ctx, l.cancel = context.WithCancel(ctx)
	a.activeRequests.Set(sessionID, l)
	return l
}

// release ends l. It is safe to repeat: a newer lease is left alone.
func (a *sessionAgent) release(l *sessionLease) {
	l.cancel()
	a.activeRequests.CompareAndDelete(l.sessionID, l)
}

// admit decides whether call runs now. A nil lease means it does not: it was
// queued behind the running turn, refused, or canceled before it started.
func (a *sessionAgent) admit(ctx context.Context, call SessionAgentCall) (*sessionLease, error) {
	mu := a.sessionMu(call.SessionID)
	mu.Lock()
	var (
		lease    *sessionLease
		err      error
		canceled bool
	)
	switch {
	case call.Accepted != nil && (a.canceledBySeq(call.SessionID, call.Accepted.seq) || a.canceledForClient(call)):
		canceled = true
	case a.HasActiveTurn(call.SessionID):
		a.enqueueCall(call)
	case call.QueueOnly:
		err = ErrSessionIdle
	default:
		lease = a.lease(ctx, call.SessionID, call.ClientID)
	}
	call.Accepted.Close()
	mu.Unlock()

	if canceled {
		err = a.persistCanceledTurn(ctx, call, false)
		complete := notify.RunComplete{SessionID: call.SessionID, RunID: call.RunID, Cancelled: true}
		if err != nil {
			complete.Error = err.Error()
		}
		a.publishRunComplete(ctx, call, complete)
	}
	return lease, err
}

// whileIdle runs work with the session leased, then the turns queued behind
// it. It returns [ErrSessionBusy] when the session is not idle.
func (a *sessionAgent) whileIdle(ctx context.Context, sessionID string, work func(context.Context) error) error {
	ctx = a.withRedaction(ctx)
	mu := a.sessionMu(sessionID)
	mu.Lock()
	if a.HasPendingWork(sessionID) {
		mu.Unlock()
		return ErrSessionBusy
	}
	lease := a.lease(ctx, sessionID, "")
	mu.Unlock()
	defer a.release(lease)

	err := work(lease.ctx)
	// The prompts queued meanwhile are not the caller's, so they run even
	// when it hangs up.
	ctx = context.WithoutCancel(ctx)
	_, queuedErr := a.runTurns(ctx, lease, a.nextCall(ctx, lease))
	return cmp.Or(err, queuedErr)
}

// runTurns runs call and then every call queued behind it. It accumulates
// results across turns in order and returns the first error, as a [*TurnError],
// so a failure is reported to the caller even when a queued turn succeeds
// after it.
func (a *sessionAgent) runTurns(ctx context.Context, lease *sessionLease, call *SessionAgentCall) (result *fantasy.AgentResult, err error) {
	for call != nil {
		out := a.runTurn(ctx, lease.ctx, *call)
		a.releaseIfDone(lease)
		a.announceTurn(ctx, *call, out)
		next := a.nextCall(ctx, lease)
		a.completeTurn(ctx, *call, out, next != nil)
		result = mergeTurnResults(result, out.result)
		if err == nil && out.err != nil {
			err = &TurnError{RunID: call.RunID, Err: out.err}
		}
		call = next
	}
	return result, err
}

func mergeTurnResults(prev, next *fantasy.AgentResult) *fantasy.AgentResult {
	if prev == nil {
		return next
	}
	if next == nil {
		return prev
	}
	merged := *next
	merged.Steps = append(slices.Clone(prev.Steps), next.Steps...)
	merged.TotalUsage = addUsage(prev.TotalUsage, next.TotalUsage)
	merged.Response = mergeResponses(prev.Response, next.Response)
	return &merged
}

func mergeResponses(prev, next fantasy.Response) fantasy.Response {
	merged := next
	merged.FinishReason = cmp.Or(next.FinishReason, prev.FinishReason)
	merged.Usage = addUsage(prev.Usage, next.Usage)
	merged.Warnings = append(slices.Clone(prev.Warnings), next.Warnings...)
	if merged.ProviderMetadata == nil {
		merged.ProviderMetadata = prev.ProviderMetadata
	}
	merged.Content = mergeResponseContent(prev.Content, next.Content)
	return merged
}

// mergeResponseContent joins text from consecutive turns in order because
// ResponseContent.Text() returns only the first TextContent element.
func mergeResponseContent(prev, next fantasy.ResponseContent) fantasy.ResponseContent {
	prevText := prev.Text()
	nextText := next.Text()
	switch {
	case prevText == "":
		return next
	case nextText == "":
		return prev
	default:
		out := fantasy.ResponseContent{fantasy.TextContent{Text: prevText + "\n\n" + nextText}}
		for _, c := range prev {
			if c.GetType() != fantasy.ContentTypeText {
				out = append(out, c)
			}
		}
		for _, c := range next {
			if c.GetType() != fantasy.ContentTypeText {
				out = append(out, c)
			}
		}
		return out
	}
}

func addUsage(a, b fantasy.Usage) fantasy.Usage {
	return fantasy.Usage{
		InputTokens:         a.InputTokens + b.InputTokens,
		OutputTokens:        a.OutputTokens + b.OutputTokens,
		TotalTokens:         a.TotalTokens + b.TotalTokens,
		ReasoningTokens:     a.ReasoningTokens + b.ReasoningTokens,
		CacheCreationTokens: a.CacheCreationTokens + b.CacheCreationTokens,
		CacheReadTokens:     a.CacheReadTokens + b.CacheReadTokens,
	}
}

// releaseIfDone ends l when nothing is queued behind it, so that observers of
// the turn's end see an idle session. Otherwise the session stays busy: a
// prompt sent now waits behind the queue, and a cancel still clears it.
func (a *sessionAgent) releaseIfDone(l *sessionLease) {
	mu := a.sessionMu(l.sessionID)
	mu.Lock()
	defer mu.Unlock()
	if a.QueuedPrompts(l.sessionID) == 0 {
		a.dropStaleMark(l.sessionID)
		a.release(l)
	}
}

// dropStaleMark forgets a cancel once the calls it covers are settled. A mark
// still covers calls accepted but not yet admitted.
func (a *sessionAgent) dropStaleMark(sessionID string) {
	if !a.hasAccepted(sessionID) {
		a.cancelMark.Del(sessionID)
	}
}

// nextCall hands the session from the work that just ended to the first
// queued call, or releases it when there is none. Every way work ends comes
// through here, so a queued call is never left behind.
func (a *sessionAgent) nextCall(ctx context.Context, lease *sessionLease) *SessionAgentCall {
	id := lease.sessionID
	mu := a.sessionMu(id)
	mu.Lock()
	// Once released the session may be another's, and so is its queue.
	if held, _ := a.activeRequests.Get(id); held != lease {
		mu.Unlock()
		return nil
	}
	lease.cancel()
	dead := ctx.Err() != nil
	queued, _ := a.messageQueue.Get(id)
	var keep, drop []SessionAgentCall
	for _, q := range queued {
		// Nothing can run once ctx is dead, so settle the calls somebody is
		// waiting on and leave the rest for the session's next turn.
		if a.canceledBySeq(id, q.acceptSeq) || (dead && q.RunID != "") {
			drop = append(drop, q)
		} else {
			keep = append(keep, q)
		}
	}
	a.dropStaleMark(id)
	var next *SessionAgentCall
	if len(keep) > 0 && !dead {
		next, keep = &keep[0], keep[1:]
		lease.clientID = next.ClientID
		lease.ctx, lease.cancel = context.WithCancel(ctx)
	} else {
		a.release(lease)
	}
	a.setQueue(id, keep)
	mu.Unlock()

	a.settleDroppedCalls(drop)
	return next
}

// turnOutcome is how a turn ended.
type turnOutcome struct {
	result *fantasy.AgentResult
	err    error
	// assistant is the turn's last assistant message, nil if it wrote none.
	assistant    *message.Message
	sessionTitle string
	// continued is set when the call was queued again to go on, which leaves
	// its ending to the turn that finishes it.
	continued bool
}

// announceTurn tells observers that a turn succeeded.
func (a *sessionAgent) announceTurn(ctx context.Context, call SessionAgentCall, out turnOutcome) {
	if out.err != nil {
		return
	}
	if out.assistant != nil && !out.continued {
		a.fireTurnHook(ctx, call, turnEndEvent(nil, out.assistant))
	}
	if !call.NonInteractive && a.notify != nil {
		a.notify.Publish(pubsub.CreatedEvent, notify.Notification{
			SessionID:    call.SessionID,
			SessionTitle: out.sessionTitle,
			Type:         notify.TypeAgentFinished,
		})
	}
}

// completeTurn tells whoever waits on a turn how it ended. handedOff is set
// when another turn follows.
func (a *sessionAgent) completeTurn(ctx context.Context, call SessionAgentCall, out turnOutcome, handedOff bool) {
	// Without a RunID nobody waits on this turn in particular, and the turn
	// that follows announces the end of the session's work.
	settled := handedOff || call.RunID != "" || call.OnComplete != nil
	if out.continued && settled || handedOff && call.RunID == "" {
		return
	}
	complete := notify.RunComplete{SessionID: call.SessionID, RunID: call.RunID, Cancelled: ctx.Err() != nil}
	if out.assistant != nil {
		complete.MessageID = out.assistant.ID
		complete.Text = out.assistant.Content().String()
	}
	if out.err != nil {
		complete.Error = out.err.Error()
		complete.Cancelled = errors.Is(out.err, context.Canceled)
	}
	a.publishRunComplete(ctx, call, complete)
	if out.err != nil && !complete.Cancelled && call.RunID != "" && a.notify != nil {
		a.notify.Publish(pubsub.CreatedEvent, notify.Notification{
			SessionID: call.SessionID,
			RunID:     call.RunID,
			Type:      notify.TypeAgentError,
			Message:   complete.Error,
		})
	}
}

// failTurn records how a failed or canceled turn ended and returns the error
// to report for it.
func (a *sessionAgent) failTurn(ctx context.Context, call SessionAgentCall, assistant *message.Message, err error, completedTools map[string]struct{}) error {
	canceled := errors.Is(err, context.Canceled)
	slog.Info("Agent stream returned error",
		"error", err.Error(),
		"error_type", fmt.Sprintf("%T", err),
		"oauth", call.Model.OAuth,
		"is_cancel", canceled)
	// Fire once the turn's final state is written, and outlive the canceled
	// run context.
	defer a.fireTurnHook(context.WithoutCancel(ctx), call, turnEndEvent(err, assistant))
	if assistant == nil {
		// Canceled before the first step created an assistant message, so
		// leave a record of the cancellation.
		if canceled {
			return cmp.Or(a.persistCanceledTurn(ctx, call, true), err)
		}
		return err
	}
	assistant.FinishThinking()
	assistant.AddFinish(turnFailure(err, call.Model, canceled))
	writeCtx, cancel := finalWrites(ctx)
	defer cancel()
	if updateErr := a.messages.Update(writeCtx, *assistant); updateErr != nil {
		return updateErr
	}
	// A channel-originated turn has no caller watching the error, so tell
	// the channel side instead of leaving the sender hanging.
	if channelErrorReplyWanted(call.Channel, err) {
		a.sendChannelReply(ctx, call,
			"Something went wrong while handling your message. Please try again.",
			completedTools)
	}
	return err
}

// finalWrites returns a context for writes that must land even though the
// work they record was canceled.
func finalWrites(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
}

// withRedaction carries the user's redaction setting on ctx.
func (a *sessionAgent) withRedaction(ctx context.Context) context.Context {
	if a.cfg == nil {
		return ctx
	}
	return redact.WithEnabled(ctx, a.cfg.Config().Options.SecretsRedacted())
}
