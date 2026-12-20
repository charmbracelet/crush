package agent

import (
	"context"
	"errors"
	"iter"
	"log/slog"
	"sync/atomic"

	"charm.land/fantasy/v2"
)

// refusalMessage is what the model and the user see once a refusal is final.
const refusalMessage = "The provider's safety classifier refused this response. Rephrase the request or try a different model."

// refusalRetriesPerTurn is how many refusals a turn retries before showing
// one. A misfire usually clears on the first retry; more mostly waits.
const refusalRetriesPerTurn = 1

type refusalBudgetKey struct{}

// withRefusalRetries gives the turn on ctx a budget of refusal retries.
func withRefusalRetries(ctx context.Context, n int32) context.Context {
	budget := new(atomic.Int32)
	budget.Store(n)
	return context.WithValue(ctx, refusalBudgetKey{}, budget)
}

// takeRefusalRetry spends one retry from ctx's budget; without a budget
// there is none to spend.
func takeRefusalRetry(ctx context.Context) bool {
	budget, ok := ctx.Value(refusalBudgetKey{}).(*atomic.Int32)
	return ok && budget.Add(-1) >= 0
}

// errRefused marks a response the provider's safety classifier stopped.
var errRefused = errors.New("response refused by the provider's safety classifier")

// refusedError turns a refused response into a retryable error while the
// turn's refusal budget lasts, so the step is re-requested and what the
// refused attempt streamed is reset.
type refusedError struct {
	retryable bool
}

func (e *refusedError) Error() string        { return refusalMessage }
func (e *refusedError) Is(target error) bool { return target == errRefused }

// IsRetryable implements the retry check: a refusal is retried while the
// turn's refusal budget lasts.
func (e *refusedError) IsRetryable() bool { return e.retryable }

// refusalRetryModel turns a refused response into an error while the turn's
// refusal budget lasts.
type refusalRetryModel struct {
	next fantasy.Model
}

func newRefusalRetryModel(m fantasy.Model) fantasy.Model {
	if m == nil {
		return nil
	}
	return refusalRetryModel{next: m}
}

func (m refusalRetryModel) Unwrap() fantasy.Model { return m.next }

// Stream implements [fantasy.Model].
func (m refusalRetryModel) Stream(ctx context.Context, req *fantasy.Request) iter.Seq2[fantasy.Event, error] {
	return func(yield func(fantasy.Event, error) bool) {
		for ev, err := range m.next.Stream(ctx, req) {
			if err != nil {
				yield(ev, err)
				return
			}
			if ev.Kind == fantasy.EventFinish && ev.Finish == fantasy.FinishContentFilter {
				retry := takeRefusalRetry(ctx)
				slog.Warn("Provider safety classifier refused the response", "retrying", retry)
				yield(fantasy.Event{}, &refusedError{retryable: retry})
				return
			}
			if !yield(ev, nil) {
				return
			}
		}
	}
}
