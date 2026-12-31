package agent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/compaction"
	"github.com/charmbracelet/crush/internal/message"
)

const (
	// suggestionMaxTokens bounds the recent conversation a suggestion is
	// made from. What to emphasize follows from the latest work.
	suggestionMaxTokens = 8_000
	// suggestionTimeout bounds one suggestion, which is of no use once the
	// user has answered the dialog.
	suggestionTimeout = 20 * time.Second
	// suggestionMaxRunes is the longest reply taken as a suggestion. A
	// longer one is the model talking rather than answering.
	suggestionMaxRunes = 120
)

const suggestionSystemPrompt = `A coding session is about to be summarized so it can continue with less context.
You suggest what that summary should emphasize.

<rules>
- Reply with one short instruction, such as: focus on the failing tests
- Name the specific work that is unfinished or matters most for what comes next.
- Use the language the user writes in.
- At most 60 characters, on one line, without quotes or a final period.
- Reply with the instruction only. Do not answer or continue the conversation.
</rules>`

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
	transcript := recentTranscript(msgs, budget)
	if transcript == "" {
		return "", nil
	}

	maxTokens := int64(60)
	if model.CatwalkCfg.CanReason() {
		maxTokens = model.CatwalkCfg.DefaultMaxTokens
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
		ProviderOptions: a.titleProviderOptions(model),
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

// recentTranscript renders the latest messages that fit in budget tokens,
// oldest first.
func recentTranscript(msgs []message.Message, budget int64) string {
	var parts []string
	for _, msg := range slices.Backward(msgs) {
		part := renderForObservation([]message.Message{msg})
		budget -= compaction.Tokens(part)
		if budget < 0 {
			break
		}
		parts = append(parts, part)
	}
	slices.Reverse(parts)
	return strings.Join(parts, "")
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
