package mcp

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// swapInitGate arms mgr's initialization gate without running Initialize and
// returns the channel WaitForInit waits on, so each test can drive WaitForInit
// deterministically by closing it to signal "init complete".
func swapInitGate(t *testing.T, mgr *Manager) chan struct{} {
	t.Helper()
	mgr.ArmInit()
	return mgr.init.done
}

// TestWaitForInit_BlocksUntilInitCompletes pins the contract the
// non-interactive path relies on: WaitForInit blocks while MCP initialization
// is still in flight and returns once it completes. Non-interactive runs
// (`crush run`) wait on it before reading the tool registry so slow-to-start
// servers (e.g. stdio Python via uv) have registered their tools first.
// Interactive runs deliberately do not gate on it (a slow server froze the
// TUI's first prompt); they build the tool palette from whatever is registered
// at send time and pick up late servers on later runs. See coordinator.run.
func TestWaitForInit_BlocksUntilInitCompletes(t *testing.T) {
	mgr := NewManager(nil)
	gate := swapInitGate(t, mgr)

	// Init not done yet: WaitForInit must block until the context expires.
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	require.ErrorIs(t, mgr.WaitForInit(ctx), context.DeadlineExceeded,
		"WaitForInit must block while initialization is in flight")

	// Once initialization completes (the gate closes), WaitForInit returns nil.
	close(gate)
	require.NoError(t, mgr.WaitForInit(context.Background()),
		"WaitForInit must return once initialization has completed")
}

// TestWaitForInit_ReturnsWhenNotArmed is the regression test for callers
// outside app startup. Those paths never call mcp.Initialize (which is
// what arms the gate), so WaitForInit must return immediately instead of
// blocking on a channel that will never close. Before the fix it blocked
// until ctx was cancelled, hanging RunNonInteractive's gate forever.
func TestWaitForInit_ReturnsWhenNotArmed(t *testing.T) {
	mgr := NewManager(nil)
	// Ensure the gate looks unarmed regardless of test ordering.
	mgr.init.mu.Lock()
	orig := mgr.init.armed
	mgr.init.armed = false
	mgr.init.mu.Unlock()
	t.Cleanup(func() {
		mgr.init.mu.Lock()
		mgr.init.armed = orig
		mgr.init.mu.Unlock()
	})

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	require.NoError(t, mgr.WaitForInit(ctx),
		"WaitForInit must return immediately when initialization was never armed")
}

// TestWaitForInitBudget_ProceedsWhenInitWedged is the regression test for the
// "messages go into the void" hang: an MCP server that never answers its
// handshake (e.g. a Python server that chokes on the SEP-2575 server/discover
// probe without responding) keeps Initialize — and so the init gate — open for
// its full connect timeout, up to minutes. Every turn gated on the open-ended
// WaitForInit, so typing a message produced nothing: no persisted user
// message, no spinner. The bounded wait must give up after its budget and let
// the turn proceed without the wedged server.
func TestWaitForInitBudget_ProceedsWhenInitWedged(t *testing.T) {
	mgr := NewManager(nil)
	swapInitGate(t, mgr) // armed, never closed: initialization is wedged

	start := time.Now()
	require.NoError(t, mgr.WaitForInitBudget(context.Background(), 50*time.Millisecond),
		"a wedged MCP initialization must not fail the turn once the budget elapses")
	require.Less(t, time.Since(start), 5*time.Second,
		"WaitForInitBudget must return promptly after its budget, not block until initialization finishes")
}

// TestWaitForInitBudget_ReturnsOnceInitCompletes pins that the budget is a
// ceiling, not a delay: when initialization finishes within the budget the
// wait ends immediately, preserving the #132 guarantee that a healthy
// slow-to-start server's tools are registered before buildTools reads the
// registry.
func TestWaitForInitBudget_ReturnsOnceInitCompletes(t *testing.T) {
	mgr := NewManager(nil)
	gate := swapInitGate(t, mgr)

	go func() {
		time.Sleep(20 * time.Millisecond)
		close(gate)
	}()

	start := time.Now()
	require.NoError(t, mgr.WaitForInitBudget(context.Background(), 30*time.Second))
	require.Less(t, time.Since(start), 5*time.Second,
		"WaitForInitBudget must return as soon as initialization completes, not sit out its budget")
}

