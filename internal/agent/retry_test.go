package agent

import (
	"context"
	"errors"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"charm.land/fantasy"
	"github.com/stretchr/testify/require"
)

func TestRetryPolicyHeaderDelays(t *testing.T) {
	t.Parallel()

	policy := newRetryPolicy(0, 2*time.Second, 8*time.Second)

	t.Run("retry-after seconds", func(t *testing.T) {
		t.Parallel()
		err := &fantasy.ProviderError{
			StatusCode:      http.StatusTooManyRequests,
			ResponseHeaders: map[string]string{"retry-after": "50"},
		}
		require.Equal(t, 8*time.Second, policy.delay(1, err),
			"a header-supplied wait cannot exceed the policy ceiling")
	})

	t.Run("retry-after-ms wins", func(t *testing.T) {
		t.Parallel()
		err := &fantasy.ProviderError{
			StatusCode: http.StatusTooManyRequests,
			ResponseHeaders: map[string]string{
				"retry-after":    "50",
				"retry-after-ms": "700000",
			},
		}
		require.Equal(t, 8*time.Second, policy.delay(1, err),
			"a header-supplied wait cannot exceed the policy ceiling")
	})

	t.Run("retry-after can shorten the schedule", func(t *testing.T) {
		t.Parallel()
		err := &fantasy.ProviderError{
			StatusCode:      http.StatusTooManyRequests,
			ResponseHeaders: map[string]string{"retry-after": "1"},
		}
		require.Equal(t, time.Second, policy.delay(10, err))
	})

	t.Run("headers without a retry hint get the capped backoff", func(t *testing.T) {
		t.Parallel()
		err := &fantasy.ProviderError{
			StatusCode:      http.StatusInternalServerError,
			ResponseHeaders: map[string]string{"x-request-id": "req-123"},
		}
		require.Equal(t, 8*time.Second, policy.delay(10, err),
			"exponential waits must stay capped even when headers exist")
	})

	t.Run("no headers at all", func(t *testing.T) {
		t.Parallel()
		require.Equal(t, 2*time.Second, policy.delay(1, &fantasy.ProviderError{
			StatusCode: http.StatusInternalServerError,
		}))
	})
}

func TestRetryPolicyNeverExceedsMaxRetryWait(t *testing.T) {
	t.Parallel()

	// A configured ceiling of an hour, an absurd header, and a huge
	// initial delay must all land on the hard ceiling.
	policy := newRetryPolicy(0, time.Hour, time.Hour)
	require.Equal(t, maxRetryWait, policy.maxDelay)

	cases := map[string]error{
		"retry-after seconds": &fantasy.ProviderError{
			StatusCode:      http.StatusTooManyRequests,
			ResponseHeaders: map[string]string{"retry-after": "6650"},
		},
		"retry-after-ms": &fantasy.ProviderError{
			StatusCode:      http.StatusTooManyRequests,
			ResponseHeaders: map[string]string{"retry-after-ms": "9999999999"},
		},
		"retry-after http date": &fantasy.ProviderError{
			StatusCode:      http.StatusTooManyRequests,
			ResponseHeaders: map[string]string{"retry-after": time.Now().Add(50 * time.Hour).UTC().Format(http.TimeFormat)},
		},
		"no error": errors.New("boom"),
	}
	for name, err := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			for attempt := 1; attempt <= 12; attempt++ {
				require.LessOrEqual(t, policy.delay(attempt, err), maxRetryWait,
					"attempt %d must not wait longer than %s", attempt, maxRetryWait)
			}
		})
	}
}

func TestRetryPolicyExponentialSchedule(t *testing.T) {
	t.Parallel()

	policy := newRetryPolicy(0, 2*time.Second, 30*time.Second)
	want := []time.Duration{
		2 * time.Second,
		4 * time.Second,
		8 * time.Second,
		8 * time.Second,
		8 * time.Second,
		8 * time.Second,
	}
	for i, expected := range want {
		require.Equal(t, expected, policy.delay(i+1, errors.New("boom")), "attempt %d", i+1)
	}
}

func TestRetryModelGenerateRetriesUntilSuccess(t *testing.T) {
	t.Parallel()

	inner := &retryFakeModel{failGenerate: 5, err: newRetryableError()}
	model := newRetryModel(inner, newRetryPolicy(0, time.Millisecond, 30*time.Second))

	var statuses []retryStatus
	ctx := withRetryObserver(t.Context(), func(status retryStatus) {
		statuses = append(statuses, status)
	})

	_, err := model.Generate(ctx, fantasy.Call{})
	require.NoError(t, err)
	require.EqualValues(t, 6, inner.generateCalls.Load(), "unlimited policy must not give up")

	require.NotEmpty(t, statuses)
	require.Equal(t, 1, statuses[0].Attempt)
	require.NotEmpty(t, statuses[0].Message)
	require.False(t, statuses[0].Next.IsZero())
	require.Equal(t, 0, statuses[len(statuses)-1].Attempt, "starting the next attempt clears the status")
}

// A closed interrupt channel ends the wait early so the next attempt starts
// immediately; that is how a newly sent prompt supersedes the backoff.
func TestRetryModelInterruptEndsWaitEarly(t *testing.T) {
	t.Parallel()

	inner := &retryFakeModel{failGenerate: 2, err: newRetryableError()}
	model := newRetryModel(inner, newRetryPolicy(0, 10*time.Second, 10*time.Second))

	ctx, interrupt := withRetryInterrupt(t.Context())

	start := time.Now()
	go func() {
		// Give the first wait time to start, then cut it short.
		time.Sleep(50 * time.Millisecond)
		interrupt()
	}()

	_, err := model.Generate(ctx, fantasy.Call{})
	require.NoError(t, err)
	require.EqualValues(t, 3, inner.generateCalls.Load())
	require.Less(t, time.Since(start), time.Second,
		"the interrupt must end the 10s backoff long before it expires")
}

