package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"charm.land/fantasy/v2"
	fantasyagent "charm.land/fantasy/v2/agent"
	"charm.land/fantasy/v2/fantasytest"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/stretchr/testify/require"
)

func TestRun_PreservesFoldedQueuedPromptAcrossAutonomousSteps(t *testing.T) {
	t.Parallel()

	env := testEnv(t)
	secondEntered := make(chan struct{})
	releaseSecond := make(chan struct{})
	model := &fantasytest.Fake{}
	model.Reply = func(_ context.Context, n int, _ *fantasy.Request) fantasytest.Turn {
		if n == 1 {
			close(secondEntered)
			<-releaseSecond
		}
		if n < 3 {
			return toolCallTurn("echo", fmt.Sprintf(`{"message":"folded step %d"}`, n))
		}
		return textTurn("Finished.")
	}
	small := textModel("title")
	echo := fantasyagent.NewTool("echo", "Echo a message.", func(_ context.Context, in struct {
		Message string `json:"message"`
	},
	) (string, error) {
		return in.Message, nil
	})
	agent := testSessionAgent(env, model, small, "system", echo)

	sess, err := env.sessions.Create(t.Context(), "session")
	require.NoError(t, err)

	firstDone := make(chan error, 1)
	go func() {
		_, runErr := agent.Run(t.Context(), SessionAgentCall{
			SessionID: sess.ID,
			Prompt:    "initial task",
		})
		firstDone <- runErr
	}()

	select {
	case <-secondEntered:
	case <-t.Context().Done():
		t.Fatal("second autonomous step did not start")
	}

	const queuedPrompt = "Please pause and report progress."
	_, err = agent.Run(t.Context(), SessionAgentCall{
		SessionID: sess.ID,
		Prompt:    queuedPrompt,
	})
	require.NoError(t, err)
	close(releaseSecond)
	require.NoError(t, <-firstDone)

	reqs := model.Requests()
	require.Len(t, reqs, 4)

	foldedWirePrompt := wireMessages(t, &reqs[2])
	nextWirePrompt := wireMessages(t, &reqs[3])
	require.Greater(t, len(nextWirePrompt), len(foldedWirePrompt))
	require.Equal(t, foldedWirePrompt, nextWirePrompt[:len(foldedWirePrompt)])

	queuedMessage := foldedWirePrompt[len(foldedWirePrompt)-1]
	var decoded fantasy.Message
	require.NoError(t, json.Unmarshal(queuedMessage, &decoded))
	require.Equal(t, fantasy.RoleUser, decoded.Role)
	require.Len(t, decoded.Parts, 1)
	require.Equal(t, message.MidTurnUserNote+queuedPrompt, decoded.Parts[0].Text)
}

func TestRun_FramesFoldedReport(t *testing.T) {
	t.Parallel()

	env := testEnv(t)
	secondEntered := make(chan struct{})
	releaseSecond := make(chan struct{})
	model := &fantasytest.Fake{}
	model.Reply = func(_ context.Context, n int, _ *fantasy.Request) fantasytest.Turn {
		if n == 1 {
			close(secondEntered)
			<-releaseSecond
		}
		if n < 3 {
			return toolCallTurn("echo", fmt.Sprintf(`{"message":"folded step %d"}`, n))
		}
		return textTurn("Finished.")
	}
	small := textModel("title")
	echo := fantasyagent.NewTool("echo", "Echo a message.", func(_ context.Context, in struct {
		Message string `json:"message"`
	},
	) (string, error) {
		return in.Message, nil
	})
	agent := testSessionAgent(env, model, small, "system", echo)

	sess, err := env.sessions.Create(t.Context(), "session")
	require.NoError(t, err)

	firstDone := make(chan error, 1)
	go func() {
		_, runErr := agent.Run(t.Context(), SessionAgentCall{
			SessionID: sess.ID,
			Prompt:    "initial task",
		})
		firstDone <- runErr
	}()

	select {
	case <-secondEntered:
	case <-t.Context().Done():
		t.Fatal("second autonomous step did not start")
	}

	report := message.SubAgentReport{Label: "betty-review", Output: "two findings"}
	_, err = agent.Run(t.Context(), SessionAgentCall{
		SessionID: sess.ID,
		Prompt:    report.PromptText(),
		Report:    &report,
	})
	require.NoError(t, err)
	close(releaseSecond)
	require.NoError(t, <-firstDone)

	reqs := model.Requests()
	require.Len(t, reqs, 4)

	folded := report
	folded.MidTurn = true
	last := reqs[2].Messages[len(reqs[2].Messages)-1]
	require.Equal(t, fantasy.RoleUser, last.Role)
	require.Len(t, last.Parts, 1)
	text := last.Parts[0]
	require.Equal(t, fantasy.PartText, text.Kind)
	require.Equal(t, folded.PromptText(), text.Text)
	require.Contains(t, text.Text, "arrived while you were working")

	msgs, err := env.messages.List(t.Context(), sess.ID)
	require.NoError(t, err)
	var stored []message.SubAgentReport
	for _, msg := range msgs {
		stored = append(stored, msg.SubAgentReports()...)
	}
	require.Equal(t, []message.SubAgentReport{folded}, stored)
}

func TestMidTurnCall(t *testing.T) {
	t.Parallel()

	report := message.SubAgentReport{Label: "a", Output: "b"}
	got, note := midTurnCall(SessionAgentCall{Report: &report})
	require.Empty(t, note)
	require.True(t, got.Report.MidTurn)
	require.False(t, report.MidTurn, "the queued report is not mutated")

	_, note = midTurnCall(SessionAgentCall{Prompt: "hi"})
	require.Equal(t, message.MidTurnUserNote, note)

	_, note = midTurnCall(SessionAgentCall{Prompt: "continue", HiddenUserMessage: true})
	require.Empty(t, note)
}
