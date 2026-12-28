package agent

import (
	"context"
	"errors"
	"iter"
	"net"
	"net/http"
	"testing"
	"testing/synctest"
	"time"

	"charm.land/fantasy/v2"
	"charm.land/fantasy/v2/fantasytest"
	"github.com/stretchr/testify/require"
)

// partialTurn streams some text and then fails with err.
func partialTurn(err error) fantasytest.Turn {
	return fantasytest.Turn{Parts: []fantasy.Part{fantasy.TextPart("partial")}, Err: err}
}

// retryCall runs one call through the production retry loop.
func retryCall(ctx context.Context, model fantasy.Model, opts ...retryOption) (*fantasy.Response, error) {
	return generateWithRetry(ctx, Model{Model: model}, &fantasy.Request{}, opts...)
}

func TestRetryModel_RetriesAfterOutput(t *testing.T) {
	t.Parallel()
	for name, failure := range map[string]error{
		"dropped connection":  errors.New("connection reset by peer"),
		"mid-stream overload": &fantasy.Error{Kind: fantasy.ErrOverloaded},
		"request timeout":     &requestTimeoutError{timeout: time.Second, kind: timeoutIdle},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				model := &fantasytest.Fake{Turns: []fantasytest.Turn{partialTurn(failure), textTurn("answer")}}
				var delays []time.Duration
				start := time.Now()
				resp, err := retryCall(t.Context(), model, withRetryNotice(func(err error, delay time.Duration) {
					require.ErrorIs(t, err, failure)
					delays = append(delays, delay)
				}))
				require.NoError(t, err)
				require.Equal(t, "answer", resp.Text(), "the partial response is dropped")
				require.Equal(t, []time.Duration{defaultRetryInitial}, delays)
				require.Equal(t, defaultRetryInitial, time.Since(start))
			})
		})
	}
}

// A stream that stalls mid-answer is ended by the request guard and retried.
func TestRetryModel_RetriesStalledStream(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		calls := 0
		model := fantasy.ModelFunc(func(ctx context.Context, req *fantasy.Request) iter.Seq2[fantasy.Event, error] {
			calls++
			if calls > 1 {
				return turnStream(ctx, req, textTurn("answer"))
			}
			return func(yield func(fantasy.Event, error) bool) {
				if !yield(fantasy.Event{Kind: fantasy.EventStart, Info: &fantasy.ResponseInfo{}}, nil) ||
					!yield(fantasy.Event{Kind: fantasy.EventTextDelta, Delta: "partial"}, nil) {
					return
				}
				<-ctx.Done()
				yield(fantasy.Event{}, ctx.Err())
			}
		})
		var failure error
		resp, err := retryCall(t.Context(), newRequestGuardModel(model, time.Second),
			withRetryNotice(func(err error, _ time.Duration) { failure = err }))
		require.NoError(t, err)
		require.Equal(t, "answer", resp.Text())
		require.Equal(t, 2, calls)
		var timedOut *requestTimeoutError
		require.ErrorAs(t, failure, &timedOut)
	})
}

// Failures before and after output draw on one budget.
func TestRetryModel_OneBudget(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		failure := &fantasy.Error{Kind: fantasy.ErrTransient}
		model := &fantasytest.Fake{Reply: func(_ context.Context, n int, _ *fantasy.Request) fantasytest.Turn {
			if n%2 == 0 {
				return partialTurn(failure)
			}
			return fantasytest.Turn{Err: failure}
		}}
		var delays []time.Duration
		_, err := retryCall(t.Context(), model, withRetryNotice(func(_ error, d time.Duration) { delays = append(delays, d) }))
		var exhausted *fantasy.RetryError
		require.ErrorAs(t, err, &exhausted)
		require.Equal(t, defaultRetryAttempts+1, exhausted.Attempts)
		require.Len(t, model.Requests(), defaultRetryAttempts+1)
		require.Equal(t, []time.Duration{5 * time.Second, 10 * time.Second, 20 * time.Second}, delays)
	})
}

func TestRetryModel_DoesNotRetryPermanentFailure(t *testing.T) {
	t.Parallel()
	failure := &fantasy.Error{Kind: fantasy.ErrInvalidRequest, Status: http.StatusBadRequest}
	model := &fantasytest.Fake{Turns: []fantasytest.Turn{partialTurn(failure)}}
	_, err := retryCall(t.Context(), model)
	require.ErrorIs(t, err, failure)
	require.Len(t, model.Requests(), 1)
}

