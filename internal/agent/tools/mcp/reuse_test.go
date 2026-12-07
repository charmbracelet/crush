package mcp

import (
	"context"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/stretchr/testify/require"
)

// TestInitGateRearmsForNextRound is the regression test for the process-wide
// one-shot gate: a second workspace's initialization must get its own gate,
// not return immediately because the first workspace already finished.
func TestInitGateRearmsForNextRound(t *testing.T) {
	reset := func() {
		initMu.Lock()
		initStarted = false
		initInFlight = 0
		initDone = make(chan struct{})
		initMu.Unlock()
	}
	reset()
	t.Cleanup(reset)

	waitBlocks := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		defer cancel()
		require.ErrorIs(t, WaitForInit(ctx), context.DeadlineExceeded)
	}

	// First round: armed and in flight, so a waiter blocks until it ends.
	ArmInit()
	beginInit()
	waitBlocks()
	endInit()
	require.NoError(t, WaitForInit(context.Background()))

	// Second round: the first round's closed gate must not satisfy it.
	ArmInit()
	beginInit()
	waitBlocks()
	endInit()
	require.NoError(t, WaitForInit(context.Background()))
}

func TestHasReusableSession(t *testing.T) {
	const name = "test-reusable-session"
	t.Cleanup(func() { states.Del(name) })

	cfg := config.NewTestStore(&config.Config{})
	m := config.MCPConfig{Type: config.MCPStdio, Command: "server"}

	_, exists := states.Get(name)
	require.False(t, exists)
	require.False(t, hasReusableSession(cfg, name, m), "no state means nothing to reuse")

	updateState(name, StateConnected, nil, nil, Counts{}, withConfig(m))
	require.True(t, hasReusableSession(cfg, name, m),
		"a connected session with the same config is reusable")

	changed := m
	changed.Command = "other"
	require.False(t, hasReusableSession(cfg, name, changed),
		"a config change must force a reconnect")
}
