package agent

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/lua"
)

// roomToThink is the least output a model that can think gets. Whoever set a
// lower limit, such as for a title, could not know which model answers.
const roomToThink = 4096

// route streams the reply of the model that a plugin's route function picks
// for the call.
func (m luaModel) route(ctx context.Context, provider *lua.Provider, call fantasy.Call) (fantasy.StreamResponse, error) {
	picked, effort, err := provider.Route(ctx, luaRequest(ctx, m.model, call))
	if err != nil {
		return nil, luaError(err)
	}
	routed, err := m.routeTo(ctx, picked, effort)
	if err != nil {
		return nil, &fantasy.ProviderError{Title: "Could not route to " + picked, Message: err.Error()}
	}
	slog.Debug("Plugin routed a request", "from", m.id+"/"+m.model, "to", picked, "effort", effort)

	stream, err := routed.model.Model.Stream(ctx, routed.call(ctx, call))
	if err != nil {
		return nil, routed.mark(err)
	}
	return func(yield func(fantasy.StreamPart) bool) {
		stream(func(part fantasy.StreamPart) bool {
			switch part.Type {
			case fantasy.StreamPartTypeError:
				part.Error = routed.mark(part.Error)
			case fantasy.StreamPartTypeFinish:
				part.ProviderMetadata = m.c.routedMetadata(routed.model, part)
			}
			return yield(part)
		})
	}, nil
}

// luaRoute is where a plugin sent a request.
type luaRoute struct {
	model    Model
	provider config.ProviderConfig // as it was for the request
}

// routeTo resolves "provider/model" to a model that is ready for a request.
func (m luaModel) routeTo(ctx context.Context, picked, effort string) (luaRoute, error) {
	providerID, modelID, _ := strings.Cut(picked, "/")
	sel := config.SelectedModel{Provider: providerID, Model: modelID}
	found, refusal := m.c.availableModel(sel)
	if refusal != "" {
		return luaRoute{}, errors.New(refusal)
	}
	if effort != "" {
		if refusal := applyReasoning(&sel, found, effort); refusal != "" {
			// The model's usual effort serves a router better than an error.
			slog.Debug("Ignoring the effort of a plugin's route", "to", picked, "reason", refusal)
		}
	}
	provider, _ := m.c.cfg.Config().Providers.Get(providerID)
	if err := m.c.refreshTokenIfExpired(ctx, provider); err != nil {
		slog.Error("Failed to refresh OAuth2 token for a routed request. Proceeding with existing token.", "error", err)
	}
	model, err := m.c.selectionModel(sel, m.subAgent)
	if err != nil {
		return luaRoute{}, err
	}
	provider, _ = m.c.cfg.Config().Providers.Get(providerID)
	return luaRoute{model: model, provider: provider}, nil
}

// call returns a call to the router as a call to the model it picked, with
// what a turn on that model would add.
func (r luaRoute) call(ctx context.Context, call fantasy.Call) fantasy.Call {
	options, temperature, topP, topK, frequencyPenalty, presencePenalty := mergeCallOptions(r.model, r.provider)
	if _, thinks := call.ProviderOptions[luaName]; !thinks {
		options = userProviderOptions(r.model, r.provider)
	}
	if len(call.Tools) == 0 {
		// Only a summary would need this, but nothing sets one apart.
		options = withoutAnthropicThinking(options)
	}
	injectOpenrouterSessionID(options, tools.GetSessionFromContext(ctx))
	call.ProviderOptions = options
	call.Temperature = cmp.Or(call.Temperature, temperature)
	call.TopP = cmp.Or(call.TopP, topP)
	call.TopK = callTopK(r.provider, cmp.Or(call.TopK, topK))
	call.FrequencyPenalty = cmp.Or(call.FrequencyPenalty, frequencyPenalty)
	call.PresencePenalty = cmp.Or(call.PresencePenalty, presencePenalty)
	call.MaxOutputTokens = fitMaxTokens(call.MaxOutputTokens, r.model)

	if header := r.model.SessionAffinityHeader; header != "" {
		headers := maps.Clone(call.Headers)
		if session, ok := headers["x-session-id"]; ok {
			headers[header] = session
		}
		call.Headers = headers
	}
	if !r.model.CatwalkCfg.Capabilities.Vision {
		call.Prompt = withoutFiles(call.Prompt)
	}
	if prefix := r.model.SystemPromptPrefix; prefix != "" {
		call.Prompt = slices.Insert(slices.Clone(call.Prompt), 0, fantasy.NewSystemMessage(prefix))
	}
	return call
}

