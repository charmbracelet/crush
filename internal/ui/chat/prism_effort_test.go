package chat

import (
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/stretchr/testify/require"
)

// TestAssistantInfoPrismEffort ensures the Prism-routed model shows the
// reasoning effort display name in parens when the router reported one,
// and stays bare when it did not.
func TestAssistantInfoPrismEffort(t *testing.T) {
	sty := styles.CharmtonePantera()
	cfg := &config.Config{Providers: csync.NewMap[string, config.ProviderConfig]()}

	build := func(effortName string) *message.Message {
		return &message.Message{
			ID:                   "info",
			Role:                 message.Assistant,
			Provider:             "hyper",
			Model:                "prism",
			PrismModelName:       "GLM 5.3",
			PrismModelEffortID:   "high",
			PrismModelEffortName: effortName,
			Parts: []message.ContentPart{
				message.Finish{Reason: message.FinishReasonEndTurn, Time: testFinishTime},
			},
		}
	}

	withEffort := NewAssistantInfoItem(&sty, build("High"), cfg, time.Unix(0, 0))
	require.Contains(t, withEffort.Render(80), "GLM 5.3 (High)")

	withoutEffort := NewAssistantInfoItem(&sty, build(""), cfg, time.Unix(0, 0))
	out := withoutEffort.Render(80)
	require.Contains(t, out, "GLM 5.3")
	require.NotContains(t, out, "GLM 5.3 (", "no parens without an effort name")
}
