package chat

import (
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

func usageMessage(reason message.FinishReason) *message.Message {
	return &message.Message{
		ID:        "usage",
		Role:      message.Assistant,
		Provider:  "test",
		Model:     "model-id",
		ModelName: "Model Name",
		Parts: []message.ContentPart{message.Finish{
			Reason:       reason,
			Time:         10,
			Agent:        "coder",
			DurationMs:   1000,
			InputTokens:  100,
			CachedTokens: 50,
			OutputTokens: 25,
			TotalTokens:  175,
		}},
	}
}

func newUsageInfo(t *testing.T, msg *message.Message, width int, steps ...message.Finish) (*AssistantInfoItem, string) {
	t.Helper()
	sty := styles.CharmtonePantera()
	cfg := &config.Config{Providers: csync.NewMap[string, config.ProviderConfig]()}
	item := NewAssistantInfoItem(&sty, msg, cfg, time.Unix(7, 0), steps...).(*AssistantInfoItem)
	return item, stripStyle(item.renderContent(width))
}

func TestAssistantUsageSummaryCollapsed(t *testing.T) {
	t.Parallel()

	_, out := newUsageInfo(t, usageMessage(message.FinishReasonEndTurn), 80)
	require.Contains(t, out, "Tokens: 1 step")
	require.Contains(t, out, "latest: 100 new")
	require.Contains(t, out, "50 cached")
	require.Contains(t, out, "175 total")
	require.NotContains(t, out, "Step ", "table stays collapsed")
}

func TestAssistantUsageTableExpands(t *testing.T) {
	t.Parallel()

	item, _ := newUsageInfo(t, usageMessage(message.FinishReasonEndTurn), 80)
	require.True(t, item.ToggleExpanded())

	out := stripStyle(item.renderContent(80))
	require.Contains(t, out, "Step")
	require.Contains(t, out, "New")
	require.Contains(t, out, "Cached")
	require.Contains(t, out, "Total")
	require.Contains(t, out, "done")

	require.False(t, item.ToggleExpanded())
	require.NotContains(t, stripStyle(item.renderContent(80)), "Step ")
}

func TestAssistantUsageTableAggregatesSteps(t *testing.T) {
	t.Parallel()

	prev := message.Finish{
		Reason:       message.FinishReasonToolUse,
		InputTokens:  1000,
		CachedTokens: 2048,
		OutputTokens: 100,
		TotalTokens:  3148,
	}
	cur := *usageMessage(message.FinishReasonEndTurn).FinishPart()
	item, collapsed := newUsageInfo(t, usageMessage(message.FinishReasonEndTurn), 80, prev, cur)
	require.Contains(t, collapsed, "Tokens: 2 steps")
	require.Contains(t, collapsed, "latest: 100 new")
	require.Contains(t, collapsed, "3.3K total")

	item.ToggleExpanded()
	out := stripStyle(item.renderContent(80))
	require.Contains(t, out, "tools")
	require.Contains(t, out, "done")
	require.Contains(t, out, "2.0K", "prior step's cached tokens are shown")
}

func TestAssistantUsageWarnsOnCacheBust(t *testing.T) {
	t.Parallel()

	prev := message.Finish{
		Reason:       message.FinishReasonToolUse,
		InputTokens:  1000,
		CachedTokens: 4096,
		OutputTokens: 100,
		TotalTokens:  5196,
	}
	cur := *usageMessage(message.FinishReasonEndTurn).FinishPart()
	_, out := newUsageInfo(t, usageMessage(message.FinishReasonEndTurn), 80, prev, cur)
	require.Contains(t, out, "cache bust?")
}

func TestAssistantUsageSuppressedForIntermediateTurn(t *testing.T) {
	t.Parallel()

	msg := usageMessage(message.FinishReasonToolUse)
	msg.PrismModelName = "routed"
	_, out := newUsageInfo(t, msg, 80)
	require.NotContains(t, out, "Tokens:")
	require.Contains(t, out, "routed")
}

func TestAssistantUsageFallsBackToOwnFinish(t *testing.T) {
	t.Parallel()

	item, out := newUsageInfo(t, usageMessage(message.FinishReasonEndTurn), 80)
	require.Contains(t, out, "Tokens: 1 step")
	require.True(t, item.ToggleExpanded())
	require.Contains(t, stripStyle(item.renderContent(80)), "175")
}

func TestAssistantUsageMouseClickRequiresUsage(t *testing.T) {
	t.Parallel()

	item, _ := newUsageInfo(t, usageMessage(message.FinishReasonEndTurn), 80)
	require.True(t, item.HandleMouseClick(ansi.MouseLeft, 0, 0))

	none, _ := newUsageInfo(t, usageMessage(message.FinishReasonToolUse), 80)
	require.False(t, none.HandleMouseClick(ansi.MouseLeft, 0, 0))
}
