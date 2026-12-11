package agent

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	"charm.land/catwalk/v3/pkg/catwalk"
	"charm.land/fantasy"
	"golang.org/x/sync/errgroup"

	"github.com/charmbracelet/crush/internal/config"
)

// resolveModelOverride turns the dispatch tool's model-override params into
// the model selection a subagent should run on. ok is false when no
// override was requested. A non-empty refusal means one was requested but
// cannot be served; it goes back to the model so the call can be retried.
func (c *coordinator) resolveModelOverride(params AgentDispatchParams, parentModel Model) (sel config.SelectedModel, ok bool, refusal string) {
	provider := strings.TrimSpace(params.Provider)
	model := strings.TrimSpace(params.Model)
	reasoning := strings.TrimSpace(params.Reasoning)
	switch {
	case provider == "" && model == "" && reasoning == "":
		return config.SelectedModel{}, false, ""
	case provider != "" && model == "":
		return config.SelectedModel{}, false, "provider is given without model; pass model as well"
	case model == "":
		// Reasoning alone rides the subagent's default selection.
		sub, refusal := c.dispatchDefaultModel(dispatchAllowlist(c.cfg.Config()))
		if refusal != "" {
			return config.SelectedModel{}, false, refusal
		}
		sel = sub.ModelCfg
	default:
		if provider == "" {
			if parentModel.Model == nil {
				return config.SelectedModel{}, false, "the parent agent has no model to take a provider from"
			}
			provider = parentModel.ModelCfg.Provider
		}
		// A fresh selection: everything else is the model's own default.
		sel = config.SelectedModel{Provider: provider, Model: model}
	}
	catwalkModel, refusal := c.availableModel(sel)
	if refusal == "" {
		refusal = applyReasoning(&sel, catwalkModel, reasoning)
	}
	return sel, true, refusal
}

func dispatchAllowlist(cfg *config.Config) []string {
	if cfg.Options == nil {
		return nil
	}
	return cfg.Options.SubagentModels
}

func dispatchModelRefusal(allowed []string, sel config.SelectedModel) string {
	if len(allowed) == 0 {
		return ""
	}
	id := sel.Provider + "/" + sel.Model
	if slices.Contains(allowed, id) {
		return ""
	}
	return fmt.Sprintf("subagent model %q is not allowed; allowed models: %s", id, strings.Join(allowed, ", "))
}

func availableAllowedModel(cfg *config.Config, sel config.SelectedModel) (catwalk.Model, bool) {
	p, ok := cfg.Providers.Get(sel.Provider)
	if ok && !p.Disable && !p.NeedsSignIn() {
		for _, m := range p.UsableModels() {
			if m.ID == sel.Model {
				return m, true
			}
		}
	}
	return catwalk.Model{}, false
}

// availableModel finds a selection's model among what the catalog would list.
func (c *coordinator) availableModel(sel config.SelectedModel) (catwalk.Model, string) {
	cfg := c.cfg.Config()
	allowed := dispatchAllowlist(cfg)
	if refusal := dispatchModelRefusal(allowed, sel); refusal != "" {
		return catwalk.Model{}, refusal
	}
	if len(allowed) != 0 {
		if model, ok := availableAllowedModel(cfg, sel); ok {
			return model, ""
		}
		return catwalk.Model{}, fmt.Sprintf("subagent model %q is not available; allowed models: %s", sel.Provider+"/"+sel.Model, strings.Join(allowed, ", "))
	}
	provider, ok := cfg.Providers.Get(sel.Provider)
	if !ok || provider.Disable {
		ids := make([]string, 0)
		for _, p := range usableProviders(cfg) {
			ids = append(ids, p.ID)
		}
		return catwalk.Model{}, fmt.Sprintf("provider %q is not available; use one of: %s", sel.Provider, strings.Join(ids, ", "))
	}
	models := provider.UsableModels()
	idx := slices.IndexFunc(models, func(m catwalk.Model) bool { return m.ID == sel.Model })
	if idx < 0 {
		return catwalk.Model{}, fmt.Sprintf("model %q is not available from provider %q; use one of: %s", sel.Model, sel.Provider, modelIDList(models))
	}
	return models[idx], ""
}

