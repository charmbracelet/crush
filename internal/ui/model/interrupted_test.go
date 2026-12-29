package model

import (
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/agent/notify"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/chat"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

func interruptedFixture() []message.InterruptedWork {
	return []message.InterruptedWork{
		{Label: "betty-auth-review", Resumable: true},
		{Label: "mindy-search"},
		{Label: "go test ./...", Job: "001", Command: "go test ./..."},
	}
}

func TestInterruptedPill(t *testing.T) {
	t.Parallel()
	u := newTestUI()
	u.session = &session.Session{ID: "s1", Todos: []session.Todo{{Content: "a", Status: session.TodoStatusPending}}}
	u.setInterrupted(interruptedFixture())
	u.promptQueue.SetFetched(queuedTexts("later"))
	u.pills, u.pillOpen = pillsOpened, pillInterrupted
	u.updateLayoutAndSize()

	view := ansi.Strip(u.pillsView)
	require.Contains(t, view, "3 Interrupted")
	require.Contains(t, view, "will resume")
	require.Equal(t, u.pillsAreaHeight(), lipgloss.Height(u.pillsView))

	columns := map[int]bool{}
	for _, line := range strings.Split(view, "\n") {
		for _, outcome := range []string{"will resume", "stopped"} {
			if i := strings.Index(line, outcome); i >= 0 {
				columns[ansi.StringWidth(line[:i])] = true
			}
		}
	}
	require.Len(t, columns, 1, "the outcomes line up")

	require.NotContains(t, view, "later", "one list shows at a time")
	for _, line := range strings.Split(view, "\n")[pillHeightWithBorder:] {
		if row := strings.TrimSpace(line); row != "" {
			require.Equal(t, 3, ansi.StringWidth(line[:strings.Index(line, row)]), "the list lines up with the pills: %q", line)
		}
	}

	u.setInterrupted(nil)
	require.NotContains(t, ansi.Strip(u.pillsView), "Interrupted")
}

func TestInterruptedListShortensNamesFirst(t *testing.T) {
	t.Parallel()
	u := newTestUI()
	items := append(interruptedFixture(), message.InterruptedWork{Label: "数据库 " + strings.Repeat("long ", 12), Job: "002"})
	for _, width := range []int{30, 48, 60} {
		view := ansi.Strip(interruptedList(items, false, u.com.Styles, width))
		require.Contains(t, view, "will resume", "width %d", width)
		require.Equal(t, 3, strings.Count(view, "stopped"), "width %d", width)
		for _, line := range strings.Split(view, "\n") {
			require.LessOrEqual(t, lipgloss.Width(line), width)
		}
	}
	require.Contains(t, ansi.Strip(interruptedList(items, true, u.com.Styles, 48)), "stopped (plan mode)")
}

// Nothing resumes for a prompt that was canceled before it was stored, or
// that the server failed to run, so the work must come back.
func TestUnconfirmedRecoveryIsPutBack(t *testing.T) {
	for name, end := range map[string]tea.Msg{
		"canceled": pubsub.Event[notify.RunComplete]{Payload: notify.RunComplete{SessionID: "s1", Cancelled: true}},
		"failed":   pubsub.Event[notify.Notification]{Payload: notify.Notification{SessionID: "s1", Type: notify.TypeAgentError}},
	} {
		t.Run(name, func(t *testing.T) {
			m := newPendingUI(t)
			m.showInterrupted(interruptedFixture())
			m.sendMessage("go on")
			require.Empty(t, m.interrupted)
			created(m, userMessage("u1", "s1", "go on"))
			m.Update(end)
			require.Len(t, m.interrupted, 3)
		})
	}

	m := newPendingUI(t)
	m.showInterrupted(interruptedFixture())
	m.sendMessage("go on")
	stored := userMessage("u1", "s1", "go on")
	stored.Parts = []message.ContentPart{message.TextContent{Text: "go on", Recovery: &message.Recovery{Items: interruptedFixture()}}}
	created(m, stored)
	m.Update(pubsub.Event[notify.RunComplete]{Payload: notify.RunComplete{SessionID: "s1"}})
	require.Empty(t, m.interrupted, "confirmed work stays picked up")
}

// The line shows with the prompt, not once the agent has stored it.
func TestRecoveryShowsWithTheEcho(t *testing.T) {
	m := newPendingUI(t)
	m.showInterrupted(interruptedFixture())

	m.sendMessage("go on")
	require.Equal(t, []string{chat.PendingUserID, chat.PendingRecoveryID, chat.PendingAssistantID}, transcriptIDs(m))
	require.Contains(t, ansi.Strip(m.chat.MessageItem(chat.PendingRecoveryID).Render(100)), "Resumed Betty auth-review")
	require.Empty(t, m.interrupted)

	stored := userMessage("u1", "s1", "go on")
	stored.Parts = []message.ContentPart{message.TextContent{Text: "go on", Recovery: &message.Recovery{Items: interruptedFixture()}}}
	created(m, stored)
	require.Equal(t, []string{"u1", "u1:recovery", chat.PendingAssistantID}, transcriptIDs(m), "the stored line takes over")
}

func TestLateReadKeepsPickedUpWork(t *testing.T) {
	m := newPendingUI(t)
	m.showInterrupted(interruptedFixture())
	late := interruptedMsg{sessionID: "s1", gen: m.recoveryGen, items: interruptedFixture()}

	m.Update(interruptedMsg{sessionID: "s1", gen: m.recoveryGen, err: errors.New("unreachable")})
	require.Len(t, m.interrupted, 3, "a failed read says nothing about the work")

	m.sendMessage("go on")
	m.Update(late)
	require.Empty(t, m.interrupted)
}

func TestReopeningMidSendKeepsWorkPickedUp(t *testing.T) {
	m := newPendingUI(t)
	m.showInterrupted(interruptedFixture())
	m.sendMessage("go on")

	m.loadInterrupted(interruptedFixture())
	require.Empty(t, m.interrupted)
	m.Update(pubsub.Event[notify.RunComplete]{Payload: notify.RunComplete{SessionID: "s1", Cancelled: true}})
	require.Len(t, m.interrupted, 3, "a canceled prompt still gives it back")
}

func TestPromptStoredWithoutRecoveryPutsWorkBackAtOnce(t *testing.T) {
	m := newPendingUI(t)
	m.showInterrupted(interruptedFixture())
	m.sendMessage("go on")
	require.Empty(t, m.interrupted)
	created(m, userMessage("u1", "s1", "go on"))
	require.Len(t, m.interrupted, 3)
	require.Empty(t, m.pending.expected)
}
