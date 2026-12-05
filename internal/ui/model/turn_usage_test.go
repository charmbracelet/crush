package model

import (
	"testing"

	"github.com/charmbracelet/crush/internal/message"
	"github.com/stretchr/testify/require"
)

func stepMessage(id string, input int64) message.Message {
	return message.Message{
		ID:   id,
		Role: message.Assistant,
		Parts: []message.ContentPart{message.Finish{
			Reason:      message.FinishReasonEndTurn,
			InputTokens: input,
		}},
	}
}

func TestTurnStepFinishesUpsertsInOrder(t *testing.T) {
	t.Parallel()

	var m UI
	m.recordTurnStep(&message.Message{ID: "a1", Role: message.Assistant})
	require.Empty(t, m.turnStepFinishes(), "an unfinished step contributes no row")

	first := stepMessage("a1", 10)
	m.recordTurnStep(&first)
	second := stepMessage("a2", 20)
	m.recordTurnStep(&second)

	finishes := m.turnStepFinishes()
	require.Len(t, finishes, 2)
	require.Equal(t, int64(10), finishes[0].InputTokens)
	require.Equal(t, int64(20), finishes[1].InputTokens)

	updated := stepMessage("a1", 15)
	m.recordTurnStep(&updated)
	finishes = m.turnStepFinishes()
	require.Len(t, finishes, 2, "an update replaces the row instead of appending")
	require.Equal(t, int64(15), finishes[0].InputTokens)
}

func TestTurnStepFinishesIgnoreSummariesAndResets(t *testing.T) {
	t.Parallel()

	var m UI
	summary := stepMessage("s1", 10)
	summary.IsSummaryMessage = true
	m.recordTurnStep(&summary)
	require.Empty(t, m.turnStepFinishes())

	m.recordTurnStep(&message.Message{ID: "u1", Role: message.User})
	require.Empty(t, m.turnStepFinishes())

	step := stepMessage("a1", 10)
	m.recordTurnStep(&step)
	require.Len(t, m.turnStepFinishes(), 1)

	m.resetTurnSteps()
	require.Empty(t, m.turnStepFinishes())
}
