package lsp

import (
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/stretchr/testify/require"
)

func newStateTestManager() *Manager {
	return &Manager{
		states:   csync.NewMap[string, ClientInfo](),
		broker:   pubsub.NewBroker[Event](),
		throttle: newKeyedThrottle(diagnosticsPublishInterval),
	}
}

func TestHandleClientUpdateIsIdempotent(t *testing.T) {
	t.Parallel()

	const name = "test-handle-client-update"
	m := newStateTestManager()
	client := &Client{}
	client.SetServerState(StateStarting)

	m.handleClientUpdate(name, client)
	info, ok := m.State(name)
	require.True(t, ok)
	require.Equal(t, StateStarting, info.State)

	m.updateDiagnostics(name, 5)

	// Repeated calls for an unchanged client keep the diagnostic count.
	m.handleClientUpdate(name, client)
	info, _ = m.State(name)
	require.Equal(t, 5, info.DiagnosticCount)

	// A state change is recorded, still keeping the count.
	client.SetServerState(StateReady)
	m.handleClientUpdate(name, client)
	info, _ = m.State(name)
	require.Equal(t, StateReady, info.State)
	require.Equal(t, 5, info.DiagnosticCount)
	connectedAt := info.ConnectedAt
	require.False(t, connectedAt.IsZero())

	// The connection time is not reset while the client stays ready.
	m.handleClientUpdate(name, client)
	info, _ = m.State(name)
	require.Equal(t, connectedAt, info.ConnectedAt)

	// Stopping the client, as StopAll and KillAll do, drops the count.
	m.updateDiagnostics(name, 5)
	client.SetServerState(StateStopped)
	m.handleClientUpdate(name, client)
	info, _ = m.State(name)
	require.Equal(t, StateStopped, info.State)
	require.Zero(t, info.DiagnosticCount)

	// A new client starts from scratch.
	replacement := &Client{}
	replacement.SetServerState(StateStarting)
	m.handleClientUpdate(name, replacement)
	info, _ = m.State(name)
	require.Same(t, replacement, info.Client)
	require.Zero(t, info.DiagnosticCount)
}

// TestLSPStatesArePerManager guards against LSP state being process-global:
// each workspace app has its own manager, so same-named servers stay apart.
func TestLSPStatesArePerManager(t *testing.T) {
	t.Parallel()

	const name = "gopls"
	a := newStateTestManager()
	b := newStateTestManager()
	eventsA := a.SubscribeEvents(t.Context())
	eventsB := b.SubscribeEvents(t.Context())

	clientA := &Client{}
	clientA.SetServerState(StateReady)
	a.handleClientUpdate(name, clientA)
	clientB := &Client{}
	clientB.SetServerState(StateError)
	b.handleClientUpdate(name, clientB)

	infoA, ok := a.State(name)
	require.True(t, ok)
	require.Same(t, clientA, infoA.Client)
	require.Equal(t, StateReady, infoA.State)
	infoB, ok := b.State(name)
	require.True(t, ok)
	require.Same(t, clientB, infoB.Client)
	require.Equal(t, StateError, infoB.State)
	require.Len(t, a.States(), 1)
	require.Len(t, b.States(), 1)

	// Each stream carries only its own manager's event.
	for _, tc := range []struct {
		events <-chan pubsub.Event[Event]
		state  ServerState
	}{{eventsA, StateReady}, {eventsB, StateError}} {
		select {
		case ev := <-tc.events:
			require.Equal(t, tc.state, ev.Payload.State)
		case <-time.After(5 * time.Second):
			t.Fatal("LSP event not delivered")
		}
		select {
		case ev := <-tc.events:
			t.Fatalf("unexpected LSP event from another manager: %+v", ev.Payload)
		default:
		}
	}
}

func TestNilManagerHasNoStates(t *testing.T) {
	t.Parallel()

	var m *Manager
	require.Empty(t, m.States())
	_, ok := m.State("gopls")
	require.False(t, ok)
	require.Zero(t, m.Clients().Len())
}

func TestKeyedThrottleRunsOncePerBurst(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		th := newKeyedThrottle(diagnosticsPublishInterval)
		var gopls, other atomic.Int32
		for range 500 {
			th.trigger("gopls", func() { gopls.Add(1) })
		}
		th.trigger("other", func() { other.Add(1) })

		time.Sleep(diagnosticsPublishInterval)
		synctest.Wait()
		require.EqualValues(t, 1, gopls.Load(), "a burst runs once")
		require.EqualValues(t, 1, other.Load(), "keys are throttled independently")

		th.trigger("gopls", func() { gopls.Add(1) })
		time.Sleep(diagnosticsPublishInterval)
		synctest.Wait()
		require.EqualValues(t, 2, gopls.Load(), "a later change runs again")
	})
}
