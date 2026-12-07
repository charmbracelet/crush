package model

import (
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/attachments"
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

	u.promptQueue.SetFetched([]string{subagent.PromptText(), channel})
	require.Zero(t, u.promptQueue.Shown())
	require.False(t, u.promptQueue.ServerQueued(), "esc has nothing of the user's to clear")
	u.updateLayoutAndSize()
	require.Zero(t, u.pillsAreaHeight(), "nothing to pin for a queue the user cannot see")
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

// Queued prompts read like the user messages they become, under a
// "Queued" divider and with a dashed bar until they are sent.
func TestQueuedPromptsReadLikeTheirMessages(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	u.session = &session.Session{ID: "s1"}
	u.promptQueue.SetFetched([]string{"Keep ctrl+t working", "Then open a PR"})

	lines := strippedLines(u.queuedLines(80))
	require.Regexp(t, `^  Queued ─+$`, lines[0])
	require.Equal(t, []string{"╎ Keep ctrl+t working", "", "╎ Then open a PR"}, lines[1:])
	require.Len(t, u.queuedItems, 2, "each prompt keeps the item that renders it")

	u.promptQueue.SetFetched([]string{"Then open a PR"})
	u.queuedLines(80)
	require.Len(t, u.queuedItems, 1, "a prompt that went out drops its item")
}

// A long prompt keeps its first lines, and prompts past a third of the
// screen are counted instead, so the chat keeps most of its room.
func TestQueuedPromptsStayShort(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	u.height = 30
	u.session = &session.Session{ID: "s1"}
	long := strings.Repeat("word ", 200)
	prompts := []string{long}
	for i := range 6 {
		prompts = append(prompts, fmt.Sprintf("prompt %d", i))
	}
	u.promptQueue.SetFetched(prompts)

	lines := strippedLines(u.queuedLines(60))
	require.LessOrEqual(t, len(lines), u.height/3+1)
	require.Equal(t, "╎ …", lines[maxQueuedLines], "the cut stays under the prompt's bar")
	require.Regexp(t, `^  \+\d+ more$`, lines[len(lines)-1])
}

func TestPillsLeaveRoomForAttachments(t *testing.T) {
	t.Parallel()

	todos := []session.Todo{{Content: "a", Status: session.TodoStatusPending}}
	for _, tc := range []struct {
		name     string
		todos    []session.Todo
		expanded bool
		gap      bool
	}{
		{"queued prompts end flush", nil, false, true},
		{"the pill's frame keeps its distance", todos, false, false},
		{"an open list ends flush", todos, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			u := newTestUI()
			u.attachments = attachments.New(attachments.NewRenderer(u.com.Styles.Attachments), attachments.Keymap{})
			u.session = &session.Session{ID: "s1", Todos: tc.todos}
			u.promptQueue.SetFetched([]string{"queued"})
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
