package dialog

import (
	"image"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

func newChatLogsForTest(entries ...ChatLogEntry) *ChatLogs {
	s := styles.CharmtonePantera()
	return NewChatLogs(&common.Common{Styles: &s}, entries)
}

func drawChatLogs(d *ChatLogs) string {
	scr := uv.NewScreenBuffer(80, 24)
	d.Draw(scr, image.Rect(0, 0, 80, 24))
	return ansi.Strip(scr.Render())
}

func TestChatLogsListsAndSelects(t *testing.T) {
	t.Parallel()

	d := newChatLogsForTest(
		ChatLogEntry{Label: "Main", Current: true},
		ChatLogEntry{SessionID: "m1$$d1", Label: "audit"},
	)

	view := drawChatLogs(d)
	require.Contains(t, view, "Chat Logs")
	require.Contains(t, view, "Main")
	require.Contains(t, view, "main chat · current")
	require.Contains(t, view, "audit")
	require.Contains(t, view, "subagent log")

	main, ok := d.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter}).(ActionSelectChatLog)
	require.True(t, ok)
	require.Equal(t, "", main.SessionID)

	d.HandleMsg(tea.KeyPressMsg{Code: tea.KeyDown})
	sub, ok := d.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter}).(ActionSelectChatLog)
	require.True(t, ok)
	require.Equal(t, "m1$$d1", sub.SessionID)
}

func TestChatLogsEmpty(t *testing.T) {
	t.Parallel()

	d := newChatLogsForTest()
	require.Contains(t, drawChatLogs(d), "No chat logs.")
	require.Nil(t, d.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter}))
}
