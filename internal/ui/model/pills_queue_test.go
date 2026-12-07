package model

import (
	"strings"
	"testing"

	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/attachments"
	"github.com/charmbracelet/crush/internal/ui/chat"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

// The queue shows what the user sent. Reports from subagents and
// background jobs, and channel events, are queued by the system and stay
// out of it.
func TestQueueHidesPromptsTheSystemQueued(t *testing.T) {
	t.Parallel()

	subagent := message.SubAgentReport{Label: "nancy-roadrunner-recheck", Output: "Verification complete."}
	job := message.SubAgentReport{Job: "07A", Label: "go test ./...", Output: "ok"}
	channel := `<channel source="ci">build failed</channel>`

	u := newTestUI()
	u.session = &session.Session{ID: "s1"}
	u.promptQueue.SetFetched([]string{subagent.PromptText(), "first", job.PromptText(), channel})
	require.Equal(t, []string{"first"}, u.promptQueue.Items())
	require.True(t, u.promptQueue.ServerQueued())
	u.syncQueuedItems()
	require.Equal(t, []string{"queued: first"}, transcript(u))

	u.promptQueue.SetFetched([]string{subagent.PromptText(), channel})
	require.Zero(t, u.promptQueue.Shown())
	require.False(t, u.promptQueue.ServerQueued(), "esc has nothing of the user's to clear")
	u.syncQueuedItems()
	require.Empty(t, transcript(u), "nothing to show for a queue the user cannot see")
}

// strippedLines returns lines without styling or the trailing spaces the
// markdown renderer pads with.
func strippedLines(lines []string) []string {
	out := make([]string, len(lines))
	for i, line := range lines {
		out[i] = strings.TrimRight(ansi.Strip(line), " ")
	}
	return out
}

// transcript lists the chat's items: queued prompts by their text, the
// rest by id.
func transcript(u *UI) []string {
	var items []string
	for i := range u.chat.Len() {
		item := u.chat.MessageItemAt(i)
		if queued, ok := item.(*chat.QueuedUserItem); ok {
			items = append(items, "queued: "+queued.Prompt())
			continue
		}
		items = append(items, item.ID())
	}
	return items
}

// Queued prompts end the transcript, under the running turn's output and
// spinner however the turn grows, and leave it as they go out. They take
// no room from the to-do pill.
func TestQueuedPromptsWaitUnderTheTurn(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	u.session = &session.Session{ID: "s1"}
	u.showPendingTurn("s1", "Think of reasons", nil)
	u.promptQueue.SetFetched([]string{"first", "second"})
	u.syncQueuedItems()
	require.Equal(t, []string{chat.PendingUserID, chat.PendingAssistantID, "queued: first", "queued: second"}, transcript(u))
	require.Zero(t, u.pillsAreaHeight())

	u.chat.AppendMessages(testMessageItem{id: "reply", text: "Here are reasons"})
	require.Equal(t, []string{chat.PendingUserID, "reply", chat.PendingAssistantID, "queued: first", "queued: second"}, transcript(u))

	second := u.chat.Queued()[1]
	u.promptQueue.SetFetched([]string{"second"})
	u.syncQueuedItems()
	require.Equal(t, []string{chat.PendingUserID, "reply", chat.PendingAssistantID, "queued: second"}, transcript(u))
	require.Same(t, second, u.chat.Queued()[0], "a prompt still queued keeps its item")

	u.chat.SetMessages(testMessageItem{id: "stored", text: "Think of reasons"})
	u.syncQueuedItems()
	require.Equal(t, []string{"stored", "queued: second"}, transcript(u), "a reloaded transcript gets them back")
}

func TestPillsLeaveRoomForAttachments(t *testing.T) {
	t.Parallel()

	todos := []session.Todo{{Content: "a", Status: session.TodoStatusPending}}
	for _, tc := range []struct {
		name     string
		expanded bool
		gap      bool
	}{
		{"the pill's frame keeps its distance", false, false},
		{"an open list ends flush", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			u := newTestUI()
			u.attachments = attachments.New(attachments.NewRenderer(u.com.Styles.Attachments), attachments.Keymap{})
			u.session = &session.Session{ID: "s1", Todos: todos}
			u.pillsExpanded = tc.expanded

			u.updateLayoutAndSize()
			without := u.layout.pills.Dy()
			u.changeAttachments(func() bool {
				return u.attachments.Update(message.Attachment{FileName: "paste_1.txt", MimeType: "text/plain", Content: []byte("x")})
			})
			gap := 0
			if tc.gap {
				gap = 1
			}
			require.Equal(t, without+gap, u.layout.pills.Dy())
			require.Equal(t, u.pillsAreaHeight(), strings.Count(u.pillsView, "\n")+1)
		})
	}
}
