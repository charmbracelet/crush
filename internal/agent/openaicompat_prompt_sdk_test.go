//go:build !liteprovider

package agent

import (
	"encoding/json"
	"testing"

	"charm.land/fantasy"
	"charm.land/fantasy/providers/openaicompat"
	"github.com/stretchr/testify/require"
)

func openAICompatMessages(t *testing.T, prompt fantasy.Prompt) []json.RawMessage {
	t.Helper()

	messages, warnings := openaicompat.ToPromptFunc(prompt, "", "")
	require.Empty(t, warnings)
	result := make([]json.RawMessage, len(messages))
	for i, msg := range messages {
		data, err := json.Marshal(msg)
		require.NoError(t, err)
		result[i] = data
	}
	return result
}
