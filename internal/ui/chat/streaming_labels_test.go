package chat

import (
	"testing"

	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

func TestStreamingLabels(t *testing.T) {
	t.Parallel()

	sty := styles.CharmtonePantera()
	opts := func(name string) *ToolRenderOpts {
		return &ToolRenderOpts{
			ToolCall: message.ToolCall{ID: "tc", Name: name, Finished: false},
			Status:   ToolStatusStreaming,
		}
	}

	tests := []struct {
		name string
		r    ToolRenderer
		want string
	}{
		{"shell", &ShellToolRenderContext{}, "Writing command…"},
		{"agent", &AgentToolRenderContext{agent: &AgentToolMessageItem{}}, "Delegating…"},
		{"agentic_fetch", &AgenticFetchToolRenderContext{fetch: &AgenticFetchToolMessageItem{}}, "Fetching from the web…"},
		{"skill", &GenericToolRenderContext{}, "Loading skill…"},
		{explorationWebFetchToolName, &GenericToolRenderContext{}, "Fetching from the web…"},
		{explorationFetchToolName, &GenericToolRenderContext{}, "Fetching from the web…"},
		{explorationWebSearchToolName, &GenericToolRenderContext{}, "Searching web…"},
		{"read", &ReadToolRenderContext{}, "Reading file…"},
		{"write", &WriteToolRenderContext{}, "Preparing write…"},
		{"edit", &EditToolRenderContext{}, "Preparing edit…"},
		{"glob", &GlobToolRenderContext{}, "Finding files…"},
		{"grep", &GrepToolRenderContext{}, "Searching content…"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			out := ansi.Strip(tt.r.RenderTool(&sty, 120, opts(tt.name)))
			require.Contains(t, out, tt.want)
		})
	}
}
