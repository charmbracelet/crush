package chat

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/stretchr/testify/require"
)

func footerMessage(reason message.FinishReason) *message.Message {
	return &message.Message{
		ID:        "info",
		Role:      message.Assistant,
		Provider:  "test",
		Model:     "model-id",
		ModelName: "Model Name",
		Parts: []message.ContentPart{message.Finish{
			Reason:       reason,
			Time:         10,
			Agent:        "coder",
			DurationMs:   2000,
			OutputTokens: 100,
		}},
	}
}

func renderFooter(t *testing.T, msg *message.Message, width int) string {
	t.Helper()
	sty := styles.CharmtonePantera()
	cfg := &config.Config{Providers: csync.NewMap[string, config.ProviderConfig]()}
	item := NewAssistantInfoItem(&sty, msg, cfg, time.Unix(7, 0)).(*AssistantInfoItem)
	return stripStyle(item.renderContent(width))
}

func TestAssistantFooterShowsAgentModelDurationAndRate(t *testing.T) {
	t.Parallel()

	out := renderFooter(t, footerMessage(message.FinishReasonEndTurn), 80)
	require.Contains(t, out, "coder")
	require.Contains(t, out, "Model Name")
	require.Contains(t, out, "in 3s")
	require.Contains(t, out, "50 tok/s")
	require.NotContains(t, out, "interrupted")
}

func TestAssistantFooterWidthGating(t *testing.T) {
	t.Parallel()

	msg := footerMessage(message.FinishReasonEndTurn)

	medium := renderFooter(t, msg, 30)
	require.Contains(t, medium, "Model Name", "model survives at 28+ columns")
	require.NotContains(t, medium, "in 3s", "duration is dropped below 36 columns")

	narrow := renderFooter(t, msg, 20)
	require.NotContains(t, narrow, "Model Name", "model is dropped below 28 columns")
	require.Contains(t, narrow, "coder", "agent stays")
}

func TestAssistantFooterMarksInterrupted(t *testing.T) {
	t.Parallel()

	out := renderFooter(t, footerMessage(message.FinishReasonCanceled), 80)
	require.Contains(t, out, "interrupted")
	require.NotContains(t, strings.ToLower(out), "canceled")
}
