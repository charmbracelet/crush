package model

import (
	"fmt"
	"image"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/attachments"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

func TestQueueItemRendersSubagentReport(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	report := message.SubAgentReport{
		Label:  "nancy-roadrunner-recheck",
		Output: "Verification complete.\n\nFinal verdict below.",
	}
	got := ansi.Strip(queueList(queuedTexts(report.PromptText()), u.com.Styles, 80))

	require.Equal(t, "Nancy roadrunner-recheck finished", strings.TrimSpace(strings.TrimLeft(got, "•▶ ")))
}

func TestQueueItemKeepsMultilinePromptOnOneRow(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	got := ansi.Strip(queueList(queuedTexts("first\nsecond", "third"), u.com.Styles, 80))
	require.True(t, strings.HasPrefix(got, "  • first second"), "rows are indented: %q", got)
	require.Equal(t, 2, strings.Count(got, "\n")+1)
	require.Contains(t, got, "first second")
}

func TestExpandedPillsLeaveRoomForAttachments(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	u.attachments = attachments.New(attachments.NewRenderer(u.com.Styles.Attachments), attachments.Keymap{})
	u.session = &session.Session{ID: "s1"}
	u.promptQueue.SetFetched(queuedTexts("queued"))
	u.pills = pillsOpened

	u.updateLayoutAndSize()
	without := u.layout.pills.Dy()
	u.changeAttachments(func() bool {
		return u.attachments.Update(message.Attachment{FileName: "paste_1.txt", MimeType: "text/plain", Content: []byte("x")})
	})
	require.Equal(t, without+1, u.layout.pills.Dy(), "adding an attachment relays out")
	require.Equal(t, u.pillsAreaHeight(), strings.Count(u.pillsView, "\n")+1)

	u.pills = pillsClosed
	require.Equal(t, pillHeightWithBorder, u.pillsAreaHeight(), "a closed list needs no gap")
}

// A skill sent by itself has no text, and used to queue as an empty row.
func TestQueuedSkillShowsItsName(t *testing.T) {
	t.Parallel()
	label := message.NewQueuedPrompt("", []message.Attachment{{FileName: "thermo-nuclear-code-review"}})
	require.Contains(t, ansi.Strip(queueList([]message.QueuedPrompt{label}, newTestUI().com.Styles, 80)), "thermo-nuclear-code-review")
	require.Equal(t, "hi", message.NewQueuedPrompt("hi", []message.Attachment{{FileName: "a.png"}}).Label())
}

func TestOpenListsLeaveRoomForTheChat(t *testing.T) {
	t.Parallel()
	u := newTestUI()
	u.width, u.height = 140, 40
	u.session = &session.Session{ID: "s1"}
	for i := range 15 {
		status := session.TodoStatusPending
		if i < 8 {
			status = session.TodoStatusCompleted
		} else if i == 8 {
			status = session.TodoStatusInProgress
		}
		u.session.Todos = append(u.session.Todos, session.Todo{Content: fmt.Sprintf("task %d.", i), Status: status})
	}
	u.setInterrupted(interruptedFixture())
	u.promptQueue.SetFetched(slices.Repeat(queuedTexts("later"), 10))
	u.updateLayoutAndSize()

	view := ansi.Strip(u.pillsView)
	require.LessOrEqual(t, u.pillsAreaHeight(), pillHeightWithBorder+10)
	require.Equal(t, u.pillsAreaHeight(), lipgloss.Height(u.pillsView))
	require.Greater(t, u.layout.main.Dy(), 10)
	require.Contains(t, view, "task 8.", "finished items are hidden first")
	require.NotContains(t, view, "task 0.")
	require.Regexp(t, `\+ \d+ more`, view)
}

func TestNarrowPillsAreNotCut(t *testing.T) {
	t.Parallel()
	u := newTestUI()
	u.session = &session.Session{ID: "s1", Todos: []session.Todo{{Content: "a", Status: session.TodoStatusPending}}}
	u.setInterrupted(interruptedFixture())
	u.promptQueue.SetFetched(queuedTexts("later"))
	for _, width := range []int{33, 40, 50, 60, 80} {
		u.layout.pills.Max.X = u.layout.pills.Min.X + width
		u.renderPills()
		top, _, _ := strings.Cut(ansi.Strip(u.pillsView), "\n")
		require.Equal(t, 3, strings.Count(top, "╮"), "width %d:\n%s", width, u.pillsView)
	}
}

func TestCtrlTStepsThroughTheLists(t *testing.T) {
	t.Parallel()
	u := newTestUI()
	u.session = &session.Session{ID: "s1", Todos: []session.Todo{{Content: "write it.", Status: session.TodoStatusPending}}}
	u.promptQueue.SetFetched(queuedTexts("and then."))
	u.pills = pillsClosed
	view := func() string { return ansi.Strip(u.pillsView) }

	u.cyclePills()
	require.Contains(t, view(), "write it.")
	require.NotContains(t, view(), "and then.")
	require.Contains(t, view(), "ctrl+t queued")
	u.cyclePills()
	require.Contains(t, view(), "and then.")
	require.NotContains(t, view(), "write it.")
	require.Contains(t, view(), "ctrl+t close")

	// The open list ran out, so the other takes its place.
	u.promptQueue.Reset()
	u.updateLayoutAndSize()
	require.Contains(t, view(), "write it.")
	u.promptQueue.SetFetched(queuedTexts("and then."))
	u.updateLayoutAndSize()
	u.cyclePills()
	require.Equal(t, pillsClosed, u.pills)
	require.Contains(t, view(), "ctrl+t open")
}

func TestClickingAPillOpensItsList(t *testing.T) {
	t.Parallel()
	u := newTestUI()
	u.session = &session.Session{ID: "s1", Todos: []session.Todo{{Content: "write it.", Status: session.TodoStatusPending}}}
	u.promptQueue.SetFetched(queuedTexts("and then."))
	u.pills = pillsClosed
	u.updateLayoutAndSize()
	click := func(pill string) bool {
		row := strings.Split(ansi.Strip(u.pillsView), "\n")[1]
		x := ansi.StringWidth(row[:strings.Index(row, pill)])
		return u.clickPill(u.layout.pills.Min.Add(image.Pt(x, 1)))
	}
	require.True(t, click("Queued"))
	require.Contains(t, ansi.Strip(u.pillsView), "and then.")
	require.True(t, click("To-Do"))
	require.Contains(t, ansi.Strip(u.pillsView), "write it.")
	require.True(t, click("To-Do"))
	require.Equal(t, pillsClosed, u.pills)
	require.True(t, click("ctrl+t"))
	require.Contains(t, ansi.Strip(u.pillsView), "write it.")
	require.False(t, u.clickPill(u.layout.pills.Max.Sub(image.Pt(1, 1))), "empty space is not a pill")
}

func pillsClickUI(t *testing.T, width, height int) *UI {
	t.Helper()
	u := newTestUI()
	u.width, u.height = width, height
	u.session = &session.Session{ID: "s1", Todos: []session.Todo{{Content: "write it.", Status: session.TodoStatusInProgress}}}
	u.pills = pillsClosed
	u.updateLayoutAndSize()
	return u
}

func leftClick(p image.Point) tea.MouseClickMsg {
	return tea.MouseClickMsg{X: p.X, Y: p.Y, Button: tea.MouseLeft}
}

// Closing the list moves the pills away from under the pointer.
func TestDoubleClickOnAPillStaysOnIt(t *testing.T) {
	u := pillsClickUI(t, 140, 45)
	u.setPills(pillsOpened, pillTodos)
	u.focus = uiFocusEditor
	p := u.pillHits[0].area.Min.Add(image.Pt(2, 1))
	u.Update(leftClick(p))
	require.Equal(t, pillsClosed, u.pills)
	u.Update(leftClick(p))
	require.Equal(t, uiFocusEditor, u.focus)
}

func TestPillClicksStayInsideThePills(t *testing.T) {
	t.Parallel()
	for height := 6; height <= 24; height++ {
		u := pillsClickUI(t, 80, height)
		u.setPills(pillsOpened, pillTodos)
		for y := range height {
			for x := range 30 {
				if p := image.Pt(x, y); !p.In(u.layout.pills) {
					require.False(t, u.clickPill(p), "height %d, %v", height, p)
				}
			}
		}
	}
}

func TestSessionDetailsCoverThePills(t *testing.T) {
	t.Parallel()
	u := pillsClickUI(t, 80, 24)
	p := u.pillHits[0].area.Min.Add(image.Pt(2, 1))
	u.isCompact, u.detailsOpen = true, true
	u.layout.sessionDetails = image.Rect(0, 2, 80, 21)
	require.False(t, u.clickPill(p))
	u.detailsOpen = false
	require.True(t, u.clickPill(p))
}

func TestMultilineTodosTakeOneRow(t *testing.T) {
	t.Parallel()
	u := newTestUI()
	u.width, u.height = 100, 24
	u.session = &session.Session{ID: "s1"}
	u.probedSession, u.probedSessionBusy = "s1", true
	for i, status := range []session.TodoStatus{"completed", "completed", "completed", "completed", "in_progress", "pending", "pending", "pending", "pending"} {
		u.session.Todos = append(u.session.Todos, session.Todo{Content: fmt.Sprintf("task %d.\nmore\nlines", i), Status: status})
	}
	for _, state := range []pillsState{pillsClosed, pillsOpened} {
		u.setPills(state, pillTodos)
		require.Equal(t, u.pillsAreaHeight(), lipgloss.Height(u.pillsView))
		require.Contains(t, ansi.Strip(u.pillsView), "task 4.")
	}
}

func TestCtrlTKeepsTheListsDuringACompaction(t *testing.T) {
	t.Parallel()
	u := pillsClickUI(t, 100, 45)
	u.setPills(pillsOpened, pillTodos)
	u.summarizingNote, u.summarizingNoteSession = "Compacting", "s1"
	require.True(t, u.compactionVisible())
	u.cyclePills()
	require.Equal(t, pillsOpened, u.pills)
}

func TestClickingTheHintStepsThroughTheLists(t *testing.T) {
	t.Parallel()
	u := pillsClickUI(t, 100, 30)
	u.promptQueue.SetFetched(queuedTexts("later"))
	u.updateLayoutAndSize()
	for _, want := range []struct {
		state pillsState
		open  pillKind
	}{{pillsOpened, pillTodos}, {pillsOpened, pillQueue}, {pillsClosed, pillQueue}} {
		require.False(t, u.pillHint.Empty())
		require.True(t, u.clickPill(u.pillHint.Min))
		require.Equal(t, want.state, u.pills)
		require.Equal(t, want.open, u.pillOpen)
	}
}

func TestQueueItemShowsWhatIsAttached(t *testing.T) {
	t.Parallel()
	sty := newTestUI().com.Styles
	files := []message.QueuedAttachment{{Name: "paste_1.txt", MimeType: "text/plain"}, {Name: "shot.png", MimeType: "image/png"}}
	row := func(item message.QueuedPrompt, width int) string { return ansi.Strip(queueItem(item, sty, width)) }

	require.Equal(t, "≡ paste_1.txt ■ shot.png", row(message.QueuedPrompt{Attachments: files}, 60))
	require.Equal(t, "why does this fail? ≡ paste_1.txt", row(message.QueuedPrompt{Text: "why does this fail?", Attachments: files[:1]}, 60))
	require.Equal(t, "▲ jq", row(message.QueuedPrompt{Attachments: []message.QueuedAttachment{{Name: "jq", MimeType: "text/markdown"}}}, 60))

	long := message.QueuedPrompt{Text: strings.Repeat("word ", 40), Attachments: files[:1]}
	require.Contains(t, row(long, 60), "… ≡ paste_1.txt", "long text does not hide the file")
	for _, item := range []message.QueuedPrompt{long, {Text: "数据库 " + long.Text, Attachments: files}, {Attachments: files}} {
		for width := range 61 {
			require.LessOrEqual(t, ansi.StringWidth(row(item, width)), width)
		}
	}
}