// reasoningOptions lists the values a model takes for reasoning: its effort
// levels, or on and off for a model that can only toggle thinking.
func reasoningOptions(m catwalk.Model) []string {
	if levels := m.ReasoningEffortLevels(); len(levels) > 0 {
		return levels
	}
	if m.Reasoning.Thinking == catwalk.ThinkingToggleable {
		return []string{"on", "off"}
	}
	return nil
}

// applyReasoning sets the selection's effort level or thinking toggle,
// whichever the model reasons with.
func applyReasoning(sel *config.SelectedModel, m catwalk.Model, reasoning string) string {
	if reasoning == "" {
		return ""
	}
	options := reasoningOptions(m)
	if !slices.Contains(options, reasoning) {
		if len(options) == 0 {
			return fmt.Sprintf("model %q does not support reasoning", m.ID)
		}
		return fmt.Sprintf("model %q takes reasoning %s", m.ID, strings.Join(options, ", "))
	}
	if len(m.ReasoningEffortLevels()) > 0 {
		sel.ReasoningEffort = reasoning
	} else {
		sel.Think = reasoning == "on"
	}
	return ""
}

// catalogModelsPerProvider keeps one huge catalog from crowding out the prompt.
const catalogModelsPerProvider = 25

// usableProviders lists enabled providers by ID, so the catalog text is stable across turns.
func usableProviders(cfg *config.Config) []config.ProviderConfig {
	providers := cfg.EnabledProviders()
	slices.SortFunc(providers, func(a, b config.ProviderConfig) int { return strings.Compare(a.ID, b.ID) })
	return providers
}

func modelIDList(models []catwalk.Model) string {
	listed := models[:min(len(models), catalogModelsPerProvider)]
	ids := make([]string, 0, len(listed))
	for _, m := range listed {
		if options := reasoningOptions(m); len(options) > 0 {
			ids = append(ids, m.ID+" ["+strings.Join(options, "|")+"]")
		} else {
			ids = append(ids, m.ID)
		}
	}
	list := strings.Join(ids, ", ")
	if extra := len(models) - len(listed); extra > 0 {
		list += fmt.Sprintf(", and %d more", extra)
	}
	return list
}

// dispatchModelCatalog is appended to the dispatch tool's description; empty when nothing is usable.
// It cannot name the caller's model: one tool serves every session.
func dispatchModelCatalog(cfg *config.Config) string {
	var b strings.Builder
	allowed := dispatchAllowlist(cfg)
	for _, p := range usableProviders(cfg) {
		models := p.UsableModels()
		if len(allowed) != 0 {
			if p.NeedsSignIn() {
				continue
			}
			var listed []catwalk.Model
			for _, m := range models {
				if slices.Contains(allowed, p.ID+"/"+m.ID) {
					listed = append(listed, m)
				}
			}
			models = listed
		}
		if len(models) > 0 {
			fmt.Fprintf(&b, "\n- `%s`: %s", p.ID, modelIDList(models))
		}
	}
	if b.Len() == 0 {
		return ""
	}
	return "\n\nModels available to `model`, by `provider`:\n" + b.String()
}

// modelDisplayName names a model as provider/model.
func modelDisplayName(m Model) string {
	return m.ModelCfg.Provider + "/" + m.ModelCfg.Model
}

