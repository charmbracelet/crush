package agent

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"sync/atomic"
	"time"

	"charm.land/fantasy/v2"
)

// timeoutKind is which request budget ran out.
type timeoutKind int

const (
	// The zero kind is a non-streaming request that ran past its budget.
	_ timeoutKind = iota
	// timeoutFirstPart is a stream that sent nothing before its first part.
	timeoutFirstPart
	// timeoutIdle is a stream that went silent after it started answering.
	timeoutIdle
	// timeoutStalled is a stream that sent only keepalives for its budget.
	timeoutStalled
)

// timeoutMessages holds each kind's log and UI wording, given the budget.
var timeoutMessages = [...]struct{ log, user string }{
	0:                {"LLM request timed out after %s", "The model did not respond within %s."},
	timeoutFirstPart: {"LLM stream sent no first part within %s", "The model did not send any data within %s."},
	timeoutIdle:      {"LLM stream received no data for %s", "The model stopped sending data for %s."},
	timeoutStalled:   {"LLM stream sent only keepalives for %s", "The connection stayed open but the model sent nothing for %s."},
}

// requestTimeoutError reports an exhausted budget; it never wraps a context error.
type requestTimeoutError struct {
	timeout time.Duration
	kind    timeoutKind
	cause   error
}

func (e *requestTimeoutError) Error() string {
	msg := fmt.Sprintf(timeoutMessages[e.kind].log, e.timeout)
	if e.cause != nil {
		return msg + ": " + e.cause.Error()
	}
	return msg
}

func (e *requestTimeoutError) Unwrap() error { return e.cause }

// IsRetryable reports that an exhausted request budget is worth retrying:
// silence usually means the network dropped.
func (e *requestTimeoutError) IsRetryable() bool { return true }

// userMessage explains the timeout in the UI and how to change the limit.
func (e *requestTimeoutError) userMessage() string {
	const hint = "Increase the limit with \"option request-timeout SECONDS\" or set it to 0 to disable the timeout."
	return fmt.Sprintf(timeoutMessages[e.kind].user, e.timeout) + " " + hint
}

// defaultFirstPartTimeout floors the first-part wait, which covers prefill and thinking.
const defaultFirstPartTimeout = 5 * time.Minute

// keepaliveGraceFactor scales the timeout into the keepalive-only (stall) budget.
const keepaliveGraceFactor = 10

// requestGuardModel ends each request when its run is cancelled or, if set,
// when a request_timeout budget runs out.
type requestGuardModel struct {
	next fantasy.Model
	// timeout is the inactivity window between stream events; zero disables it.
	timeout time.Duration
	// firstPart is the window granted until the first event arrives.
	firstPart time.Duration
}

// newRequestGuardModel guards m, bounding it by timeout when positive.
func newRequestGuardModel(m fantasy.Model, timeout time.Duration) fantasy.Model {
	if m == nil {
		return m
	}
	return requestGuardModel{
		next:      m,
		timeout:   max(timeout, 0),
		firstPart: max(timeout, defaultFirstPartTimeout),
	}
}

func (m requestGuardModel) Unwrap() fantasy.Model { return m.next }

// wrapTimedOut returns a copy of the timeout that cancelled ctx, caused by
// err unless err is just the cancellation echoed back; other errors pass.
func wrapTimedOut(ctx context.Context, err error) error {
	timeoutErr, ok := context.Cause(ctx).(*requestTimeoutError)
	if err == nil || !ok {
		return err
	}
	wrapped := *timeoutErr
	if !isContextErr(err) && !errors.Is(err, timeoutErr) {
		wrapped.cause = err
	}
	return &wrapped
}

