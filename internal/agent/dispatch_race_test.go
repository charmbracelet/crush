package agent

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"charm.land/fantasy/v2"
	"charm.land/fantasy/v2/fantasytest"
	"github.com/stretchr/testify/require"
)

// concurrencyProbeModel records the maximum number of Stream calls in
// flight at once. Each stream blocks on release, so a second dispatch that
// wrongly started a concurrent run for the same session is observable as an
// in-flight count above one.
type concurrencyProbeModel struct {
	*fantasytest.Fake
	inFlight atomic.Int32
	maxSeen  atomic.Int32
	entered  chan struct{}
	release  chan struct{}
}

func newConcurrencyProbeModel(entered, release chan struct{}) *concurrencyProbeModel {
	m := &concurrencyProbeModel{entered: entered, release: release}
	m.Fake = &fantasytest.Fake{Reply: func(context.Context, int, *fantasy.Request) fantasytest.Turn {
		cur := m.inFlight.Add(1)
		for {
			mx := m.maxSeen.Load()
			if cur <= mx || m.maxSeen.CompareAndSwap(mx, cur) {
				break
			}
		}
		// Signal that a stream is in flight (non-blocking), then hold here
		// so a racing second dispatch would be caught by maxSeen.
		select {
		case m.entered <- struct{}{}:
		default:
		}
		<-m.release
		m.inFlight.Add(-1)
		return textTurn("done")
	}}
	return m
}

// TestRun_ConcurrentInProcessDispatchStartsOneRun fires a burst of concurrent
// in-process Run calls (the path channel events use) at an idle session. Only
// one may become the active run; the rest must queue behind it. Before the
// dispatch decision was serialized under the per-session mutex, two callers
// could both pass the busy check and start two runs on the same session — this
// test catches that regression (maxSeen would exceed one).
//
// The small model is a plain text fake so GenerateTitle (which runs on the
// small model) does not race into the probe's inFlight/maxSeen counters. The
// queue count is not asserted because PrepareStep drains queued prompts into
// the active step before the model's Stream is called — by the time "entered"
// fires the queue is already empty by design.
func TestRun_ConcurrentInProcessDispatchStartsOneRun(t *testing.T) {
	t.Parallel()
	env := testEnv(t)
	model := newConcurrencyProbeModel(make(chan struct{}, 1), make(chan struct{}))
	sa := testSessionAgent(env, model, textModel("title"), "system").(*sessionAgent)

	sess, err := env.sessions.Create(t.Context(), "session")
	require.NoError(t, err)

	const n = 8
	var wg sync.WaitGroup
	for range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = sa.Run(t.Context(), SessionAgentCall{
				SessionID: sess.ID,
				Prompt:    "event",
			})
		}()
	}

	// Wait until the active run's Stream is in flight (blocked on release).
	select {
	case <-model.entered:
	case <-time.After(5 * time.Second):
		close(model.release)
		wg.Wait()
		t.Fatal("no run became active")
	}

	// Every other dispatch must have either queued (and been folded into the
	// active step by PrepareStep) or never started its own Stream. Either way,
	// at most one Stream may be in flight and the high-water mark must be one.
	require.Equal(t, int32(1), model.inFlight.Load(), "exactly one run may be active")
	require.Equal(t, int32(1), model.maxSeen.Load(), "no two runs may stream concurrently for one session")

	close(model.release)
	wg.Wait()
}
