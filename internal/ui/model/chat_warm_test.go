package model

import (
	"testing"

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
