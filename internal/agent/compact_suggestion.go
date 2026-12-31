package agent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"charm.land/catwalk/v3/pkg/catwalk"
	"charm.land/fantasy"
	"charm.land/fantasy/providers/anthropic"
	"github.com/charmbracelet/crush/internal/compaction"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/session"
)

const (
	// suggestionMaxTokens bounds the conversation a suggestion is made from:
	// half for what the user said, half for the latest messages. More made
	// suggestions slower without making them better.
	suggestionMaxTokens = 4_000
	// suggestionTimeout bounds one suggestion, which is of no use once the
	// user has answered the dialog.
	suggestionTimeout = 20 * time.Second
	// suggestionMaxRunes is the longest reply taken as a suggestion. A
	// longer one is the model talking rather than answering.
	suggestionMaxRunes = 120
)

const suggestionSystemPrompt = `A coding session is about to be summarized so it can continue with less context.
Suggest what the summary should take most care to preserve.

<rules>
- Reply with one phrase of 4 to 9 words that starts with "focus on" or "keep".
- Name one thing, or two that belong together. Do not list everything.
- Pick what the user cares about now: what they asked for last, a decision still open, or a constraint they set. A short reply such as "yes" agrees to what the assistant just proposed.
- Say it in the user's words. Leave out file paths, IDs, commit hashes and tool output.
- It guides a summary. It is not a task, so never say to fix, run, check or write something.
- Use the language the user writes in. No quotes and no final period.
</rules>

<examples>
focus on the retry design and why polling lost
keep the login redirect bug and its failing test
</examples>`

// SuggestCompactInstructions asks the small model what a compaction of the
// session should emphasize. It returns "" when there is nothing to suggest.
// There is no large-model fallback, as the dialog works without a suggestion.
func (a *sessionAgent) SuggestCompactInstructions(ctx context.Context, sessionID string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, suggestionTimeout)
	defer cancel()

	sess, err := a.sessions.Get(ctx, sessionID)
	if err != nil {
		return "", fmt.Errorf("failed to get session: %w", err)
	}
	msgs, err := a.getSessionMessages(ctx, sess)
	if err != nil {
		return "", err
	}
	model := a.modelsFor(sessionID).Small
	if model.Model == nil {
		return "", errors.New("no small model configured")
	}
	budget := int64(suggestionMaxTokens)
	if window := int64(model.CatwalkCfg.ContextWindow); window > 0 {
		budget = min(budget, window/2)
	}
	transcript := suggestionTranscript(msgs, sess.Todos, budget)
	if transcript == "" {
		return "", nil
	}

	// Room to think, as some models do so without the catalog saying it.
	maxTokens := int64(2_000)
	if limit := model.CatwalkCfg.DefaultMaxTokens; limit > 0 {
		maxTokens = min(maxTokens, limit)
	}
	agent := fantasy.NewAgent(
		model.Model,
		fantasy.WithSystemPrompt(suggestionSystemPrompt+"\n /no_think"),
		fantasy.WithMaxOutputTokens(maxTokens),
		fantasy.WithUserAgent(userAgent),
	)
	resp, err := agent.Stream(ctx, fantasy.AgentStreamCall{
		Prompt:          fmt.Sprintf("<conversation>\n%s</conversation>\n\nWhat should the summary emphasize?", transcript),
		Headers:         sessionHeaders(sessionID, model.SessionAffinityHeader),
		ProviderOptions: a.quickProviderOptions(model),
		PrepareStep: func(callCtx context.Context, opts fantasy.PrepareStepFunctionOptions) (_ context.Context, prepared fantasy.PrepareStepResult, err error) {
			prepared.Messages = opts.Messages
			if model.SystemPromptPrefix != "" {
				prepared.Messages = append([]fantasy.Message{fantasy.NewSystemMessage(model.SystemPromptPrefix)}, prepared.Messages...)
			}
			return callCtx, prepared, nil
		},
	})
	if err != nil {
		return "", fmt.Errorf("suggest compact instructions: %w", err)
	}

	// Only the cost is recorded: the token counters size the conversation,
	// which this request is not part of.
	metadata := resp.Response.ProviderMetadata
	cost := a.billUsage(a.modelForStepCost(model, metadata), sessionID, resp.TotalUsage, a.openrouterCost(metadata), false)
	if _, err := a.sessions.AddCost(context.WithoutCancel(ctx), sessionID, cost); err != nil {
		slog.Error("Failed to record the cost of a compact suggestion", "session_id", sessionID, "cost", cost, "error", err)
	}

	if resp.Response.FinishReason == fantasy.FinishReasonLength {
		return "", errors.New("suggest compact instructions: model hit its output limit")
	}
	return cleanSuggestion(resp.Response.Content.Text()), nil
}

