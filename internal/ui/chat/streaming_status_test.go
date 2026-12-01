package chat

import (
	"testing"

	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/stretchr/testify/require"
)

func TestComputeStatusSeparatesStreamingFromRunning(t *testing.T) {
	t.Parallel()

	sty := styles.CharmtonePantera()

	streaming := newBaseToolMessageItem(&sty, message.ToolCall{
		ID:       "call-1",
		Name:     "bash",
		Input:    `{"command":`,
		Finished: false,
	}, nil, &DefaultToolRenderContext{}, false)
	require.Equal(t, ToolStatusStreaming, streaming.computeStatus())

	running := newBaseToolMessageItem(&sty, message.ToolCall{
		ID:       "call-2",
		Name:     "bash",
		Input:    `{"command":"ls"}`,
		Finished: true,
	}, nil, &DefaultToolRenderContext{}, false)
	require.Equal(t, ToolStatusRunning, running.computeStatus())
}
