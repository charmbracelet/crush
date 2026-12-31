package agent

import (
	"errors"
	"strings"
	"testing"

	"charm.land/catwalk/v3/pkg/catwalk"
	"charm.land/fantasy"
	"charm.land/fantasy/providers/anthropic"
	"charm.land/fantasy/providers/openaicompat"
	"github.com/charmbracelet/crush/internal/compaction"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/stretchr/testify/require"
)

// TestSuggestCompactInstructions verifies the small model is asked about the
// latest work, and that asking leaves the session's messages and context
// counters alone.
func TestSuggestCompactInstructions(t *testing.T) {
	t.Parallel()
	env := testEnv(t)
	large := &recordingModel{text: "unused"}
	small := &recordingModel{text: "<think>hm</think>\n\"focus on the login tests.\"\n"}
	sa := testSessionAgent(env, large, small, "test prompt").(*sessionAgent)
	sess, err := env.sessions.Create(t.Context(), "test")
	require.NoError(t, err)

	got, err := sa.SuggestCompactInstructions(t.Context(), sess.ID)
	require.NoError(t, err)
	require.Empty(t, got)
	require.Empty(t, small.calls, "an empty session costs no request")

	seedSizedTurns(t, env, sess.ID, 40, 400)
	before, err := env.sessions.Get(t.Context(), sess.ID)
	require.NoError(t, err)

	got, err = sa.SuggestCompactInstructions(t.Context(), sess.ID)
	require.NoError(t, err)
	require.Equal(t, "focus on the login tests", got)
	require.Empty(t, large.calls)
	require.Len(t, small.calls, 1)
	require.Equal(t, int64(2_000), small.maxOutput[0], "a model that thinks unannounced still has room to answer")
	require.Contains(t, small.calls[0], "assistant turn 39 ")
	require.NotContains(t, small.calls[0], "user turn 0 ", "old turns are over the budget")

	after, err := env.sessions.Get(t.Context(), sess.ID)
	require.NoError(t, err)
	require.Equal(t, before.PromptTokens, after.PromptTokens)
	require.Equal(t, before.CompletionTokens, after.CompletionTokens)
	require.Equal(t, before.MessageCount, after.MessageCount)
	require.Empty(t, after.SummaryMessageID)

	small.fail = errors.New("offline")
	_, err = sa.SuggestCompactInstructions(t.Context(), sess.ID)
	require.ErrorContains(t, err, "offline")
	require.Empty(t, large.calls, "a failed suggestion does not fall back to the large model")
}

// TestSuggestionTranscript verifies the user's messages survive a long run of
// tool calls, and that tool output is left out.
func TestSuggestionTranscript(t *testing.T) {
	t.Parallel()
	text := func(role message.MessageRole, s string) message.Message {
		return message.Message{Role: role, Parts: []message.ContentPart{message.TextContent{Text: s}}}
	}
	msgs := []message.Message{text(message.User, "keep the old API"), text(message.Assistant, "will do")}
	for range 300 {
		msgs = append(msgs,
			message.Message{Role: message.Assistant, Parts: []message.ContentPart{message.ToolCall{ID: "c", Name: "view", Input: `{"file_path":"main.go"}`}}},
			message.Message{Role: message.Tool, Parts: []message.ContentPart{message.ToolResult{ToolCallID: "c", Content: "OUTPUT"}}},
		)
	}
	msgs = append(msgs, text(message.Assistant, "first"), text(message.Assistant, "second"))
	todos := []session.Todo{{Content: "ship it", Status: session.TodoStatusPending}, {Content: "old", Status: session.TodoStatusCompleted}}

	got := suggestionTranscript(msgs, todos, 1_000)
	require.Contains(t, got, "<user_messages>\nuser: keep the old API\n</user_messages>")
	require.Contains(t, got, "assistant: first\nassistant: second\nopen todo: ship it\n")
	require.Contains(t, got, "tool: view")
	require.NotContains(t, got, "OUTPUT")
	require.NotContains(t, got, "will do", "old replies are over the budget")
	require.NotContains(t, got, "old\n")
	require.LessOrEqual(t, compaction.Tokens(got), int64(1_100))
	require.Empty(t, suggestionTranscript(nil, todos, 1_000))
}

