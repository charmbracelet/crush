package model

import (
	"context"
	"log/slog"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/usage"
)

// usagePollInterval is how often a declared quota report is refreshed. Quota
// does not move faster than a plan's turns do, so the Hyper credits cadence
// is plenty; a running session shows the same figures until the next poll.
const usagePollInterval = 60 * time.Second

// usageUpdatedMsg carries the meters reported by the provider behind the
// coder agent's current model, unfiltered: which of them apply to the model
// in use is decided at draw time, so switching models narrows the display
// without a refetch. The meters belong to the provider they were fetched
// from, so a stale fetch never describes the model in use. A nil or empty
// list hides it.
type usageUpdatedMsg struct {
	provider string
	meters   []usage.Meter
}

// usagePollMsg is sent by the usage poll timer.
type usagePollMsg struct{}

// usageProviderConfig returns the provider behind the coder agent's current
// model selection when it declares where its plan's quota is reported.
func (m *UI) usageProviderConfig() (config.ProviderConfig, bool) {
	cfg := m.com.Config()
	if cfg == nil || cfg.Providers == nil {
		return config.ProviderConfig{}, false
	}
	agent, ok := cfg.Agents[config.AgentCoder]
	if !ok {
		return config.ProviderConfig{}, false
	}
	selected, ok := cfg.Models[agent.Model]
	if !ok {
		return config.ProviderConfig{}, false
	}
	pc, ok := cfg.Providers.Get(selected.Provider)
	if !ok || pc.Disable || pc.Usage == nil {
		return config.ProviderConfig{}, false
	}
	return pc, true
}

// fetchUsage reads the active provider's quota through the workspace, resolving the provider here on the update loop.
func (m *UI) fetchUsage() tea.Cmd {
	pc, ok := m.usageProviderConfig()
	if !ok {
		return nil
	}
	providerID := pc.ID
	return func() tea.Msg {
		meters, err := m.com.Workspace.ProviderUsage(context.Background(), providerID)
		if err != nil {
			// A stale figure beats no figure, and a flaky quota endpoint
			// must never nag the chat.
			slog.Debug("Usage refresh failed", "provider", providerID, "error", err)
			return nil
		}
		return usageUpdatedMsg{provider: providerID, meters: meters}
	}
}

// usageTicker schedules the next quota poll.
func (m *UI) usageTicker() tea.Cmd {
	return tea.Tick(usagePollInterval, func(time.Time) tea.Msg {
		return usagePollMsg{}
	})
}

// usageForCurrentModel returns the fetched meters that the coder agent's
// current model draws from, so the display shows the limits that apply
// rather than every limit the plan reports. Meters belonging to another
// provider — the model switched away from one before its fetch was replaced
// — are nothing to show, and the next poll or selection fetches the right
// ones.
func (m *UI) usageForCurrentModel() []usage.Meter {
	cfg := m.com.Config()
	if cfg == nil || len(m.usageMeters) == 0 {
		return nil
	}
	agent, ok := cfg.Agents[config.AgentCoder]
	if !ok {
		return nil
	}
	selected, ok := cfg.Models[agent.Model]
	if !ok {
		return nil
	}
	pc, hasSpec := cfg.Providers.Get(selected.Provider)
	if !hasSpec || pc.Usage == nil {
		return nil
	}
	if m.usageProvider != selected.Provider {
		return nil
	}
	return usage.ForModel(m.usageMeters, pc.Usage, selected.Model)
}