func TestRetryModelGenerateStopsWhenCanceled(t *testing.T) {
	t.Parallel()

	inner := &retryFakeModel{failGenerate: 100, err: newRetryableError()}
	model := newRetryModel(inner, newRetryPolicy(0, time.Hour, 30*time.Minute))

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	_, err := model.Generate(ctx, fantasy.Call{})
	require.Error(t, err)
	require.EqualValues(t, 1, inner.generateCalls.Load(), "a canceled context must stop unlimited retries")
}

func TestRetryModelGenerateHonorsMaxAttempts(t *testing.T) {
	t.Parallel()

	inner := &retryFakeModel{failGenerate: 100, err: newRetryableError()}
	model := newRetryModel(inner, newRetryPolicy(4, time.Millisecond, 30*time.Second))

	_, err := model.Generate(t.Context(), fantasy.Call{})
	require.Error(t, err)
	require.EqualValues(t, 4, inner.generateCalls.Load())
}

func TestRetryModelStreamRetriesErrorPart(t *testing.T) {
	t.Parallel()

	inner := &retryFakeModel{failStream: 1, err: newRetryableError()}
	model := newRetryModel(inner, newRetryPolicy(0, time.Millisecond, 30*time.Second))

	stream, err := model.Stream(t.Context(), fantasy.Call{})
	require.NoError(t, err)

	var deltas []string
	stream(func(part fantasy.StreamPart) bool {
		if part.Type == fantasy.StreamPartTypeTextDelta {
			deltas = append(deltas, part.Delta)
		}
		return true
	})

	require.Equal(t, []string{"ok"}, deltas)
	require.EqualValues(t, 2, inner.streamCalls.Load())
}

func TestRetryModelStreamStopsWhenCanceled(t *testing.T) {
	t.Parallel()

	inner := &retryFakeModel{failStream: 100, err: newRetryableError()}
	model := newRetryModel(inner, newRetryPolicy(0, time.Hour, 30*time.Minute))

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	stream, err := model.Stream(ctx, fantasy.Call{})
	require.NoError(t, err)

	var gotErr error
	stream(func(part fantasy.StreamPart) bool {
		if part.Type == fantasy.StreamPartTypeError {
			gotErr = part.Error
			return false
		}
		return true
	})

	require.Error(t, gotErr)
	require.EqualValues(t, 1, inner.streamCalls.Load())
}

func TestRetryReasonContextOverflowIsNotRetryable(t *testing.T) {
	t.Parallel()

	cases := map[string]error{
		"context too large flag": &fantasy.ProviderError{
			StatusCode:         http.StatusBadRequest,
			ContextTooLargeErr: true,
		},
		"empty bad request": &fantasy.ProviderError{
			StatusCode: http.StatusBadRequest,
		},
		"message": &fantasy.ProviderError{
			StatusCode: http.StatusInternalServerError,
			Message:    "maximum context length exceeded",
		},
		"plain error": errors.New("prompt too long for this model"),
	}
	for name, err := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			retryable, _ := retryReason(err)
			require.False(t, retryable)
		})
	}
}

func TestRetryReasonAuthIsNotRetryable(t *testing.T) {
	t.Parallel()

	cases := map[string]error{
		"401": &fantasy.ProviderError{
			StatusCode: http.StatusUnauthorized,
			Message:    "unauthorized",
		},
		"auth flag": &fantasy.ProviderError{
			StatusCode: http.StatusOK,
			AuthError:  true,
			Message:    "token expired",
		},
	}
	for name, err := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			retryable, _ := retryReason(err)
			require.False(t, retryable)
		})
	}
}

func TestRetryReasonRetryableStatuses(t *testing.T) {
	t.Parallel()

	for _, status := range []int{
		http.StatusRequestTimeout,
		http.StatusConflict,
		http.StatusTooManyRequests,
		http.StatusInternalServerError,
		http.StatusServiceUnavailable,
	} {
		err := &fantasy.ProviderError{StatusCode: status, Message: "temporary"}
		retryable, reason := retryReason(err)
		require.True(t, retryable, "status %d", status)
		require.NotEmpty(t, reason)
	}
}

func newRetryableError() error {
	return &fantasy.ProviderError{
		StatusCode: http.StatusServiceUnavailable,
		Message:    "temporary outage",
	}
}

type retryFakeModel struct {
	fantasy.LanguageModel
	generateCalls atomic.Int32
	streamCalls   atomic.Int32
	failGenerate  int32
	failStream    int32
	err           error
}

func (m *retryFakeModel) Generate(context.Context, fantasy.Call) (*fantasy.Response, error) {
	if m.generateCalls.Add(1) <= m.failGenerate {
		return nil, m.err
	}
	return &fantasy.Response{}, nil
}

func (m *retryFakeModel) Stream(context.Context, fantasy.Call) (fantasy.StreamResponse, error) {
	call := m.streamCalls.Add(1)
	return func(yield func(fantasy.StreamPart) bool) {
		if call <= m.failStream {
			yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeError, Error: m.err})
			return
		}
		yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextDelta, Delta: "ok"})
	}, nil
}