// fitMaxTokens fits an output limit that was set without knowing the model to
// it. Nil and 0 are no limit.
func fitMaxTokens(limit *int64, model Model) *int64 {
	usual := cmp.Or(model.ModelCfg.MaxTokens, model.CatwalkCfg.DefaultMaxTokens)
	if limit == nil || *limit <= 0 {
		if usual <= 0 {
			return nil
		}
		return &usual
	}
	tokens := *limit
	if model.CatwalkCfg.CanReason() && tokens != cacheWarmMaxOutputTokens {
		tokens = max(tokens, roomToThink)
	}
	if usual > 0 {
		tokens = min(tokens, usual)
	}
	return &tokens
}

// withoutFiles replaces attached files with a note, for a model that can't see
// them.
func withoutFiles(prompt fantasy.Prompt) fantasy.Prompt {
	prompt = slices.Clone(prompt)
	for i, msg := range prompt {
		prompt[i].Content = slices.Clone(msg.Content)
		for j, part := range msg.Content {
			if _, ok := fantasy.AsMessagePart[fantasy.FilePart](part); ok {
				prompt[i].Content[j] = fantasy.TextPart{Text: "[Image/media content not supported by this model]"}
			}
		}
	}
	return prompt
}

// routedMetadata returns the metadata of a finished reply with the model that
// gave it and what it cost, since the router has no prices.
func (c *coordinator) routedMetadata(model Model, finish fantasy.StreamPart) fantasy.ProviderMetadata {
	answered := extractPrismModel(finish.ProviderMetadata)
	if answered.ID == "" {
		answered = prismModel{ID: modelDisplayName(model), Name: cmp.Or(model.CatwalkCfg.Name, model.ModelCfg.Model)}
		effort := effectiveReasoningEffort(model)
		for _, level := range model.CatwalkCfg.Reasoning.EffortLevels {
			if level.Value == effort {
				answered.EffortID, answered.EffortName = effort, level.Display
			}
		}
	}
	metadata := fantasy.ProviderMetadata{}
	maps.Copy(metadata, finish.ProviderMetadata)
	metadata[luaName] = luaMetadata{
		cost:     new(c.requestCost(model, finish.Usage, finish.ProviderMetadata)),
		answered: answered,
	}
	return metadata
}

// requestCost is what a request cost: what the provider says, or else what it
// comes to by the model's prices.
func (c *coordinator) requestCost(model Model, usage fantasy.Usage, metadata fantasy.ProviderMetadata) float64 {
	bill := sessionAgent{cfg: c.cfg}
	if model.FlatRate {
		return 0
	}
	if cost := bill.openrouterCost(metadata); cost != nil {
		return *cost
	}
	return usageCost(bill.modelForStepCost(model, metadata).CatwalkCfg.Pricing, usage)
}

// routedError is the cause of an error from a model that a route picked. It
// says which one, so that signing in again and the like is about the model
// that refused rather than the router.
type routedError struct {
	luaRoute
	cause error
}

func (e *routedError) Error() string {
	if e.cause == nil {
		return ""
	}
	return e.cause.Error()
}

func (e *routedError) Unwrap() error { return e.cause }

// mark puts the route into a provider's error.
func (r luaRoute) mark(err error) error {
	failed, ok := errors.AsType[*fantasy.ProviderError](err)
	if _, marked := errors.AsType[*routedError](err); marked || !ok {
		return err
	}
	marked := *failed
	marked.Cause = &routedError{luaRoute: r, cause: failed.Cause}
	return &marked
}

// answeringModel returns the model that an error of a turn on m comes from.
func answeringModel(err error, m Model) Model {
	if routed, ok := errors.AsType[*routedError](err); ok {
		return routed.model
	}
	return m
}

// refreshRouted renews the credentials of the provider that refused a routed
// request, as makeAuthRefreshCallback does for others.
func (c *coordinator) refreshRouted(ctx context.Context, err *fantasy.ProviderError) error {
	routed, ok := errors.AsType[*routedError](err.Cause)
	if !ok || c.makeAuthRefreshCallback(routed.provider) == nil {
		return fmt.Errorf("nothing to refresh: %w", err)
	}
	return c.retryAfterUnauthorized(ctx, routed.provider, routed.provider.OAuthToken)
}
