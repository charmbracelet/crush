package model

import (
	"strings"
	"testing"

	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

func TestQueueDockShowsCountAndFirstPrompt(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	u.session = &session.Session{ID: "s1"}
	u.promptQueue.SetFetched([]string{"first\nsecond", "third"})
	u.updateLayoutAndSize()
	u.renderPills()

	got := ansi.Strip(u.pillsView)
	require.Contains(t, got, "2 queued")
	require.Contains(t, got, "first second")
	require.NotContains(t, got, "third")
	require.NotContains(t, got, "▶")
}

func TestQueueDockTruncatesFirstPrompt(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	u.session = &session.Session{ID: "s1"}
	u.promptQueue.SetFetched([]string{strings.Repeat("long prompt ", 20)})
	u.updateLayoutAndSize()
	u.renderPills()

	got := ansi.Strip(u.pillsView)
	require.Contains(t, got, "1 queued")
	require.Contains(t, got, "…")
	for _, line := range strings.Split(got, "\n") {
		require.LessOrEqual(t, ansi.StringWidth(line), u.width)
	}
}

func TestCancelQueuedPromptsRestoresComposer(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	ws := &testWorkspace{}
	u.com.Workspace = ws
	u.session = &session.Session{ID: "s1"}
	u.promptQueue.SetFetched([]string{"one", "two"})
	u.updateLayoutAndSize()

	u.cancelQueuedPrompts()

	require.Equal(t, "s1", ws.clearedQueue)
	require.Empty(t, u.promptQueue.Items())
	require.Equal(t, "one\ntwo", u.textarea.Value())
}
