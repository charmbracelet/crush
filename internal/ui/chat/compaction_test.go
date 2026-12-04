package chat

import (
	"strings"
	"testing"

	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/stretchr/testify/require"
)

func compactionMessage(finish *message.Finish) *message.Message {
	parts := []message.ContentPart{message.TextContent{Text: "## Summary\n\nCompacted context."}}
	if finish != nil {
		parts = append(parts, *finish)
	}
	return &message.Message{
		ID:               "summary",
		Role:             message.Assistant,
		IsSummaryMessage: true,
		Parts:            parts,
	}
}

func renderCompaction(t *testing.T, msg *message.Message) string {
	t.Helper()
	sty := styles.CharmtonePantera()
	item := NewCompactionMessageItem(&sty, msg).(*CompactionMessageItem)
	return stripStyle(item.Render(80))
}

func TestCompactionCollapsedShowsStatusAndUsage(t *testing.T) {
	t.Parallel()

	out := renderCompaction(t, compactionMessage(&message.Finish{
		Reason:      message.FinishReasonEndTurn,
		TotalTokens: 1234,
	}))
	require.Contains(t, out, "Compaction")
	require.Contains(t, out, "Completed")
	require.Contains(t, out, "1.2K tokens")
	require.NotContains(t, out, "Compacted context", "body stays collapsed by default")
}

func TestCompactionExpandsToSummary(t *testing.T) {
	t.Parallel()

	sty := styles.CharmtonePantera()
	item := NewCompactionMessageItem(&sty, compactionMessage(&message.Finish{
		Reason: message.FinishReasonEndTurn,
	})).(*CompactionMessageItem)

	require.False(t, strings.Contains(stripStyle(item.Render(80)), "Compacted context"))
	require.True(t, item.ToggleExpanded())
	out := stripStyle(item.Render(80))
	require.Contains(t, out, "Compacted context")
	require.Contains(t, out, "▾ Compaction")
}

func TestCompactionStatusLabels(t *testing.T) {
	t.Parallel()

	require.Contains(t, renderCompaction(t, compactionMessage(nil)), "Running")
	require.Contains(t, renderCompaction(t, compactionMessage(&message.Finish{
		Reason: message.FinishReasonError,
	})), "Failed")
	require.Contains(t, renderCompaction(t, compactionMessage(&message.Finish{
		Reason: message.FinishReasonCanceled,
	})), "Cancelled")
}

func TestCompactionExtractRoutesSummary(t *testing.T) {
	t.Parallel()

	sty := styles.CharmtonePantera()
	items := ExtractMessageItems(&sty, compactionMessage(&message.Finish{
		Reason: message.FinishReasonEndTurn,
	}), nil, "")
	require.Len(t, items, 1)
	require.IsType(t, &CompactionMessageItem{}, items[0])
	require.Equal(t, "summary", items[0].ID())
}

func TestShouldShowAssistantInfoSkipsSummary(t *testing.T) {
	t.Parallel()

	require.False(t, ShouldShowAssistantInfo(compactionMessage(&message.Finish{
		Reason: message.FinishReasonEndTurn,
	})))
}
