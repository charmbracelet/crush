package model

import (
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/stretchr/testify/require"
)

// newScrollPartialTestUI builds a scrollable chat that has an active session
// and a fully-populated sidebar, which the partial-redraw path requires.
func newScrollPartialTestUI(t *testing.T) *UI {
	t.Helper()
	u := newFrameTestUI(t)
	u.com.Workspace = &testWorkspace{cfg: goldenConfig()}
	u.session = &session.Session{ID: "scroll-partial"}
	u.agentReady = true
	u.agentModel = goldenAgentModel()
	u.gitBranch = "main"
	u.updateLayoutAndSize()
	return u
}

// TestScrollPartialDraw_MatchesFullDraw drives a scroll burst through the
// partial-redraw path and compares each frame against a forced full redraw of
// the same state. This is the differential guard for reusing the chrome cells
// instead of clearing and redrawing the whole screen.
func TestScrollPartialDraw_MatchesFullDraw(t *testing.T) {
	t.Parallel()

	u := newScrollPartialTestUI(t)
	u.chat.ScrollToTop()
	u.View()

	for i := range 20 {
		u.beginFrameUpdate()
		u.markScrollOnly()
		u.chat.ScrollBy(1)
		partial := u.View()
		require.True(t, u.frameScrollOnly, "step %d: expected a scroll-only frame", i)
		require.True(t, u.canvasSynced, "step %d: canvas should be in sync after a draw", i)
		require.True(t, u.canScrollPartialDraw(u.canvas), "step %d: expected the partial path to be eligible", i)

		// Force a full redraw of the same state and compare.
		u.invalidateFrames()
		u.beginFrameUpdate()
		full := u.View()
		require.Equal(t, full.Content, partial.Content, "step %d: partial frame differs from full redraw", i)
	}
}

// TestScrollPartialDraw_AfterFrameCacheHit asserts that a frame served from
// the frame cache (which skips drawing and leaves the canvas behind) forces
// the next scroll-only frame to repaint fully rather than reusing stale
// chrome cells.
func TestScrollPartialDraw_AfterFrameCacheHit(t *testing.T) {
	t.Parallel()

	u := newScrollPartialTestUI(t)
	u.chat.ScrollToTop()
	u.View()

	drawAt := func(lines int) tea.View {
		u.beginFrameUpdate()
		u.markScrollOnly()
		u.chat.ScrollBy(lines)
		return u.View()
	}

	drawAt(1)  // position B, drawn
	drawAt(2)  // position C, drawn
	drawAt(-2) // position B again, served from the frame cache
	require.False(t, u.canvasSynced, "a frame-cache hit must mark the canvas unsynced")
	require.False(t, u.canScrollPartialDraw(u.canvas), "partial draw must be disabled after a cache hit")

	// Move to a new position; this frame must repaint fully.
	next := drawAt(3)
	u.invalidateFrames()
	u.beginFrameUpdate()
	full := u.View()
	require.Equal(t, full.Content, next.Content)
}
