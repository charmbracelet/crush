package chat

import (
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

func TestThinkingSummary(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		input  string
		want   string
		wantOK bool
	}{
		{"leading bold line", "**Plan the change**\n\nbody", "Plan the change", true},
		{"only bold line", "  **Just a summary**  ", "Just a summary", true},
		{"with surrounding paragraphs", "\n\n**Investigate**\n\nmore", "Investigate", true},
		{"crlf paragraph break", "**Fast**\r\n\r\nbody", "Fast", true},
		{"no emphasis", "plain reasoning", "", false},
		{"bold without close", "**unclosed\n\nbody", "", false},
		{"bold followed by text", "**not closed** and more", "", false},
		{"empty bold", "****\n\nbody", "", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, ok := thinkingSummary(tt.input)
			require.Equal(t, tt.wantOK, ok)
			require.Equal(t, tt.want, got)
		})
	}
}

func TestThinkingCollapsedByDefaultHidesBody(t *testing.T) {
	t.Parallel()

	sty := styles.CharmtonePantera()
	msg := thinkingMessage("collapsed-default", "secret reasoning text", "")
	item := NewAssistantMessageItem(&sty, msg, WithHideThinking(true)).(*AssistantMessageItem)

	plain := ansi.Strip(item.RawRender(80))
	require.Contains(t, plain, "Thinking")
	require.Contains(t, plain, "+ Thinking")
	require.NotContains(t, plain, "secret reasoning text")
	require.NotContains(t, plain, "┃")
	require.Equal(t, 1, lipgloss.Height(item.thinkingSec.out),
		"collapsed reasoning must render only the one-line header")

	require.True(t, item.ToggleExpanded())
	expanded := ansi.Strip(item.RawRender(80))
	require.Contains(t, expanded, "- Thinking")
	require.Contains(t, expanded, "secret reasoning text")
	require.Contains(t, expanded, "┃", "expanded reasoning must show the left rule")
}

func TestThinkingDoneHeaderShowsSummaryAndDuration(t *testing.T) {
	t.Parallel()

	sty := styles.CharmtonePantera()
	msg := thinkingMessage("collapsed-done", "**Investigate files**\n\nlong body", "answer")
	item := NewAssistantMessageItem(&sty, msg, WithHideThinking(true)).(*AssistantMessageItem)

	plain := ansi.Strip(item.RawRender(80))
	require.Contains(t, plain, "Thought: Investigate files · 5s")
	require.NotContains(t, plain, "long body")

	item.ToggleExpanded()
	expanded := ansi.Strip(item.RawRender(80))
	require.Contains(t, expanded, "long body")
}

func TestThinkingHiddenSkipsTailWindow(t *testing.T) {
	t.Parallel()

	sty := styles.CharmtonePantera()
	msg := thinkingMessageWithLines("collapsed-long", maxExpandedThinkingTailLines+10)
	item := NewAssistantMessageItem(&sty, msg, WithHideThinking(true)).(*AssistantMessageItem)

	require.True(t, item.ToggleExpanded())
	require.Equal(t, thinkingFullExpanded, item.thinkingViewMode,
		"hidden reasoning expands straight to the full body")
}

func TestThinkingHiddenRendersBodyWhenExpanded(t *testing.T) {
	t.Parallel()

	sty := styles.CharmtonePantera()
	msg := thinkingMessageWithLines("collapsed-body", 50)
	item := NewAssistantMessageItem(&sty, msg, WithHideThinking(true)).(*AssistantMessageItem)

	collapsed := ansi.Strip(item.RawRender(80))
	require.NotContains(t, collapsed, "ln1 ")
	require.NotContains(t, collapsed, "ln50 ")

	item.ToggleExpanded()
	expanded := ansi.Strip(item.RawRender(80))
	require.Contains(t, expanded, "ln1 ")
	require.Contains(t, expanded, "ln50 ")
	require.NotContains(t, expanded, "lines hidden")
}
