package chat

import (
	"fmt"
	"testing"

	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/anim"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

// TestGrepToolMessageItem_PendingShowsQuietRow guards that a running grep
// uses OpenCode's quiet inline row instead of exposing the streaming search
// parameters.
func TestGrepToolMessageItem_PendingShowsQuietRow(t *testing.T) {
	t.Parallel()

	sty := styles.CharmtonePantera()
	ctx := &GrepToolRenderContext{}
	a := anim.New(anim.Settings{ID: "grep-anim", Label: "Working"})
	out := ansi.Strip(ctx.RenderTool(&sty, 120, &ToolRenderOpts{
		ToolCall: message.ToolCall{
			ID:       "grep1",
			Name:     "grep",
			Input:    `{"pattern":"A9041","path":".","include":"*.go","literal":true}`,
			Finished: false,
		},
		Status: ToolStatusRunning,
		Anim:   a,
	}))

	require.Contains(t, out, "Searching content…")
	require.NotContains(t, out, "A9041")
	require.NotContains(t, out, "Invalid parameters")
}

// TestGrepToolMessageItem_PendingPartialInputShowsQuietRow guards that every
// stage of the streaming input renders the quiet row rather than flashing an
// "Invalid parameters" error.
func TestGrepToolMessageItem_PendingPartialInputShowsQuietRow(t *testing.T) {
	t.Parallel()

	sty := styles.CharmtonePantera()
	ctx := &GrepToolRenderContext{}
	streamingPrefixes := []string{"", "{", `{"pattern"`, `{"pattern":`}

	for _, compact := range []bool{false, true} {
		for _, input := range streamingPrefixes {
			a := anim.New(anim.Settings{ID: "grep-anim", Label: "Working"})
			out := ctx.RenderTool(&sty, 120, &ToolRenderOpts{
				ToolCall: message.ToolCall{
					ID:       "grep2",
					Name:     "grep",
					Input:    input,
					Finished: false,
				},
				Status:  ToolStatusRunning,
				Anim:    a,
				Compact: compact,
			})
			require.Equal(t, pendingInlineTool(&sty, "Searching content…", a), out,
				"pending grep with partial input %q must render the quiet row (compact=%v)", input, compact)
		}
	}
}

// TestGrepToolMessageItem_CompletedShowsParameters guards that once the call
// is complete the header still carries the search parameters.
func TestGrepToolMessageItem_CompletedShowsParameters(t *testing.T) {
	t.Parallel()

	sty := styles.CharmtonePantera()
	ctx := &GrepToolRenderContext{}
	out := ansi.Strip(ctx.RenderTool(&sty, 120, &ToolRenderOpts{
		ToolCall: message.ToolCall{
			ID:       "grep3",
			Name:     "grep",
			Input:    `{"pattern":"foo","path":".","include":"*.go","literal":true}`,
			Finished: true,
		},
		Result: &message.ToolResult{
			ToolCallID: "grep3",
			Name:       "grep",
			Content:    "some output",
			Metadata:   fmt.Sprintf(`{"number_of_matches":%d}`, 2),
		},
		Status: ToolStatusSuccess,
	}))

	require.Contains(t, out, "foo")
	require.Contains(t, out, "path=.")
	require.Contains(t, out, "include=*.go")
	require.Contains(t, out, "literal=true")
	require.Contains(t, out, "(2 matches)")
	require.NotContains(t, out, "Invalid parameters")
}

// TestGrepToolMessageItem_InvalidInputStillErrorsWhenFinished guards that the
// quiet row only applies while running: once a call is finished, invalid JSON
// still renders the "Invalid parameters" error.
func TestGrepToolMessageItem_InvalidInputStillErrorsWhenFinished(t *testing.T) {
	t.Parallel()

	sty := styles.CharmtonePantera()
	ctx := &GrepToolRenderContext{}
	out := ansi.Strip(ctx.RenderTool(&sty, 120, &ToolRenderOpts{
		ToolCall: message.ToolCall{
			ID:       "grep4",
			Name:     "grep",
			Input:    `{"pattern":"fo`,
			Finished: true,
		},
		Status: ToolStatusError,
	}))

	require.Contains(t, out, "Invalid parameters")
}
