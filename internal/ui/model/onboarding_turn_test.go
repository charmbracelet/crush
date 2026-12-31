package model

import (
	"context"
	"errors"
	"testing"

	"github.com/charmbracelet/crush/internal/agent"
	"github.com/charmbracelet/crush/internal/agent/notify"
	"github.com/charmbracelet/crush/internal/event"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/stretchr/testify/require"
)

type onboardingTurnWorkspace struct {
	*countingWorkspace
	id        string
	runID     string
	err       error
	published bool
}

func (w *onboardingTurnWorkspace) AgentRun(ctx context.Context, _, _ string, _ ...message.Attachment) error {
	w.id = message.SubmissionID(ctx)
	w.runID = agent.RunIDFromContext(ctx)
	if w.published {
		agent.MarkRunCompletePublished(ctx)
	}
	return w.err
}

type recordedTurnEvent struct {
	name  string
	props []any
}

func newOnboardingTurnUI(t *testing.T) (*UI, *onboardingTurnWorkspace, *[]recordedTurnEvent) {
	t.Helper()
	t.Cleanup(func() { common.StopTurn("s1") })
	ws := &onboardingTurnWorkspace{countingWorkspace: &countingWorkspace{ready: true}}
	u := newBusyUI(ws)
	warmCaches(u, false)
	u.agentModel.ModelCfg.Provider = "openai"
	u.agentModel.ModelCfg.Model = "test"
	var events []recordedTurnEvent
	u.com.Onboarding = event.NewOnboarding(func(name string, props ...any) {
		events = append(events, recordedTurnEvent{name, props})
	})
	u.com.Onboarding.Start()
	u.com.Onboarding.Completed("picker")
	events = nil
	return u, ws, &events
}

func TestOnboardingTurnMatchesSubmittedRequest(t *testing.T) {
	u, ws, captured := newOnboardingTurnUI(t)
	u.Update(submit(t, u, "private prompt"))
	first := ws.id
	require.NotEmpty(t, first)
	require.Empty(t, ws.runID, "measurement cannot reserve an independent turn")
	require.Len(t, *captured, 1)
	require.Equal(t, "crush onboarding first prompt sent", (*captured)[0].name)
	require.Contains(t, (*captured)[0].props, "openai")
	require.NotContains(t, (*captured)[0].props, "private prompt")

	// A follow-up can be folded into the active turn, so it gets no ID.
	require.Empty(t, submit(t, u, "followup").submissionID)
	require.Empty(t, ws.id)
	require.Empty(t, ws.runID)
	u.Update(runCompleteMsg(notify.RunComplete{RunID: first}))
	u.Update(runCompleteMsg(notify.RunComplete{SubmissionID: "other"}))
	u.Update(runCompleteMsg(notify.RunComplete{SubmissionID: first, SessionID: "other"}))
	require.Len(t, *captured, 1)

	rc := notify.RunComplete{SubmissionID: first, Error: "private detail", ErrorCategory: "auth"}
	u.Update(runCompleteMsg(rc))
	require.Len(t, *captured, 2)
	require.Equal(t, "crush onboarding first turn finished", (*captured)[1].name)
	require.Contains(t, (*captured)[1].props, "auth")
	require.NotContains(t, (*captured)[1].props, "private detail")
	require.True(t, u.com.Onboarding.AwaitingResponse())

	u.agentModel.ModelCfg.Provider = "anthropic"
	u.Update(submit(t, u, "retry"))
	require.NotEmpty(t, ws.id)
	require.NotEqual(t, first, ws.id)
	u.Update(runCompleteMsg(notify.RunComplete{SubmissionID: first}))
	require.Len(t, *captured, 2)
	u.Update(runCompleteMsg(notify.RunComplete{SubmissionID: ws.id, Text: "private response"}))
	u.Update(runCompleteMsg(notify.RunComplete{SubmissionID: ws.id}))
	require.Len(t, *captured, 3)
	require.Equal(t, "crush onboarding first successful response", (*captured)[2].name)
	require.Contains(t, (*captured)[2].props, "anthropic")
	require.NotContains(t, (*captured)[2].props, "private response")
	require.False(t, u.com.Onboarding.AwaitingResponse())
	require.Empty(t, submit(t, u, "next").submissionID)
}