// TestQuickProviderOptions verifies a quick request turns thinking off where
// the provider can, asks for the least of it elsewhere, and leaves what the
// user configured alone.
func TestQuickProviderOptions(t *testing.T) {
	t.Parallel()
	reasoning := catwalk.Reasoning{Thinking: catwalk.ThinkingToggleable, EffortLevels: catwalk.NewEffortLevels("low", "high"), DefaultEffortLevel: "high"}
	options := func(typ catwalk.Type, r catwalk.Reasoning, user map[string]any) fantasy.ProviderOptions {
		providers := csync.NewMap[string, config.ProviderConfig]()
		providers.Set("p", config.ProviderConfig{ID: "p", Type: typ})
		sa := &sessionAgent{cfg: config.NewTestStore(&config.Config{Options: &config.Options{}, Providers: providers})}
		return sa.quickProviderOptions(Model{
			CatwalkCfg: catwalk.Model{ID: "m", Reasoning: r},
			ModelCfg:   config.SelectedModel{Provider: "p", ReasoningEffort: "high", Think: true, ProviderOptions: user},
		})
	}

	claude := options(catwalk.TypeMessages, reasoning, nil)[anthropic.Name].(*anthropic.ProviderOptions)
	require.Equal(t, map[string]any{"type": "disabled"}, claude.ExtraBody["thinking"])
	require.Nil(t, claude.Effort)

	claude = options(catwalk.TypeMessages, reasoning, map[string]any{"effort": "high"})[anthropic.Name].(*anthropic.ProviderOptions)
	require.Equal(t, anthropic.EffortHigh, *claude.Effort)
	require.NotContains(t, claude.ExtraBody, "thinking")

	always := reasoning
	always.Thinking = catwalk.ThinkingAlways
	claude = options(catwalk.TypeMessages, always, nil)[anthropic.Name].(*anthropic.ProviderOptions)
	require.Equal(t, anthropic.EffortLow, *claude.Effort)
	require.NotContains(t, claude.ExtraBody, "thinking")

	compat := options(catwalk.TypeCompletions, reasoning, nil)[openaicompat.Name].(*openaicompat.ProviderOptions)
	require.EqualValues(t, "low", *compat.ReasoningEffort)
}

func TestCleanSuggestionDropsRambling(t *testing.T) {
	t.Parallel()
	require.Empty(t, cleanSuggestion(strings.Repeat("word ", 100)))
	require.Equal(t, "keep the API design", cleanSuggestion("`keep the\nAPI design`"))
}

// TestFullCheckpointCountsItsContext verifies a compaction that summarizes the
// whole session reports the checkpoint as context in use. Previously the
// readout showed an empty context until the next reply.
func TestFullCheckpointCountsItsContext(t *testing.T) {
	t.Parallel()
	env := testEnv(t)
	sa := testSessionAgent(env, &recordingModel{text: "the checkpoint"}, nil, "test prompt").(*sessionAgent)
	sess, err := env.sessions.Create(t.Context(), "test")
	require.NoError(t, err)
	seedSizedTurns(t, env, sess.ID, 2, 50)

	require.NoError(t, sa.Summarize(t.Context(), sess.ID, sa.Model(), "", fantasy.ProviderOptions{}, nil))

	updated, err := env.sessions.Get(t.Context(), sess.ID)
	require.NoError(t, err)
	require.NotEmpty(t, updated.SummaryMessageID)
	require.Empty(t, updated.SummaryCutMessageID, "nothing is kept verbatim in this case")
	require.Positive(t, updated.PromptTokens)
}
