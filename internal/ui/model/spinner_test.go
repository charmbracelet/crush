package model

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAnimClockFrameAdvancesOnlyOnAcceptedTick(t *testing.T) {
	t.Parallel()

	var c animClock
	require.Equal(t, 0, c.frame(), "a fresh clock sits on frame zero")

	c.gen = 3
	require.False(t, c.accept(animTickMsg{gen: 2}), "a stale tick is spent")
	require.Equal(t, 0, c.frame(), "a stale tick must not advance the frame")

	require.True(t, c.accept(animTickMsg{gen: 3}))
	require.Equal(t, 1, c.frame(), "an accepted tick advances the frame once")
}

func TestSubAgentSpinnerHoldsEachGlyphForWholeFrames(t *testing.T) {
	t.Parallel()

	require.Equal(t, subAgentSpinnerFrames[0], subAgentSpinner(0))
	require.Equal(t, subAgentSpinnerFrames[0], subAgentSpinner(1))
	require.Equal(t, subAgentSpinnerFrames[1], subAgentSpinner(2))
	require.Equal(t, subAgentSpinnerFrames[0],
		subAgentSpinner(subAgentFramesPerGlyph*len(subAgentSpinnerFrames)),
		"the arc loops after a full turn")
}

func TestActiveSpinnerPrefersTranscriptThenSubAgentsThenHome(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	require.Equal(t, spinnerNone, u.activeSpinner())

	u.homeConnecting = true
	require.Equal(t, spinnerHome, u.activeSpinner())

	u.subAgentsRunning = 1
	require.Equal(t, spinnerSubAgents, u.activeSpinner())
}

func TestSpinnerAllowedSuppressesLowerPriorityOwners(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	u.com.Workspace = &testWorkspace{}
	u.homeConnecting = true
	u.subAgentsRunning = 1

	require.True(t, u.spinnerAllowed(spinnerSubAgents))
	require.False(t, u.spinnerAllowed(spinnerHome),
		"the home ensō holds still while subagent rows move")

	u.reduceMotion = true
	require.False(t, u.spinnerAllowed(spinnerSubAgents),
		"reduced motion suppresses every spinner")
}

func TestSpinnerAllowedSuppressesChromeWhileTranscriptMoves(t *testing.T) {
	t.Parallel()

	u := newFrameTestUI(t)
	u.homeConnecting = true
	u.subAgentsRunning = 1
	u.chat.SetMessages(&spinTestItem{
		testMessageItem: testMessageItem{id: "spin", text: "spin"},
		spinning:        true,
	})

	require.Equal(t, spinnerTranscript, u.activeSpinner())
	require.True(t, u.spinnerAllowed(spinnerTranscript))
	require.False(t, u.spinnerAllowed(spinnerSubAgents),
		"subagent rows hold still while the transcript spins")
	require.False(t, u.spinnerAllowed(spinnerHome))
}