func TestRetryModel_CancelEndsTheWait(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		model := &fantasytest.Fake{Turns: []fantasytest.Turn{partialTurn(&fantasy.Error{Kind: fantasy.ErrTransient})}}
		time.AfterFunc(time.Second, cancel)
		_, err := retryCall(ctx, model)
		require.ErrorIs(t, err, context.Canceled)
		require.Len(t, model.Requests(), 1)
	})
}

func TestRetryModel_RetryAfter(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name        string
		retryAfter  time.Duration
		wantElapsed time.Duration
	}{
		{"short is honored", 30 * time.Second, 30 * time.Second},
		{"a minute is too long", time.Minute, defaultRetryInitial},
		{"hours fall back to backoff", 2 * time.Hour, defaultRetryInitial},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				limited := &fantasy.Error{Kind: fantasy.ErrRateLimit, Status: http.StatusTooManyRequests, RetryAfter: tt.retryAfter}
				model := &fantasytest.Fake{Turns: []fantasytest.Turn{{Err: limited}, textTurn("answer")}}
				start := time.Now()
				_, err := retryCall(t.Context(), model)
				require.NoError(t, err)
				require.Equal(t, tt.wantElapsed, time.Since(start))
			})
		})
	}
}

func TestRetryModel_AuthRefresh(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name        string
		failure     *fantasy.Error
		wantRefresh bool
	}{
		{"401", &fantasy.Error{Kind: fantasy.ErrAuth, Status: http.StatusUnauthorized}, true},
		{"403", &fantasy.Error{Kind: fantasy.ErrAuth, Status: http.StatusForbidden}, false},
		// An expired AWS SSO session fails before any request is sent.
		{"local credential failure", &fantasy.Error{Kind: fantasy.ErrAuth, Cause: errors.New("sso session expired")}, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			model := &fantasytest.Fake{Turns: []fantasytest.Turn{{Err: tt.failure}, textTurn("answer")}}
			refreshes := 0
			_, err := retryCall(t.Context(), model, withAuthRefresh(func(context.Context, *fantasy.Error) error {
				refreshes++
				return nil
			}))
			if tt.wantRefresh {
				require.NoError(t, err)
				require.Equal(t, 1, refreshes)
				return
			}
			require.ErrorIs(t, err, tt.failure)
			require.Zero(t, refreshes)
		})
	}

	t.Run("refreshes once", func(t *testing.T) {
		t.Parallel()
		rejected := &fantasy.Error{Kind: fantasy.ErrAuth, Status: http.StatusUnauthorized}
		model := &fantasytest.Fake{Turns: []fantasytest.Turn{{Err: rejected}, {Err: rejected}}}
		refreshes := 0
		_, err := retryCall(t.Context(), model, withAuthRefresh(func(context.Context, *fantasy.Error) error {
			refreshes++
			return nil
		}))
		require.ErrorIs(t, err, rejected)
		require.Equal(t, 1, refreshes)
	})
}

func TestMarkLastPartCached(t *testing.T) {
	t.Parallel()
	reasoning := fantasy.Part{Kind: fantasy.PartReasoning, Reasoning: &fantasy.Reasoning{Text: "hmm"}}

	parts := []fantasy.Part{fantasy.TextPart("a"), fantasy.TextPart("b"), reasoning, fantasy.TextPart("")}
	markLastPartCached(parts)
	require.Nil(t, parts[0].Cache)
	require.NotNil(t, parts[1].Cache)
	require.Nil(t, parts[2].Cache)
	require.Nil(t, parts[3].Cache)

	only := []fantasy.Part{reasoning}
	markLastPartCached(only)
	require.Nil(t, only[0].Cache)
}

// A TCP dial timeout matches context.DeadlineExceeded although the caller
// has not given up.
func TestRetryModel_RetriesDialTimeout(t *testing.T) {
	t.Parallel()
	_, dialErr := (&net.Dialer{Timeout: time.Nanosecond}).DialContext(t.Context(), "tcp", "127.0.0.1:9")
	require.ErrorIs(t, dialErr, context.DeadlineExceeded)
	failure := &fantasy.Error{Kind: fantasy.ErrTransient, Cause: dialErr}

	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	require.False(t, retryable(canceled, failure))

	synctest.Test(t, func(t *testing.T) {
		model := &fantasytest.Fake{Turns: []fantasytest.Turn{{Err: failure}, textTurn("answer")}}
		resp, err := retryCall(t.Context(), model)
		require.NoError(t, err)
		require.Equal(t, "answer", resp.Text())
	})
}
