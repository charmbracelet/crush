package chat

import (
	"testing"

	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

// renderCancelledBash renders a finished bash call with the given result as
// plain text.
func renderCancelledBash(t *testing.T, result message.ToolResult, canceled bool) string {
	t.Helper()
	sty := styles.CharmtonePantera()
	result.ToolCallID = "c1"
	item := NewToolMessageItem(&sty, "m1",
		message.ToolCall{ID: "c1", Name: "bash", Input: `{"command":"ls"}`, Finished: true},
		&result, canceled, "/tmp",
	)
	return ansi.Strip(item.Render(120))
}

// An error result on a cancelled turn is the interruption, not a tool failure;
// "context canceled" is what sessions saved before the agent relabelled it hold.
func TestCancelledTurnRendersToolErrorAsCancelled(t *testing.T) {
	t.Parallel()

	for _, content := range []string{"tool call was interrupted and did not produce a result", "context canceled"} {
		out := renderCancelledBash(t, message.ToolResult{Content: content, IsError: true}, true)
		require.Contains(t, out, "Canceled")
		require.NotContains(t, out, content)
	}
}

func TestToolWarningOutcomeUsesShortText(t *testing.T) {
	t.Parallel()

	interrupted := "tool call was interrupted and did not produce a result, you may retry this call if the result is still needed"
	tests := []struct {
		name    string
		content string
		outcome message.ToolResultOutcome
		want    string
	}{
		{"typed denied", "User denied permission\nmodel-only detail", message.ToolResultOutcomeDenied, "Permission denied."},
		{"typed cancelled", "Error: user cancelled assistant tool calling\nmodel-only detail", message.ToolResultOutcomeCancelled, "Cancelled."},
		{"typed interrupted", interrupted, message.ToolResultOutcomeInterrupted, "Tool call interrupted."},
		{"legacy denied", "User denied permission", "", "Permission denied."},
		{"legacy cancelled", "Error: user cancelled assistant tool calling", "", "Cancelled."},
		{"legacy interrupted", interrupted, "", "Tool call interrupted."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			result := message.ToolResult{Content: tt.content, Outcome: tt.outcome, IsError: true}
			sty := styles.CharmtonePantera()
			outputs := []string{
				renderCancelledBash(t, result, false),
				ansi.Strip(toolErrorContent(&sty, &result, 120)),
				ansi.Strip(toolErrorBlock(&sty, &result, 120, true)),
			}
			for _, out := range outputs {
				require.Contains(t, out, "WARN")
				require.NotContains(t, out, "ERROR")
				require.Contains(t, out, tt.want)
				require.NotContains(t, out, tt.content)
			}
		})
	}
}

// A tool that finished before the turn was cancelled keeps its output.
func TestCancelledTurnKeepsSuccessfulToolOutput(t *testing.T) {
	t.Parallel()

	out := renderCancelledBash(t, message.ToolResult{Content: "main.go"}, true)
	require.Contains(t, out, "main.go")
	require.NotContains(t, out, "Canceled")
}

// Without a cancellation, a genuine tool error still reads as an error.
func TestToolErrorStillRendersAsError(t *testing.T) {
	t.Parallel()

	out := renderCancelledBash(t, message.ToolResult{Content: "no such file", IsError: true}, false)
	require.Contains(t, out, "ERROR")
	require.NotContains(t, out, "WARN")
	require.Contains(t, out, "no such file")
}
