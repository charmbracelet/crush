package agent

import (
	"maps"
	"testing"

	"charm.land/fantasy"
	"charm.land/fantasy/providers/anthropic"
	"charm.land/fantasy/providers/openai"
	"charm.land/fantasy/providers/openaicompat"
	"github.com/stretchr/testify/require"
)

func TestCheckpointOptionsTurnThinkingOff(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		body map[string]any
		want map[string]any
	}{
		{
			name: "thinking object on",
			body: map[string]any{"thinking": map[string]any{"type": "enabled"}},
			want: map[string]any{"thinking": map[string]any{"type": "disabled"}},
		},
		{
			name: "adaptive thinking",
			body: map[string]any{"thinking": map[string]any{"type": "adaptive"}, "reasoning_split": true},
			want: map[string]any{"thinking": map[string]any{"type": "disabled"}, "reasoning_split": true},
		},
		{
			name: "thinking flag on",
			body: map[string]any{"thinking": true},
			want: map[string]any{"thinking": false},
		},
		{
			name: "enable_thinking flag on",
			body: map[string]any{"enable_thinking": true},
			want: map[string]any{"enable_thinking": false},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			effort := openai.ReasoningEffortMax
			before := maps.Clone(test.body)
			session := fantasy.ProviderOptions{openaicompat.Name: &openaicompat.ProviderOptions{
				ReasoningEffort: &effort,
				ExtraBody:       test.body,
			}}

			got := checkpointOptions(session)[openaicompat.Name].(*openaicompat.ProviderOptions)

			require.Equal(t, test.want, got.ExtraBody)
			require.Equal(t, &effort, got.ReasoningEffort, "the reasoning effort is kept")
			require.Equal(t, before, session[openaicompat.Name].(*openaicompat.ProviderOptions).ExtraBody,
				"the options of the turn are left as they were")
		})
	}
}

func TestCheckpointOptionsLeaveOffSwitchesAlone(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		body map[string]any
	}{
		{name: "thinking object off", body: map[string]any{"thinking": map[string]any{"type": "disabled"}}},
		{name: "thinking flag off", body: map[string]any{"thinking": false}},
		{name: "enable_thinking flag off", body: map[string]any{"enable_thinking": false}},
		{name: "no thinking switch", body: map[string]any{"user": "u"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			session := fantasy.ProviderOptions{openaicompat.Name: &openaicompat.ProviderOptions{ExtraBody: test.body}}
			before := session[openaicompat.Name]

			got := checkpointOptions(session)

			require.Same(t, before, got[openaicompat.Name], "nothing to switch off: the options come back as they are")
			require.Equal(t, test.body, got[openaicompat.Name].(*openaicompat.ProviderOptions).ExtraBody)
		})
	}
}

func TestCheckpointOptionsTurnAnthropicThinkingOff(t *testing.T) {
	t.Parallel()

	effort := anthropic.EffortHigh
	session := fantasy.ProviderOptions{anthropic.Name: &anthropic.ProviderOptions{
		Thinking: &anthropic.ThinkingProviderOption{BudgetTokens: 2000},
		Effort:   &effort,
	}}

	got := checkpointOptions(session)[anthropic.Name].(*anthropic.ProviderOptions)

	require.Nil(t, got.Thinking)
	require.Nil(t, got.Effort)
	require.NotNil(t, session[anthropic.Name].(*anthropic.ProviderOptions).Thinking,
		"the options of the turn are left as they were")
}

func TestSummarizeTurnsThinkingOffForTheCheckpoint(t *testing.T) {
	env := testEnv(t)
	model := &recordingModel{text: "the new checkpoint"}
	sa := testSessionAgent(env, model, nil, "test prompt").(*sessionAgent)
	ctx := t.Context()

	sess, err := env.sessions.Create(ctx, "test")
	require.NoError(t, err)
	seedSizedTurns(t, env, sess.ID, 8, 5_000)

	effort := openai.ReasoningEffortMax
	opts := fantasy.ProviderOptions{openaicompat.Name: &openaicompat.ProviderOptions{
		ReasoningEffort: &effort,
		ExtraBody:       map[string]any{"thinking": map[string]any{"type": "enabled"}},
	}}
	require.NoError(t, sa.Summarize(ctx, sess.ID, sa.Model(), "", opts, nil))

	require.Len(t, model.sent, 1)
	got, ok := model.sent[0].ProviderOptions[openaicompat.Name].(*openaicompat.ProviderOptions)
	require.True(t, ok, "the checkpoint request keeps the provider of the turn")
	require.Equal(t, map[string]any{"type": "disabled"}, got.ExtraBody["thinking"],
		"the checkpoint must not spend its output budget on thinking")
	require.Equal(t, &effort, got.ReasoningEffort)
}
