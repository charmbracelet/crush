package agent

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/redact"
)

// AskModel answers a plugin's crush.llm: one reply of a model, outside of any
// conversation. The session it was asked for pays.
func (c *coordinator) AskModel(ctx context.Context, request lua.LLM) (string, error) {
	sessionID := cmp.Or(request.Session, tools.GetSessionFromContext(ctx), c.cfg.Plugins().SessionOf(ctx))
	if n := len(request.Messages); n == 0 || strings.TrimSpace(request.Messages[n-1].Text) == "" {
		return "", ErrEmptyPrompt
	}
	model, err := c.modelToAsk(sessionID, request.Model)
	if err != nil {
		return "", err
	}
	provider, _ := c.cfg.Config().Providers.Get(model.ModelCfg.Provider)
	if err := c.refreshTokenIfExpired(ctx, provider); err != nil {
		slog.Error("Failed to refresh OAuth2 token for a plugin's request. Proceeding with existing token.", "error", err)
	}

	options, temperature, topP, topK, frequencyPenalty, presencePenalty := mergeCallOptions(model, provider)
	injectOpenrouterSessionID(options, sessionID)
	var messages []fantasy.Message
	if model.SystemPromptPrefix != "" {
		messages = append(messages, fantasy.NewSystemMessage(model.SystemPromptPrefix))
	}
	// Plugins pass on what commands print and what is in files.
	ctx = redact.WithEnabled(ctx, c.cfg.Config().Options.SecretsRedacted())
	if request.System != "" {
		messages = append(messages, fantasy.NewSystemMessage(redact.Hide(ctx, request.System)))
	}
	for _, msg := range request.Messages {
		messages = append(messages, fantasy.Message{
			Role:    fantasy.MessageRole(msg.Role),
			Content: []fantasy.MessagePart{fantasy.TextPart{Text: redact.Hide(ctx, msg.Text)}},
		})
	}

	ctx, cancel := context.WithCancelCause(context.WithValue(ctx, tools.SessionIDContextKey, sessionID))
	defer cancel(nil)
	handedOut := false
	agent := fantasy.NewAgent(model.latest(), fantasy.WithUserAgent(userAgent))
	result, err := agent.Stream(ctx, fantasy.AgentStreamCall{
		Messages:         messages,
		Headers:          sessionHeaders(sessionID, model.SessionAffinityHeader),
		ProviderOptions:  options,
		MaxOutputTokens:  fitMaxTokens(&request.MaxTokens, model),
		Temperature:      cmp.Or(request.Temperature, temperature),
		TopP:             topP,
		TopK:             callTopK(provider, topK),
		FrequencyPenalty: frequencyPenalty,
		PresencePenalty:  presencePenalty,
		OnAuthRefresh:    c.makeAuthRefreshCallback(provider),
		ModelProvider:    model.latest,
		OnTextDelta: func(_, chunk string) error {
			if request.OnText == nil {
				return nil
			}
			handedOut = true
			return request.OnText(chunk)
		},
		OnRetry: func(failed *fantasy.ProviderError, _ time.Duration) {
			// A new attempt starts over, but the plugin has the text of
			// this one.
			if handedOut && failed != nil {
				cancel(failed)
			} else if handedOut {
				cancel(errors.New("the connection to the model broke off"))
			}
		},
	})
	if err != nil {
		if cause := context.Cause(ctx); cause != nil {
			err = cause
		}
		title, detail := failureText(lastAttempt(err), answeringModel(err, model))
		return "", fmt.Errorf("%s: %s", title, detail)
	}

	var text strings.Builder
	var cost float64
	for _, step := range result.Steps {
		cost += c.requestCost(model, step.Usage, step.ProviderMetadata)
		for _, content := range step.Content {
			if part, ok := fantasy.AsContentType[fantasy.TextContent](content); ok {
				text.WriteString(part.Text)
			}
		}
	}
	if sessionID != "" && cost > 0 {
		if _, err := c.sessions.AddCost(context.WithoutCancel(ctx), sessionID, cost); err != nil {
			slog.Error("Failed to record the cost of a plugin's request", "session_id", sessionID, "cost", cost, "error", err)
		}
	}
	reply := strings.TrimSpace(text.String())
	switch {
	case reply != "":
		return reply, nil
	case result.Response.FinishReason == fantasy.FinishReasonLength:
		return "", errors.New("the model used up max_tokens before it wrote any text; allow it more")
	}
	return "", errors.New("the model replied without any text")
}

// modelToAsk returns the model a plugin named "small", "large" or
// "provider/model". The first two are those of the session.
func (c *coordinator) modelToAsk(sessionID, name string) (Model, error) {
	slot := config.SelectedModelType(name)
	if slot != config.SelectedModelTypeSmall && slot != config.SelectedModelTypeLarge {
		provider, model, _ := strings.Cut(name, "/")
		sel := config.SelectedModel{Provider: provider, Model: model}
		if _, refusal := c.availableModel(sel); refusal != "" {
			return Model{}, errors.New(refusal)
		}
		return c.selectionModel(sel, true)
	}
	model := c.pinnedModels(sessionID, true).Small
	if slot == config.SelectedModelTypeLarge {
		model = c.pinnedModels(sessionID, true).Large
	}
	if model.Model == nil {
		return Model{}, fmt.Errorf("there is no %s model; choose one first", name)
	}
	return model, nil
}
