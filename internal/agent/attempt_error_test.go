package agent

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"charm.land/fantasy"
	"github.com/stretchr/testify/require"
)

// droppedModel loses its connection on the first request, then answers.
type droppedModel struct {
	finishStreamModel
	err       error
	midStream bool
	calls     int
}

func (m *droppedModel) Stream(ctx context.Context, call fantasy.Call) (fantasy.StreamResponse, error) {
	m.calls++
	if m.calls > 1 {
		return m.finishStreamModel.Stream(ctx, call)
	}
	if !m.midStream {
		return nil, m.err
	}
	return func(yield func(fantasy.StreamPart) bool) {
		yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeError, Error: m.err})
	}, nil
}

// These run the real retry loop, so each waits out one backoff.
func TestAttemptErrorModel_KeepsConnectionErrorForRetry(t *testing.T) {
	t.Parallel()
	for name, midStream := range map[string]bool{"before the stream": false, "during the stream": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dropped := &net.OpError{Op: "remote error", Err: errors.New("tls: bad record MAC")}
			var attemptErr error
			model := attemptErrorModel{
				LanguageModel: &droppedModel{
					finishStreamModel: finishStreamModel{text: "done"},
					err:               dropped,
					midStream:         midStream,
				},
				err: &attemptErr,
			}
			var fields []any
			_, err := fantasy.NewAgent(model).Stream(t.Context(), fantasy.AgentStreamCall{
				Prompt: "hi",
				OnRetry: func(err *fantasy.ProviderError, delay time.Duration) {
					require.Nil(t, err)
					fields = providerRetryLogFields(err, attemptErr, delay)
				},
			})
			require.NoError(t, err)
			require.Equal(t, []any{"retry_delay", "5s", "error", dropped}, fields)
			require.NoError(t, attemptErr, "a new attempt clears the last failure")
		})
	}
}
