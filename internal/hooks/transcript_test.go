package hooks

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// echoToFile builds a hook command that records the transcript it was given,
// so a test can tell whether the runner handed it out.
func echoToFile(t *testing.T) (command, seen string) {
	seen = filepath.Join(t.TempDir(), "seen.txt")
	return "printf '%s' \"$CRUSH_TRANSCRIPT\" > " + seen, seen
}

func TestTranscriptIsOptIn(t *testing.T) {
	t.Parallel()

	excerpt := "User: ship it\nAction: bash {\"command\":\"rm -rf build\"}"
	quiet, quietSeen := echoToFile(t)
	eager, eagerSeen := echoToFile(t)

	runner := NewRunner(Static(map[string][]HookConfig{
		EventPrePermission: {
			{Name: "quiet", Command: quiet},
			{Name: "eager", Command: eager, IncludeTranscript: true},
		},
	}), t.TempDir(), t.TempDir(), WithTranscriptProvider(func(_ context.Context, sessionID string) string {
		require.Equal(t, "s1", sessionID)
		return excerpt
	}))

	result := runner.Run(t.Context(), Event{Name: EventPrePermission, SessionID: "s1"})
	require.False(t, result.Blocked())

	quietContent, err := os.ReadFile(quietSeen)
	require.NoError(t, err)
	assert.Empty(t, quietContent, "a hook that did not opt in gets no transcript")

	eagerContent, err := os.ReadFile(eagerSeen)
	require.NoError(t, err)
	assert.Equal(t, excerpt, string(eagerContent))
}

func TestTranscriptWithoutProviderStaysEmpty(t *testing.T) {
	t.Parallel()

	command, seen := echoToFile(t)
	runner := NewRunner(Static(map[string][]HookConfig{
		EventPrePermission: {{Name: "eager", Command: command, IncludeTranscript: true}},
	}), t.TempDir(), t.TempDir())

	result := runner.Run(t.Context(), Event{Name: EventPrePermission, SessionID: "s1"})
	assert.False(t, result.Blocked())

	content, err := os.ReadFile(seen)
	require.NoError(t, err)
	assert.Empty(t, content, "no provider configured leaves the transcript empty")
}

func TestTranscriptInPayload(t *testing.T) {
	t.Parallel()

	var payload Payload
	require.NoError(t, json.Unmarshal(BuildPayload(Event{
		Name:       EventPrePermission,
		SessionID:  "s1",
		Transcript: "User: ship it",
	}, "/tmp"), &payload))
	assert.Equal(t, "User: ship it", payload.Transcript)

	// Hooks that never opted in are unaffected: the field is omitted entirely.
	omitted, err := json.Marshal(BuildPayload(Event{Name: EventPrePermission, SessionID: "s1"}, "/tmp"))
	require.NoError(t, err)
	assert.NotContains(t, string(omitted), "transcript")
}
