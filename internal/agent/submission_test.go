package agent

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/charmbracelet/crush/internal/agent/notify"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/pubsub"
)

func TestSubmissionDoesNotReserveTurn(t *testing.T) {
	t.Parallel()
	a, _ := newCancelTestAgent(t)
	a.enqueueCall(SessionAgentCall{SessionID: "s", SubmissionID: "fold", Prompt: "first"})
	a.enqueueCall(SessionAgentCall{SessionID: "s", RunID: "cli", Prompt: "second"})
	fold, cancelled := a.drainQueueForStep("s")
	require.Empty(t, cancelled)
	require.Len(t, fold, 1)
	require.Equal(t, "fold", fold[0].SubmissionID)
	require.Equal(t, []message.QueuedPrompt{{Text: "second"}}, a.QueuedPromptsList("s"))
}

func TestSubmissionDoesNotEndQueuedWork(t *testing.T) {
	t.Parallel()
	broker := pubsub.NewBroker[notify.Notification]()
	ch := broker.Subscribe(t.Context())
	a := &sessionAgent{notify: broker}
	var completions []notify.RunComplete
	call := SessionAgentCall{SessionID: "s", SubmissionID: "first", OnComplete: func(rc notify.RunComplete) {
		completions = append(completions, rc)
	}}
	for _, continued := range []bool{true, false} {
		out := turnOutcome{continued: continued}
		a.announceTurn(t.Context(), call, out)
		a.completeTurn(t.Context(), call, out, true)
		require.Empty(t, completions, "only the last turn should end pending work")
	}
	broker.Shutdown()
	var finished []notify.Notification
	for ev := range ch {
		finished = append(finished, ev.Payload)
	}
	require.Len(t, finished, 1, "a continuation should not announce completion")
	require.Equal(t, notify.TypeAgentFinished, finished[0].Type)
	require.Equal(t, "first", finished[0].SubmissionID)

	call.SubmissionID = ""
	a.completeTurn(t.Context(), call, turnOutcome{}, false)
	require.Len(t, completions, 1)
	require.Empty(t, completions[0].SubmissionID)
}

func TestSubmissionFinishReason(t *testing.T) {
	t.Parallel()
	for reason, want := range map[message.FinishReason]string{
		message.FinishReasonError:         "provider error",
		message.FinishReasonContentFilter: "content filter",
		message.FinishReasonEndTurn:       "",
	} {
		var rc notify.RunComplete
		call := SessionAgentCall{SubmissionID: "s", OnComplete: func(result notify.RunComplete) { rc = result }}
		out := turnOutcome{assistant: &message.Message{Parts: []message.ContentPart{message.Finish{Reason: reason}}}}
		new(sessionAgent).completeTurn(t.Context(), call, out, false)
		require.Empty(t, rc.RunID)
		require.Equal(t, "s", rc.SubmissionID)
		require.Empty(t, rc.Error)
		require.Equal(t, want, rc.ErrorCategory)
	}
}
