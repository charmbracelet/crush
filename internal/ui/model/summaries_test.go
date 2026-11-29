package model

import (
	"testing"

	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/stretchr/testify/require"
)

func TestSummaryCount(t *testing.T) {
	t.Parallel()

	summary := func(reason message.FinishReason) message.Message {
		msg := message.Message{Role: message.Assistant, IsSummaryMessage: true}
		if reason != "" {
			msg.Parts = []message.ContentPart{message.Finish{Reason: reason}}
		}
		return msg
	}
	msgs := []message.Message{
		{Role: message.User},
		summary(message.FinishReasonEndTurn),
		summary(message.FinishReasonError),
		summary(message.FinishReasonCanceled),
		summary(""), // Still streaming.
		{Role: message.Assistant, Parts: []message.ContentPart{message.Finish{Reason: message.FinishReasonEndTurn}}},
		summary(message.FinishReasonEndTurn),
	}
	require.Equal(t, 2, countSummaries(msgs))

	m := &UI{session: &session.Session{ID: "a"}}
	m.summaries.sessionID, m.summaries.count = "a", 2
	require.Equal(t, 2, m.summaryCount())

	m.countSummary("a")
	require.Equal(t, 3, m.summaryCount())

	// A count for another session never shows, and restarts from zero.
	m.session = &session.Session{ID: "b"}
	require.Equal(t, 0, m.summaryCount())
	m.countSummary("b")
	require.Equal(t, 1, m.summaryCount())
}
