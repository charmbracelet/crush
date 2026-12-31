package agent

import (
	"errors"
	"strings"
	"testing"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/compaction"
	"github.com/charmbracelet/crush/internal/message"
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

func TestRecentTranscriptKeepsOrder(t *testing.T) {
	t.Parallel()
	var msgs []message.Message
	for _, text := range []string{"first", "second", "third"} {
		msgs = append(msgs, message.Message{ID: text, Role: message.User, Parts: []message.ContentPart{message.TextContent{Text: text}}})
	}
	last := renderForObservation(msgs[1:])
	require.Equal(t, last, recentTranscript(msgs, compaction.Tokens(last)+1))
	require.Empty(t, recentTranscript(msgs, 0))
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
