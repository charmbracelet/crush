package model

import (
	"context"

	"charm.land/catwalk/v3/pkg/catwalk"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/workspace"
)

// currentModel returns the model the current session runs on from the
// memoized probe, else the configured coder model. It never probes the
// workspace.
func (m *UI) currentModel() (workspace.AgentModel, bool) {
	if sel := m.selectedLargeModel(); sel != nil && sel.ModelCfg.Model != "" {
		return *sel, true
	}
	cfg := m.com.Config()
	if cfg == nil {
		return workspace.AgentModel{}, false
	}
	agentCfg, ok := cfg.Agents[config.AgentCoder]
	if !ok {
		return workspace.AgentModel{}, false
	}
	sel, ok := cfg.Models[agentCfg.Model]
	if !ok {
		return workspace.AgentModel{}, false
	}
	model := workspace.AgentModel{ModelCfg: sel}
	if c := cfg.GetModelByType(agentCfg.Model); c != nil {
		model.CatwalkCfg = *c
	}
	return model, true
}

// currentCatwalkModel returns the catalog entry of the current model, or
// nil when unknown.
func (m *UI) currentCatwalkModel() *catwalk.Model {
	if model, ok := m.currentModel(); ok && model.CatwalkCfg.ID != "" {
		return &model.CatwalkCfg
	}
	return nil
}

// saveModelPick applies a pick to the session it was made in, then makes it
// the default for new sessions. Pinning first means an unbuildable model
// changes nothing.
func saveModelPick(ws workspace.Workspace, sessionID string, modelType config.SelectedModelType, sel config.SelectedModel) error {
	if sessionID != "" && modelType == config.SelectedModelTypeLarge {
		if err := ws.SetSessionModel(context.TODO(), sessionID, sel); err != nil {
			return err
		}
	}
	return ws.UpdatePreferredModel(config.ScopeGlobal, modelType, sel)
}

func (m *UI) currentModelSupportsImages() bool {
	model := m.currentCatwalkModel()
	return model != nil && model.Capabilities.Vision
}

func (m *UI) currentModelSupportsAudio() bool {
	model := m.currentCatwalkModel()
	return model != nil && model.Capabilities.Audio
}

// currentModelMaxAttachments returns the maximum number of attachments the
// current model accepts in a single request. Zero means the provider does
// not enforce a hard limit.
func (m *UI) currentModelMaxAttachments() int {
	if model := m.currentCatwalkModel(); model != nil {
		return model.MaxAttachments
	}
	return 0
}

// currentContextWindow returns the context window of the current model, or
// zero when unknown.
func (m *UI) currentContextWindow() int64 {
	if model := m.currentCatwalkModel(); model != nil {
		return model.ContextWindow
	}
	return 0
}
