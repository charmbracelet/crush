package model

import (
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/stretchr/testify/require"
)

// On a slow server, a cancel sent before a prompt must not arrive after it
// and cancel it.
func TestPromptWaitsForAnEarlierCancel(t *testing.T) {
	m, ws := newQueueUI(t)
	cancel := m.stopAgent(ws.AgentCancel)
	batch := m.sendMessage("next")().(tea.BatchMsg)

	submitted := make(chan struct{})
	go func() {
		defer close(submitted)
		for _, cmd := range batch {
			if cmd != nil {
				cmd()
			}
		}
	}()
	select {
	case <-submitted:
		t.Fatal("the prompt overtook the cancel")
	case <-time.After(50 * time.Millisecond):
	}
	require.Nil(t, cancel())
	<-submitted
	require.Equal(t, 1, ws.cancelCalls)
	require.Equal(t, []string{"next"}, ws.queued)
}

func TestStopAgentDeliversInOrder(t *testing.T) {
	m, _ := newQueueUI(t)
	var got []string
	first := m.stopAgent(func(string) { got = append(got, "first") })
	second := m.stopAgent(func(string) { got = append(got, "second") })

	go second()
	require.Equal(t, tea.Msg(nil), first())
	<-m.agentStopped
	require.Equal(t, []string{"first", "second"}, got)
}

// A queue read before a clear reached the agent must not outlast it.
func TestClearedQueueDropsEarlierFetches(t *testing.T) {
	m, ws := newQueueUI(t)
	ws.queued = []string{"old"}
	m.promptQueue.SetFetched(queuedTexts(ws.queued...))
	early := m.dispatchPromptQueueRefresh()().(promptQueueMsg)
	m.cancelAgent()
	require.Empty(t, m.promptQueue.Items())

	// Discarding the early read starts another, still ahead of the clear.
	again := m.applyPromptQueue(early)[0]().(promptQueueMsg)
	ws.queued = nil
	m.Update(queueClearedMsg{})
	for _, cmd := range m.applyPromptQueue(again) {
		m.applyPromptQueue(cmd().(promptQueueMsg))
	}
	require.Empty(t, m.promptQueue.Items())
}
