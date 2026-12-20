package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"charm.land/fantasy/v2"
	fantasyagent "charm.land/fantasy/v2/agent"
	"charm.land/fantasy/v2/fantasytest"
	"github.com/stretchr/testify/require"
)

// replayReply streams one reasoning part, one text part and one tool call
// on the first call, a final answer on the second, and a continuation after.
func replayReply(secondEntered, releaseSecond chan struct{}) func(context.Context, int, *fantasy.Request) fantasytest.Turn {
	return func(_ context.Context, n int, _ *fantasy.Request) fantasytest.Turn {
		if n == 1 {
			close(secondEntered)
			<-releaseSecond
		}
		switch n {
		case 0:
			return fantasytest.Turn{Parts: []fantasy.Part{
				reasoningPart("Thinking.\n"),
				fantasy.TextPart("Working on it.\n\n"),
				fantasy.ToolCallPart(fantasy.ToolCall{ID: "call-1", Name: "echo", Input: []byte(`{"message":"hello"}`)}),
			}}
		case 1:
			return textTurn("\nFinal answer.\n\n")
		default:
			return textTurn("continued")
		}
	}
}

// longReplayReply scripts toolSteps turns with reasoning, text and two tool
// calls, then a progress report and a continuation.
func longReplayReply(toolSteps int) func(context.Context, int, *fantasy.Request) fantasytest.Turn {
	return func(_ context.Context, n int, _ *fantasy.Request) fantasytest.Turn {
		if n < toolSteps {
			padding := strings.Repeat(fmt.Sprintf("step-%02d payload ", n), 160)
			parts := []fantasy.Part{
				reasoningPart(fmt.Sprintf("Reasoning step %02d.\n%s\n", n, padding)),
				fantasy.TextPart(fmt.Sprintf("\nProgress step %02d.\n%s\n\n", n, padding)),
			}
			for toolIndex := range 2 {
				parts = append(parts, fantasy.ToolCallPart(fantasy.ToolCall{
					ID:    fmt.Sprintf("call-%02d-%d", n, toolIndex),
					Name:  "echo",
					Input: []byte(fmt.Sprintf(`{"message":"tool step %02d result %d"}`, n, toolIndex)),
				}))
			}
			return fantasytest.Turn{Parts: parts}
		}
		if n == toolSteps {
			return textTurn("\nStopped with a progress report.\n\n")
		}
		return textTurn("Continuing.")
	}
}

// wireMessages renders a request's messages the way the wire sees them:
// without cache hints or provider parts, which differ between a live step
// and one replayed from storage.
func wireMessages(t *testing.T, req *fantasy.Request) []json.RawMessage {
	t.Helper()
	msgs := withoutProviderExtras(req.Messages)
	out := make([]json.RawMessage, len(msgs))
	for i := range msgs {
		data, err := json.Marshal(msgs[i])
		require.NoError(t, err)
		out[i] = data
	}
	return out
}

// withoutProviderExtras drops the provider-owned fields of a transcript so a
// live step and its replayed copy compare equal.
func withoutProviderExtras(messages []fantasy.Message) []fantasy.Message {
	messages = cloneFantasyMessages(messages)
	for i := range messages {
		for j := range messages[i].Parts {
			part := &messages[i].Parts[j]
			part.Cache = nil
			part.Annotations = nil
			part.Provider = nil
			if part.Reasoning != nil {
				part.Reasoning.Signature = nil
				part.Reasoning.Encrypted = nil
				part.Reasoning.ID = ""
				part.Reasoning.Producer = ""
			}
		}
	}
	return messages
}

func TestRun_ReplaysPersistedHistoryWithoutChangingPromptPrefix(t *testing.T) {
	t.Parallel()

	env := testEnv(t)
	secondEntered := make(chan struct{})
	releaseSecond := make(chan struct{})
	model := &fantasytest.Fake{Reply: replayReply(secondEntered, releaseSecond)}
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
			RunID:     "first-run",
			Prompt:    "  first turn\n\n",
		})
		firstDone <- runErr
	}()

	select {
	case <-secondEntered:
	case <-t.Context().Done():
		t.Fatal("second autonomous step did not start")
	}

	_, err = agent.Run(t.Context(), SessionAgentCall{
		SessionID: sess.ID,
		RunID:     "second-run",
		Prompt:    "second turn",
	})
	require.NoError(t, err)
	close(releaseSecond)
	require.NoError(t, <-firstDone)

	calls := model.Requests()
	require.Len(t, calls, 3)

	replayedPrompt := withoutProviderExtras(calls[2].Messages)

	inMemoryWirePrefix := wireMessages(t, &calls[1])
	replayedWirePrompt := wireMessages(t, &calls[2])
	require.Greater(t, len(replayedWirePrompt), len(inMemoryWirePrefix))
	require.Equal(t, inMemoryWirePrefix, replayedWirePrompt[:len(inMemoryWirePrefix)])
	require.Equal(t, calls[1].Tools, calls[2].Tools)

	var foundFinalAnswer bool
	for _, msg := range replayedPrompt {
		if msg.Role != fantasy.RoleAssistant {
			continue
		}
		for _, part := range msg.Parts {
			if part.Kind == fantasy.PartText && part.Text == "\nFinal answer.\n\n" {
				foundFinalAnswer = true
			}
		}
	}
	require.True(t, foundFinalAnswer)
}

func TestRun_ReplaysLongOpenAIHistoryWithoutChangingWirePrefix(t *testing.T) {
	t.Parallel()

	const toolSteps = 12

	env := testEnv(t)
	model := &fantasytest.Fake{Reply: longReplayReply(toolSteps)}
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

	_, err = agent.Run(t.Context(), SessionAgentCall{
		SessionID: sess.ID,
		RunID:     "long-run",
		Prompt:    "work through the long task",
	})
	require.NoError(t, err)

	_, err = agent.Run(t.Context(), SessionAgentCall{
		SessionID: sess.ID,
		RunID:     "continue-run",
		Prompt:    "please continue",
	})
	require.NoError(t, err)

	calls := model.Requests()
	require.Len(t, calls, toolSteps+2)

	inMemoryPrompt := withoutProviderExtras(calls[toolSteps].Messages)
	replayedPrompt := withoutProviderExtras(calls[toolSteps+1].Messages)
	require.Greater(t, len(replayedPrompt), len(inMemoryPrompt))

	inMemoryWirePrefix := wireMessages(t, &calls[toolSteps])
	replayedWirePrompt := wireMessages(t, &calls[toolSteps+1])
	require.Greater(t, len(replayedWirePrompt), len(inMemoryWirePrefix))
	require.Greater(t, len(inMemoryWirePrefix), toolSteps*2)
	require.Equal(t, inMemoryWirePrefix, replayedWirePrompt[:len(inMemoryWirePrefix)])
	require.Equal(t, calls[toolSteps].Tools, calls[toolSteps+1].Tools)

	var wireBytes int
	for _, msg := range inMemoryWirePrefix {
		wireBytes += len(msg)
	}
	require.Greater(t, wireBytes, 50_000)
}