// isContextErr reports an error that retry logic reads as a deliberate abort.
func isContextErr(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

// Stream stops at the first event after ctx is done, since buffered events
// outlive a cancel, and ends any cut-short stream with an error.
func (m requestGuardModel) Stream(ctx context.Context, req *fantasy.Request) iter.Seq2[fantasy.Event, error] {
	return func(yield func(fantasy.Event, error) bool) {
		if m.timeout == 0 {
			// No budgets to watch, but a canceled run must still stop
			// draining buffered events and say why it stopped.
			for ev, err := range m.next.Stream(ctx, req) {
				if context.Cause(ctx) != nil {
					break
				}
				if err != nil {
					yield(ev, err)
					return
				}
				if !yield(ev, nil) {
					return
				}
			}
			if cause := context.Cause(ctx); cause != nil {
				yield(fantasy.Event{}, &fantasy.Error{
					Kind:    fantasy.ErrCanceled,
					API:     fantasy.Describe(m.next).API,
					Message: cause.Error(),
					Cause:   cause,
				})
			}
			return
		}
		runCtx, cancel := context.WithCancelCause(ctx)
		defer cancel(nil)
		watchdog := newStreamWatchdog(cancel, m.timeout, m.firstPart)
		defer watchdog.stop()

		ended := false // the consumer saw an error or finish, or broke off
		for ev, err := range m.next.Stream(runCtx, req) {
			if context.Cause(runCtx) != nil {
				break
			}
			if err != nil {
				ended = true
				yield(fantasy.Event{}, wrapTimedOut(runCtx, err))
				return
			}
			watchdog.received(ev)
			keepGoing := yield(ev, nil)
			if !keepGoing || ev.Kind == fantasy.EventFinish {
				ended = true
			}
			if keepGoing {
				watchdog.waiting()
			}
			if !keepGoing {
				return
			}
		}
		if cause := context.Cause(runCtx); cause != nil && !ended {
			wrapped := wrapTimedOut(runCtx, cause)
			yield(fantasy.Event{}, &fantasy.Error{
				Kind:    fantasy.ErrTransient,
				API:     fantasy.Describe(m.next).API,
				Message: wrapped.Error(),
				Cause:   wrapped,
			})
		}
	}
}

// streamWatchdog cancels a stream that never starts, goes silent, or only
// keeps alive, timing only provider waits; a nil watchdog watches nothing.
type streamWatchdog struct {
	idle, stall           time.Duration
	idleTimer, stallTimer *time.Timer
	arrived               atomic.Bool
	stallHeld             bool // the last event was content, which pauses the stall budget
}

// newStreamWatchdog starts both budgets, or returns nil when idle is unset.
func newStreamWatchdog(cancel context.CancelCauseFunc, idle, firstPart time.Duration) *streamWatchdog {
	if idle <= 0 {
		return nil
	}
	w := &streamWatchdog{idle: idle, stall: max(idle*keepaliveGraceFactor, firstPart)}
	w.idleTimer = time.AfterFunc(firstPart, func() {
		if w.arrived.Load() {
			cancel(&requestTimeoutError{timeout: w.idle, kind: timeoutIdle})
			return
		}
		cancel(&requestTimeoutError{timeout: firstPart, kind: timeoutFirstPart})
	})
	w.stallTimer = time.AfterFunc(w.stall, func() {
		cancel(&requestTimeoutError{timeout: w.stall, kind: timeoutStalled})
	})
	return w
}

// received pauses the idle clock, and the stall clock too for content.
func (w *streamWatchdog) received(ev fantasy.Event) {
	if w == nil {
		return
	}
	w.arrived.Store(true)
	w.idleTimer.Stop()
	w.stallHeld = ev.Kind != fantasy.EventKeepalive
	if w.stallHeld {
		w.stallTimer.Stop()
	}
}

// waiting re-arms the clocks once the consumer is done with an event.
func (w *streamWatchdog) waiting() {
	if w == nil {
		return
	}
	w.idleTimer.Reset(w.idle)
	if w.stallHeld {
		w.stallTimer.Reset(w.stall)
	}
}

// stop releases both timers.
func (w *streamWatchdog) stop() {
	if w == nil {
		return
	}
	w.idleTimer.Stop()
	w.stallTimer.Stop()
}
