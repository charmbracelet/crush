package agent

import (
	"encoding/json/jsontext"
	"testing"

	"charm.land/fantasy/v2"
	"charm.land/fantasy/v2/api/chatcompletions"
	"charm.land/fantasy/v2/api/generatecontent"
	"charm.land/fantasy/v2/api/messages"
	"charm.land/fantasy/v2/api/responses"
	"github.com/stretchr/testify/require"
)

func TestProviderOptionsApply_ExtraReachesEveryAPI(t *testing.T) {
	t.Parallel()

	typed := &chatcompletions.Options{
		User:  "someone",
		Extra: map[string]jsontext.Value{"own": jsontext.Value(`1`)},
	}
	opts := ProviderOptions{
		Options: []fantasy.Option{typed},
		Extra:   map[string]jsontext.Value{"added": jsontext.Value(`2`)},
	}
	req := &fantasy.Request{}
	opts.apply(req)

	chat, ok := fantasy.OptionFor[*chatcompletions.Options](req)
	require.True(t, ok)
	require.Equal(t, "someone", chat.User)
	require.Contains(t, chat.Extra, "own")
	require.Contains(t, chat.Extra, "added")

	resp, ok := fantasy.OptionFor[*responses.Options](req)
	require.True(t, ok)
	require.Contains(t, resp.Extra, "added")
	msg, ok := fantasy.OptionFor[*messages.Options](req)
	require.True(t, ok)
	require.Contains(t, msg.Extra, "added")
	google, ok := fantasy.OptionFor[*generatecontent.Options](req)
	require.True(t, ok)
	require.Contains(t, google.Extra, "added")

	require.NotContains(t, typed.Extra, "added", "apply must not mutate the configured options")
}

func TestProviderOptionsApply_NoBudgetWithThinkingOff(t *testing.T) {
	t.Parallel()

	opts := ProviderOptions{Reasoning: &fantasy.ReasoningConfig{Effort: fantasy.EffortNone, Budget: 2000}}
	req := &fantasy.Request{}
	opts.apply(req)

	require.NoError(t, req.Validate())
	require.Zero(t, req.Reasoning.Budget)
	require.Equal(t, 2000, opts.Reasoning.Budget, "apply must not mutate the configured reasoning")
}

func TestParseEffort(t *testing.T) {
	t.Parallel()

	for name, want := range map[string]fantasy.Effort{
		"on":     fantasy.EffortAuto,
		" High ": fantasy.EffortHigh,
		"none":   fantasy.EffortNone,
		"max":    fantasy.EffortMax,
	} {
		got, ok := parseEffort(name)
		require.True(t, ok, name)
		require.Equal(t, want, got, name)
	}
	for _, name := range []string{"", "  ", "auto", "bogus"} {
		_, ok := parseEffort(name)
		require.False(t, ok, name)
	}
}
