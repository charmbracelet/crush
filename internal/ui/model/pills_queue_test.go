package model

import (
	"fmt"
	"image"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/attachments"
	"github.com/charmbracelet/crush/internal/ui/chat"
	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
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

// cancelRecorder is a test workspace that records the queued prompts the
// UI cancels, as "prompt#nth".
type cancelRecorder struct {
	*testWorkspace
	canceled []string
}

func (w *cancelRecorder) AgentCancelQueuedPrompt(_, prompt string, nth int) bool {
	w.canceled = append(w.canceled, fmt.Sprintf("%s#%d", prompt, nth))
	return true
}

// findAllPainted returns where text starts on each line of frame that
// shows it, top to bottom.
func findAllPainted(frame, text string) []image.Point {
	var at []image.Point
	for y, line := range strings.Split(ansi.Strip(frame), "\n") {
		if before, _, ok := strings.Cut(line, text); ok {
			at = append(at, image.Pt(ansi.StringWidth(before), y))
		}
	}
	return at
}

// frameCell returns the cell of u's frame at p.
func frameCell(u *UI, p image.Point) *uv.Cell {
	buf := uv.NewScreenBuffer(u.width, u.height)
	uv.NewStyledString(u.View().Content).Draw(buf, buf.Bounds())
	return buf.Line(p.Y).At(p.X)
}

// The cross on a queued message lights up under the pointer, and a click
// on it cancels that message while the editor keeps the focus.
func TestQueuedCancelButtonTakesClicks(t *testing.T) {
	t.Parallel()
	u := newTrayUI(t)
	ws := &cancelRecorder{testWorkspace: u.com.Workspace.(*testWorkspace)}
	u.com.Workspace = ws
	u.focus = uiFocusEditor

	crosses := findAllPainted(u.View().Content, styles.RemoveIcon)
	require.Len(t, crosses, 2, "one cross per queued message")
	at := crosses[1]
	lit := func() bool {
		bg := frameCell(u, at).Style.Bg
		return bg != nil && rgb8(bg) == rgb8(u.com.Styles.Messages.QueuedCancelHovered.GetBackground())
	}
	require.False(t, lit())
	u.Update(tea.MouseMotionMsg{X: at.X, Y: at.Y})
	require.True(t, lit(), "the cross lights up under the pointer")
	u.Update(tea.MouseMotionMsg{X: 2, Y: 2})
	require.False(t, lit(), "and goes out when it leaves")

	u.Update(tea.MouseClickMsg{X: at.X, Y: at.Y, Button: tea.MouseLeft})
	require.Equal(t, []string{"second#0"}, ws.canceled)
	require.Equal(t, uiFocusEditor, u.focus, "the editor keeps the focus")
	require.Len(t, u.chat.Queued(), 1)
	require.Equal(t, "first", u.chat.Queued()[0].Prompt())
}

// A selected queued message stays selected while the reply grows above it.
func TestQueuedSelectionSurvivesNewMessages(t *testing.T) {
	t.Parallel()
	u := newTestUI()
	u.session = &session.Session{ID: "s1"}
	u.promptQueue.SetFetched([]string{"first", "second"})
	u.syncQueuedItems()
	first := u.chat.Queued()[0]
	u.chat.SetSelected(u.chat.Len() - 2)
	require.Same(t, first, u.chat.SelectedQueued())

	u.chat.AppendMessages(testMessageItem{id: "reply", text: "Here are reasons"})
	require.Equal(t, []string{"reply", "queued: first", "queued: second"}, transcript(u))
	require.Same(t, first, u.chat.SelectedQueued())
}
