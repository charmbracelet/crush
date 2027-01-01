package agent

import (
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/agent/notify"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/stretchr/testify/require"
)

// TestQueueChangesAreReported covers what a client showing a session's
// waiting prompts relies on: every change arrives with the prompts still
// waiting, and nothing arrives when they are the same as before.
func TestQueueChangesAreReported(t *testing.T) {
	t.Parallel()

	broker := pubsub.NewBroker[notify.QueueChanged]()
	t.Cleanup(broker.Shutdown)
	changes := broker.Subscribe(t.Context())
	sa, _ := newCancelTestAgent(t)
	sa.messageQueue = newMessageQueue(broker)
	requireReport := func(count int, prompts ...string) {
		t.Helper()
		require.ElementsMatch(t, queuedTexts(prompts...), sa.QueuedPromptsList("s"))
		select {
		case ev := <-changes:
			require.Equal(t, notify.QueueChanged{
				SessionID: "s", Count: count, Prompts: append([]string{}, prompts...),
			}, ev.Payload)
		case <-time.After(5 * time.Second):
			t.Fatal("the change was not reported")
		}
	}

	sa.enqueueCall(SessionAgentCall{SessionID: "s", RunID: "r1", Prompt: "first"})
	requireReport(1, "first")

	// A run looks at the queue at every step, and leaves a prompt that is to
	// run as its own turn waiting.
	sa.drainQueueForStep("s")
	sa.drainQueueForStep("s")

	sa.enqueueCall(SessionAgentCall{SessionID: "s", Prompt: "continue", HiddenUserMessage: true})
	requireReport(2, "first")
	sa.ClearQueue("s")
	requireReport(0)

	sa.ClearQueue("s")
	sa.drainQueueForStep("s")
	broker.Shutdown()
	ev, open := <-changes
	require.False(t, open, "reported without a change: %+v", ev.Payload)
}

func TestQueuedAttachmentsAreListed(t *testing.T) {
	t.Parallel()
	sa, _ := newCancelTestAgent(t)
	sa.enqueueCall(SessionAgentCall{SessionID: "s", Attachments: []message.Attachment{{FileName: "skill", MimeType: "text/markdown", Content: []byte("x")}}})
	prompts := sa.QueuedPromptsList("s")
	require.Equal(t, []message.QueuedPrompt{{Attachments: []message.QueuedAttachment{{Name: "skill", MimeType: "text/markdown"}}}}, prompts)
	require.Equal(t, "skill", prompts[0].Label())
}

// queuedTexts returns prompts with nothing attached.
func queuedTexts(texts ...string) []message.QueuedPrompt {
	prompts := make([]message.QueuedPrompt, len(texts))
	for i, text := range texts {
		prompts[i].Text = text
	}
	return prompts
}
