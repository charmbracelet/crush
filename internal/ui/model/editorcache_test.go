package model

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// TestEditorDrawCacheScrollOnly verifies that the composer's decoded render
// is built on the first scroll-only frame, reused for the rest of the scroll
// burst, and dropped as soon as a non-scroll frame may have changed it.
func TestEditorDrawCacheScrollOnly(t *testing.T) {
	t.Parallel()
	u := newFrameTestUI(t)

	u.beginFrameUpdate()
	u.View()
	require.Nil(t, u.editorDrawCache, "non-scroll frame should not keep a cache")

	// Scroll up so the position actually leaves the pinned bottom; scrolling
	// down there is clamped and would leave the frame key unchanged.
	u.beginFrameUpdate()
	u.markScrollOnly()
	u.chat.ScrollBy(-1)
	u.View()
	require.NotNil(t, u.editorDrawCache, "first scroll-only frame should build the cache")
	first := u.editorDrawCache

	u.beginFrameUpdate()
	u.markScrollOnly()
	u.chat.ScrollBy(-1)
	u.View()
	require.Same(t, first, u.editorDrawCache, "scroll-only frames should reuse the cache")

	u.beginFrameUpdate()
	u.View()
	require.Nil(t, u.editorDrawCache, "non-scroll frame should drop the cache")
}

// TestCanvasReusedAcrossFrames verifies the screen buffer is reused between
// same-size frames and reallocated only when the terminal size changes.
func TestCanvasReusedAcrossFrames(t *testing.T) {
	t.Parallel()
	u := newFrameTestUI(t)

	u.beginFrameUpdate()
	u.View()
	require.True(t, u.canvasValid)
	first := u.canvas.RenderBuffer

	u.beginFrameUpdate()
	u.View()
	require.Same(t, first, u.canvas.RenderBuffer, "same-size frames should reuse the canvas")

	u.width, u.height = 100, 30
	u.updateLayoutAndSize()
	u.beginFrameUpdate()
	u.View()
	require.NotSame(t, first, u.canvas.RenderBuffer, "resized frames should allocate a new canvas")
}