// quickProviderOptions are the options for a request whose reply is wanted
// right away: without thinking where it can be turned off, else with as little
// as the model offers.
func (a *sessionAgent) quickProviderOptions(model Model) fantasy.ProviderOptions {
	if a.cfg == nil || !model.CatwalkCfg.CanReason() {
		return a.titleProviderOptions(model)
	}
	providerCfg, ok := a.cfg.Config().Providers.Get(model.ModelCfg.Provider)
	if !ok {
		return a.titleProviderOptions(model)
	}
	model.ModelCfg.Think = false
	if levels := model.CatwalkCfg.ReasoningEffortLevels(); len(levels) > 0 {
		model.ModelCfg.ReasoningEffort = levels[0]
	}
	if servingProvider(providerCfg, model.CatwalkCfg) != anthropic.Name || model.CatwalkCfg.Reasoning.Thinking == catwalk.ThinkingAlways {
		return getProviderOptions(model, providerCfg)
	}
	// Newer Claude models think unless told not to, at any effort.
	opts := userProviderOptions(model, providerCfg)
	claude, ok := opts[anthropic.Name].(*anthropic.ProviderOptions)
	if !ok || claude.Thinking != nil || claude.Effort != nil {
		return opts
	}
	body := map[string]any{"thinking": map[string]any{"type": "disabled"}}
	maps.Copy(body, claude.ExtraBody)
	claude.ExtraBody = body
	return opts
}

// suggestionTranscript renders what the user said, then the latest messages
// and open todos, in budget tokens. It leaves out tool output, which otherwise
// crowds out the user.
func suggestionTranscript(msgs []message.Message, todos []session.Todo, budget int64) string {
	latest := latestLines(msgs, budget/2)
	if latest == "" {
		return ""
	}
	for _, todo := range todos {
		if todo.Status != session.TodoStatusCompleted {
			latest += "open todo: " + clipLine(todo.Content, 100) + "\n"
		}
	}
	said := slices.DeleteFunc(slices.Clone(msgs), func(m message.Message) bool {
		return m.Role != message.User || m.IsSummaryMessage || m.HasSubAgentReport()
	})
	return fmt.Sprintf("<user_messages>\n%s</user_messages>\n<latest>\n%s</latest>\n", latestLines(said, budget/2), latest)
}

// latestLines renders the latest messages that fit in budget tokens, oldest
// first.
func latestLines(msgs []message.Message, budget int64) string {
	var parts []string
	for _, msg := range slices.Backward(msgs) {
		part := suggestionLines(msg)
		budget -= compaction.Tokens(part)
		if budget < 0 {
			break
		}
		parts = append(parts, part)
	}
	slices.Reverse(parts)
	return strings.Join(parts, "")
}

// suggestionLines renders a message as its text and the names of its calls.
func suggestionLines(msg message.Message) string {
	limit := 500
	switch {
	case msg.IsSummaryMessage:
		limit = 2_000
	case msg.Role == message.User:
		limit = 1_200
	}
	var b strings.Builder
	if text := clipLine(msg.Content().Text, limit); text != "" {
		fmt.Fprintf(&b, "%s: %s\n", msg.Role, text)
	}
	for _, call := range msg.ToolCalls() {
		fmt.Fprintf(&b, "tool: %s %s\n", call.Name, clipLine(call.Input, 100))
	}
	return b.String()
}

// clipLine puts text on one line of at most limit runes.
func clipLine(text string, limit int) string {
	runes := []rune(strings.Join(strings.Fields(text), " "))
	if len(runes) > limit {
		return string(runes[:limit]) + "…"
	}
	return string(runes)
}

// cleanSuggestion reduces a reply to the one-line instruction it holds, or ""
// when it is too long to be one.
func cleanSuggestion(reply string) string {
	reply = thinkTagRegex.ReplaceAllString(reply, "")
	reply = orphanThinkTagRegex.ReplaceAllString(reply, "")
	reply = strings.Join(strings.Fields(reply), " ")
	reply = strings.TrimSpace(strings.Trim(reply, "\"'`"))
	reply = strings.TrimSuffix(reply, ".")
	if utf8.RuneCountInString(reply) > suggestionMaxRunes {
		return ""
	}
	return reply
}
