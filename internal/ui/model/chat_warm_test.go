package model

import (
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/ui/chat"
	"github.com/stretchr/testify/require"
)

// setChatMessages sets c's messages and finishes the warm-up that starts,
// as the running UI does a few frames later, so tests see the settled chat
// with its scrollbar.
func setChatMessages(t testing.TB, c *Chat, msgs ...chat.MessageItem) {
	t.Helper()
	c.SetMessages(msgs...)
	finishChatWarm(t, c)
}

// finishChatWarm runs c's warm-up, if one is under way, to completion.
func finishChatWarm(t testing.TB, c *Chat) {
	t.Helper()
	for c.warmer.warming {
		_, done := c.WarmStep(c.warmer.warmSeq)
		if done {
			break
		}
	}
	require.False(t, c.warmer.warming)
}

// A warm step changes nothing on screen, so the frame after it comes from
// the frame cache instead of drawing the whole screen again.
func TestChatWarmStepReusesFrame(t *testing.T) {
	t.Parallel()

	u := newFrameTestUI(t)
	// Each reading of the clock is a millisecond on, so a step warms a few
	// messages and the warm takes many steps.
	var clock time.Time
	u.chat.warmer.now = func() time.Time {
		clock = clock.Add(time.Millisecond)
		return clock
	}
	u.chat.SetMessages(buildSession(40)...)
	u.updateLayoutAndSize()
	u.View()
	steps := 0
	for u.chat.warmer.warming {
		u.Update(chatWarmMsg{seq: u.chat.warmer.warmSeq})
		if !u.chat.warmer.warming {
			break
		}
		last := &u.renderer.last.Lines[0][0]
		u.View()
		require.Same(t, last, &u.renderer.last.Lines[0][0], "warm step %d drew a new frame", steps)
		steps++
	}
	require.Positive(t, steps, "the warm took a single step")
}
