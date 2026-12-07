package model

import (
	"fmt"
	"image"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

// newTrayUI returns a chat UI whose tray shows a to-do in progress and two
// queued prompts.
func newTrayUI(t *testing.T) *UI {
	t.Helper()
	u := newFrameTestUI(t)
	u.com.Workspace = &testWorkspace{cfg: &config.Config{Options: &config.Options{}}}
	u.session = &session.Session{ID: "s1", Todos: []session.Todo{
		{Content: "Read the code", Status: session.TodoStatusCompleted},
		{Content: "Build the dock", Status: session.TodoStatusInProgress},
		{Content: "Take screenshots", Status: session.TodoStatusPending},
	}}
	u.promptQueue.SetFetched([]string{"first", "second"})
	u.updateLayoutAndSize()
	return u
}

// The queue's summary row is the tray's last row, closest to the editor,
// whatever is open above it.
func TestQueueSummaryIsAlwaysTheLastRow(t *testing.T) {
	t.Parallel()
	incompleteTodos := []session.Todo{{Content: "a", Status: session.TodoStatusPending}}

	cases := []struct {
		name           string
		expanded       bool
		focusedSection pillSection
		todos          []session.Todo
		queue          int
	}{
		{"collapsed only queue", false, pillSectionTodos, nil, 2},
		{"collapsed queue+todos", false, pillSectionTodos, incompleteTodos, 2},
		{"expanded queue focused", true, pillSectionQueue, nil, 2},
		{"expanded stale todos focus only queue", true, pillSectionTodos, nil, 2},
		{"expanded todos focused queue+todos", true, pillSectionTodos, incompleteTodos, 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			u := newTestUI()
			u.session = &session.Session{ID: "s1", Todos: tc.todos}
			u.promptQueue.SetFetched(make([]string, tc.queue))
			u.pillsExpanded = tc.expanded
			u.focusedPillSection = tc.focusedSection
			u.updateLayoutAndSize()
			u.renderPills()

			lines := strings.Split(ansi.Strip(u.pillsView), "\n")
			require.Len(t, lines, u.layout.pills.Dy())
			require.Contains(t, lines[len(lines)-1], fmt.Sprintf("%d queued", tc.queue))
			require.Equal(t, u.layout.pills.Max.Y-1, u.pillRows[pillSectionQueue].Min.Y)
		})
	}
}

// TestEffectiveFocusedSectionFallsThrough verifies that a stale focused section
// (pointing at a section with no content) resolves to the section that still
// has content, so the expanded list stays populated.
func TestEffectiveFocusedSectionFallsThrough(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		stored   pillSection
		todos    []session.Todo
		queue    int
		expected pillSection
	}{
		{"todos focus but only queue", pillSectionTodos, nil, 2, pillSectionQueue},
		{"queue focus but only todos", pillSectionQueue, []session.Todo{{Content: "a", Status: session.TodoStatusPending}}, 0, pillSectionTodos},
		{"todos focus with todos", pillSectionTodos, []session.Todo{{Content: "a", Status: session.TodoStatusPending}}, 2, pillSectionTodos},
		{"queue focus with queue", pillSectionQueue, nil, 2, pillSectionQueue},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			u := newTestUI()
			u.session = &session.Session{ID: "s1", Todos: tc.todos}
			u.promptQueue.SetFetched(make([]string, tc.queue))
			u.focusedPillSection = tc.stored
			if got := u.effectiveFocusedSection(); got != tc.expected {
				t.Fatalf("effectiveFocusedSection() = %d, want %d", got, tc.expected)
			}
		})
	}
}

// A summary row opens its list above it, so the row stays under the
// pointer and the next click there closes the list again. Opening one list
// closes the other.
func TestClickingASummaryRowOpensItsList(t *testing.T) {
	t.Parallel()
	u := newTrayUI(t)
	queue := findPainted(t, u.View().Content, "2 queued")

	u.Update(tea.MouseClickMsg{X: queue.X, Y: queue.Y, Button: tea.MouseLeft})
	require.True(t, u.pillsExpanded)
	require.Equal(t, pillSectionQueue, u.effectiveFocusedSection())
	frame := u.View().Content
	require.Equal(t, queue.Y, findPainted(t, frame, "2 queued").Y, "the row stays put")
	require.Contains(t, ansi.Strip(frame), "1 first")
	require.Equal(t, uiFocusMain, u.focus, "clicking the tray keeps the focus")

	todo := findPainted(t, frame, "To-Do")
	u.Update(tea.MouseClickMsg{X: todo.X, Y: todo.Y, Button: tea.MouseLeft})
	require.True(t, u.pillsExpanded)
	require.Equal(t, pillSectionTodos, u.effectiveFocusedSection())

	// Anywhere along the row works; a cell off the first click's dodges
	// the double-click guard.
	u.View()
	todo = findPainted(t, u.View().Content, "To-Do")
	u.Update(tea.MouseClickMsg{X: todo.X + 1, Y: todo.Y, Button: tea.MouseLeft})
	require.False(t, u.pillsExpanded)
}

// The pointer lights up the summary row under it. Hovering asks for a
// redraw only when the row under it changes, and never scrolls the chat,
// which only follows a pointer that drags.
func TestHoveringASummaryRowLightsIt(t *testing.T) {
	t.Parallel()
	u := newTrayUI(t)
	u.chat.ScrollToTop()
	offset := u.chat.RenderState()
	unlit := u.pillsView
	queue := findPainted(t, u.View().Content, "2 queued")

	u.Update(tea.MouseMotionMsg{X: queue.X, Y: queue.Y})
	require.Equal(t, pillHover{section: pillSectionQueue, ok: true}, u.pillHover)
	require.NotEqual(t, unlit, u.pillsView, "the row lights up")
	u.View()

	hits := u.frames.hits
	u.Update(tea.MouseMotionMsg{X: queue.X + 1, Y: queue.Y})
	u.View()
	require.Equal(t, hits+1, u.frames.hits, "the same row stays lit without a redraw")

	u.Update(tea.MouseMotionMsg{X: 2, Y: 2})
	require.Equal(t, pillHover{}, u.pillHover)
	require.Equal(t, unlit, u.pillsView)
	require.Equal(t, offset, u.chat.RenderState(), "hovering does not scroll the chat")
}

// Hovering needs motion reports without a button held, which the UI asks
// for only while the tray shows and no dialog takes the pointer.
func TestTrayAsksForMotionReports(t *testing.T) {
	t.Parallel()
	u := newTrayUI(t)
	u.mouseEnabled = true
	require.Equal(t, tea.MouseModeAllMotion, u.View().MouseMode)

	u.dialog.OpenDialog(dialog.NewPermissions(u.com, permission.PermissionRequest{ToolName: "custom"}))
	require.Equal(t, tea.MouseModeCellMotion, u.View().MouseMode)
	u.dialog.CloseFrontDialog()

	u.session.Todos = nil
	u.promptQueue.Reset()
	u.updateLayoutAndSize()
	require.Equal(t, tea.MouseModeCellMotion, u.View().MouseMode)
	require.Equal(t, image.Rectangle{}, u.pillRows[pillSectionQueue], "no row is left to click")
}
