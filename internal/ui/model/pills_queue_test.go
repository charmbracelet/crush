package model

import (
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
	require.Zero(t, u.pillsAreaHeight(), "no dock for a queue the user cannot see")
}

func TestQueueRowsKeepMultilinePromptOnOneRow(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	sty := u.com.Styles
	rows := queueRows([]string{"first\nsecond", "third"}, 40, sty.Pills.QueueBar, sty)
	require.Len(t, rows, 2)
	require.Contains(t, ansi.Strip(rows[0]), "1 first second")
	require.Contains(t, ansi.Strip(rows[1]), "2 third")
}

func TestPillsLeaveRoomForAttachments(t *testing.T) {
	t.Parallel()

	for _, expanded := range []bool{false, true} {
		u := newTestUI()
		u.attachments = attachments.New(attachments.NewRenderer(u.com.Styles.Attachments), attachments.Keymap{})
		u.session = &session.Session{ID: "s1"}
		u.promptQueue.SetFetched([]string{"queued"})
		u.pillsExpanded = expanded
		u.focusedPillSection = pillSectionQueue

		u.updateLayoutAndSize()
		without := u.layout.pills.Dy()
		u.changeAttachments(func() bool {
			return u.attachments.Update(message.Attachment{FileName: "paste_1.txt", MimeType: "text/plain", Content: []byte("x")})
		})
		require.Equal(t, without+1, u.layout.pills.Dy(), "adding an attachment relays out")
		require.Equal(t, u.pillsAreaHeight(), strings.Count(u.pillsView, "\n")+1)
	}
}