// overrideDispatchAgent resolves the model a dispatch runs on: its override,
// else the allowlist default or parent session's model. A nil agent means the
// shared subagent already runs on it; otherwise the dedicated agent keeps reopens
// on the same model. hasOverride reports an override the call asked for.
func (c *coordinator) overrideDispatchAgent(ctx context.Context, access string, params AgentDispatchParams, parentSessionID string) (agent SessionAgent, sel config.SelectedModel, hasOverride bool, refusal string) {
	cfg := c.cfg.Config()
	allowed := dispatchAllowlist(cfg)
	var parent Model
	if len(allowed) == 0 || (strings.TrimSpace(params.Model) != "" && strings.TrimSpace(params.Provider) == "") {
		var err error
		parent, err = c.SessionModel(ctx, parentSessionID)
		if err != nil {
			return nil, config.SelectedModel{}, false, "the parent session's model is unavailable: " + err.Error()
		}
	}
	sel, hasOverride, refusal = c.resolveModelOverride(params, parent)
	if refusal != "" {
		return nil, sel, hasOverride, refusal
	}
	if !hasOverride {
		if len(allowed) != 0 {
			model, refusal := c.dispatchDefaultModel(allowed)
			if refusal != "" {
				return nil, sel, false, refusal
			}
			sel = model.ModelCfg
		} else {
			if def, ok := cfg.Models[config.SelectedModelTypeLarge]; ok && reflect.DeepEqual(parent.ModelCfg, def) {
				return nil, config.SelectedModel{}, false, ""
			}
			sel = parent.ModelCfg
		}
	}
	agent, refusal = c.overrideTaskAgent(ctx, access, sel)
	return agent, sel, hasOverride, refusal
}

// overrideTaskAgent builds a dedicated task subagent variant running on a
// selection. The model function serves the selection's current build, so a
// model refresh reaches a running subagent on its next turn.
func (c *coordinator) overrideTaskAgent(ctx context.Context, access string, sel config.SelectedModel) (SessionAgent, string) {
	if _, err := c.selectionModel(sel, true); err != nil {
		return nil, "failed to set up the requested model: " + err.Error()
	}
	agentCfg, canWrite := c.taskAgentConfig(access)
	// A group of its own: this build joins no one, and is fully set up
	// before the dispatch registers the subagent.
	var ready errgroup.Group
	agent, err := c.buildTaskAgent(ctx, &ready, agentCfg, canWrite, func() ModelSet {
		large, _ := c.selectionModel(sel, true)
		if len(dispatchAllowlist(c.cfg.Config())) != 0 {
			return ModelSet{Large: large, Small: large}
		}
		return ModelSet{Large: large, Small: c.subAgentModels().Small}
	})
	if err != nil {
		return nil, "failed to start a subagent on the requested model: " + err.Error()
	}
	if err := ready.Wait(); err != nil {
		return nil, "failed to start a subagent on the requested model: " + err.Error()
	}
	return agent, ""
}

// overrideRecord is what a transcript records of an override: only the
// settings the call asked for, with the provider it resolved to.
func overrideRecord(params AgentDispatchParams, sel config.SelectedModel) (model, provider, reasoning string) {
	if strings.TrimSpace(params.Model) != "" {
		model, provider = sel.Model, sel.Provider
	}
	return model, provider, strings.TrimSpace(params.Reasoning)
}

// sendOnNewModel moves an idle subagent to another model and reopens it with
// the message, keeping its session.
func (c *coordinator) sendOnNewModel(ctx context.Context, entry *dispatchedAgent, params AgentSendParams, parentSessionID string) fantasy.ToolResponse {
	if entry.stopping() {
		entry.awaitSettled(10 * time.Second)
	}
	running := fmt.Sprintf("subagent %q is running; stop it with agent_stop before moving it to another model", entry.Label)
	if entry.running() {
		return fantasy.NewTextErrorResponse(running)
	}
	override := AgentDispatchParams{Model: params.Model, Provider: params.Provider, Reasoning: params.Reasoning}
	agent, sel, _, refusal := c.overrideDispatchAgent(ctx, entry.Access, override, parentSessionID)
	if refusal != "" {
		return fantasy.NewTextErrorResponse(refusal)
	}
	if reopened, refusal := c.reopen(entry, params.Message, agent); refusal != "" {
		return fantasy.NewTextErrorResponse(refusal)
	} else if !reopened {
		return fantasy.NewTextErrorResponse(running)
	}
	meta := AgentSendResponseMetadata{Label: entry.Label, Reopened: true, RunModel: modelDisplayName(agent.Model())}
	meta.Model, meta.Provider, meta.Reasoning = overrideRecord(override, sel)
	return fantasy.WithResponseMetadata(fantasy.NewTextResponse(fmt.Sprintf(
		"Moved %q to %s and delivered the message. It will answer in a new report.",
		entry.Label, meta.RunModel,
	)), meta)
}
