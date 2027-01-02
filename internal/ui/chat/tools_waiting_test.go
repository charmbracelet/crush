package chat

import (
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

// A call waiting for permission is drawn in the attention colour, dot and
// status line. The calls around it keep theirs.
func TestWaitingPermissionIsDrawnInAttentionColor(t *testing.T) {
	t.Parallel()

	sty := styles.CharmtonePantera()
	tc := message.ToolCall{
		ID:          "toolu_1",
		Name:        "bash",
		Input:       `{"command":"make"}`,
		Finished:    true,
		StartedAtMs: time.Now().UnixMilli(),
	}
	item := newBaseToolMessageItem(&sty, tc, nil, &BashToolRenderContext{}, false)
	item.SetStatus(ToolStatusAwaitingPermission)
	raw := item.RawRender(120)
	require.Contains(t, ansi.Strip(raw), "Requesting permission...")
	require.Contains(t, raw, sty.Tool.IconWaiting.Render(), "the dot")
	require.Contains(t, raw, sty.Tool.StateWaiting.Render("Requesting permission..."), "the status line")
	require.NotContains(t, raw, sty.Tool.IconPending.Render())

	item.SetStatus(ToolStatusRunning)
	raw = item.RawRender(120)
	require.Contains(t, raw, sty.Tool.IconPending.Render(), "a running call keeps its dot")
	require.NotContains(t, raw, sty.Tool.IconWaiting.Render())
	require.NotContains(t, ansi.Strip(raw), "Requesting permission")
}