func TestOnboardingTurnHandoff(t *testing.T) {
	u, ws, captured := newOnboardingTurnUI(t)
	u.Update(submit(t, u, "first"))
	first := ws.id
	require.NotEmpty(t, first)
	require.Empty(t, ws.runID)
	u.Update(submit(t, u, "queued"))
	require.Empty(t, ws.id)
	require.True(t, u.turnInFlight("s1"))

	// The agent announces a success and hands off to the queued prompt.
	// Only the final turn will produce a RunComplete.
	u.handleAgentNotification(notify.Notification{Type: notify.TypeAgentFinished, SessionID: "s1", SubmissionID: first})
	require.True(t, u.turnInFlight("s1"))
	require.Len(t, *captured, 3)
	require.Equal(t, "crush onboarding first successful response", (*captured)[2].name)
	u.Update(finished())
	require.False(t, u.turnInFlight("s1"))
	require.Len(t, *captured, 3)
}

func TestOnboardingTurnProviderStopped(t *testing.T) {
	u, ws, captured := newOnboardingTurnUI(t)
	u.Update(submit(t, u, "first"))
	u.handleAgentNotification(notify.Notification{
		Type: notify.TypeAgentFinished, SessionID: "s1", SubmissionID: ws.id, ErrorCategory: "content filter",
	})
	u.Update(runCompleteMsg(notify.RunComplete{SubmissionID: ws.id, ErrorCategory: "content filter"}))
	require.Len(t, *captured, 2)
	require.Contains(t, (*captured)[1].props, "content filter")
	require.True(t, u.com.Onboarding.AwaitingResponse())
}

func TestOnboardingTurnConcurrentSessions(t *testing.T) {
	u, _, captured := newOnboardingTurnUI(t)
	first := u.beginOnboardingTurn("one")
	u.agentModel.ModelCfg.Provider = "anthropic"
	second := u.beginOnboardingTurn("two")
	require.Len(t, u.activation, 2)
	require.Len(t, *captured, 1)
	u.finishOnboardingTurn("one", first, true, true, "auth")
	require.Len(t, *captured, 2)
	require.Contains(t, (*captured)[1].props, "cancelled")
	require.Contains(t, (*captured)[1].props, "openai")
	u.finishOnboardingTurn("two", second, false, false, "")
	require.Len(t, *captured, 3)
	require.Contains(t, (*captured)[2].props, "anthropic")
	require.Nil(t, u.activation)
}

func TestOnboardingFirstTurnFinishesAfterActivation(t *testing.T) {
	u, _, captured := newOnboardingTurnUI(t)
	first := u.beginOnboardingTurn("one")
	u.agentModel.ModelCfg.Provider = "gemini"
	second := u.beginOnboardingTurn("two")
	u.finishOnboardingTurn("two", second, false, false, "")
	require.False(t, u.com.Onboarding.AwaitingResponse())
	u.finishOnboardingTurn("one", first, false, true, "auth")
	require.Len(t, *captured, 3)
	require.Equal(t, "crush onboarding first successful response", (*captured)[1].name)
	require.Contains(t, (*captured)[1].props, "gemini")
	require.Equal(t, "crush onboarding first turn finished", (*captured)[2].name)
	require.Contains(t, (*captured)[2].props, "openai")
	require.Contains(t, (*captured)[2].props, "auth")
	require.Empty(t, u.activation)
}

func TestOnboardingTurnSkipsGeneratedPrompts(t *testing.T) {
	u, _, captured := newOnboardingTurnUI(t)
	u.Update(sendMessageMsg{Content: "initialize", projectInit: true})
	u.Update(finished())
	u.sendMessageInternal("generated", true)
	u.Update(finished())
	require.Empty(t, *captured)
	require.True(t, u.com.Onboarding.AwaitingResponse())
}

func TestOnboardingTurnSubmissionError(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{context.Canceled, "cancelled"},
		{context.DeadlineExceeded, "timeout"},
		{errors.New("private error"), "unknown"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			u, ws, captured := newOnboardingTurnUI(t)
			ws.err = tc.err
			u.Update(submit(t, u, "first"))
			require.Len(t, *captured, 2)
			require.Contains(t, (*captured)[1].props, tc.want)
			require.Empty(t, u.activation)
			require.True(t, u.com.Onboarding.AwaitingResponse())
		})
	}
}

func TestOnboardingTurnPrefersPublishedOutcome(t *testing.T) {
	u, ws, captured := newOnboardingTurnUI(t)
	ws.err, ws.published = errors.New("later failure"), true
	u.Update(submit(t, u, "first"))
	require.Len(t, *captured, 1)
	u.Update(runCompleteMsg(notify.RunComplete{SubmissionID: ws.id, Error: "sensitive", ErrorCategory: "private field"}))
	require.Len(t, *captured, 2)
	require.Contains(t, (*captured)[1].props, "unknown")
	require.NotContains(t, (*captured)[1].props, "private field")
}