// TestWaitForInitBudget_CallerCancellationStillAborts pins that the budget
// only absorbs its own deadline: the caller's context being cancelled (the
// user hit esc, the request ended) still aborts the turn with an error rather
// than being mistaken for an elapsed budget and silently proceeding.
func TestWaitForInitBudget_CallerCancellationStillAborts(t *testing.T) {
	mgr := NewManager(nil)
	swapInitGate(t, mgr) // armed, never closed

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(20 * time.Millisecond)
		cancel()
	}()

	require.ErrorIs(t, mgr.WaitForInitBudget(ctx, 30*time.Second), context.Canceled,
		"caller cancellation must surface as an error, not be swallowed like an elapsed budget")
}

// TestWaitForInitBudget_DeadlineIsAbsolute pins that the budget anchors at
// ArmInit, not at each call: a turn's path holds several sequential waiters
// (readyWg's tool build, then the turn's own gate), and per-call budgets would
// stack into multiples of the budget while a server is wedged. A call arriving
// after the armed-at deadline has already passed must return at once.
func TestWaitForInitBudget_DeadlineIsAbsolute(t *testing.T) {
	mgr := NewManager(nil)
	swapInitGate(t, mgr) // armed, never closed

	// Rewind the arming time so the 30s budget is already spent.
	mgr.init.mu.Lock()
	mgr.init.armedAt = time.Now().Add(-time.Minute)
	mgr.init.mu.Unlock()

	start := time.Now()
	require.NoError(t, mgr.WaitForInitBudget(context.Background(), 30*time.Second),
		"a call after the armed-at deadline must proceed without waiting")
	require.Less(t, time.Since(start), 5*time.Second,
		"the budget must not restart per call once the armed-at deadline has passed")
}

// TestWaitForInitBudget_ReturnsWhenNotArmed mirrors WaitForInit's contract for
// coordinators built outside app startup: nothing armed means nothing to wait
// for.
func TestWaitForInitBudget_ReturnsWhenNotArmed(t *testing.T) {
	mgr := NewManager(nil)
	mgr.init.mu.Lock()
	orig := mgr.init.armed
	mgr.init.armed = false
	mgr.init.mu.Unlock()
	t.Cleanup(func() {
		mgr.init.mu.Lock()
		mgr.init.armed = orig
		mgr.init.mu.Unlock()
	})

	require.NoError(t, mgr.WaitForInitBudget(context.Background(), 30*time.Second),
		"WaitForInitBudget must return immediately when initialization was never armed")
}

// TestWaitForInit_ToolsVisibleAfterInit pins the visibility guarantee
// WaitForInit gives the non-interactive path: any tool registered before
// initialization completes must be visible once WaitForInit returns. The
// interactive coordinator deliberately no longer relies on this (it reads the
// registry ungated and picks up late tools on subsequent runs); this test
// keeps the guarantee for non-interactive runs, which still wait.
func TestWaitForInit_ToolsVisibleAfterInit(t *testing.T) {
	mgr := NewManager(nil)
	const name = "test-waitforinit-tools"
	t.Cleanup(func() {
		if s, ok := mgr.sessions.Take(name); ok {
			_ = s.Close()
		}
		mgr.tools.Del(name)
		mgr.states.Del(name)
	})

	sess, _ := liveSession(t, "slow_tool")
	gate := swapInitGate(t, mgr)

	// A slow MCP server registers its tools, then initialization completes
	// (the gate closes). close(gate) happens-after the registration, and
	// WaitForInit returning happens-after observing the close, so the tools are
	// guaranteed visible once WaitForInit returns.
	go func() {
		mgr.sessions.Set(name, sess)
		mgr.tools.Set(name, []*Tool{{Name: "slow_tool"}})
		mgr.updateState(name, StateConnected, nil, sess, Counts{Tools: 1})
		close(gate)
	}()

	require.NoError(t, mgr.WaitForInit(context.Background()))

	tools, ok := mgr.tools.Get(name)
	require.True(t, ok, "a slow server's tools must be visible after WaitForInit returns")
	require.Len(t, tools, 1)
	require.Equal(t, "slow_tool", tools[0].Name)
}
