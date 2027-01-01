package message

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// TestUserMessageQueriesAreBounded pins the prompt-history depth at 200.
func TestUserMessageQueriesAreBounded(t *testing.T) {
	t.Parallel()

	svc, sessionID := newTestService(t)
	for range promptHistoryProbeCount {
		_, err := svc.Create(t.Context(), sessionID, CreateMessageParams{
			Role:  User,
			Parts: []ContentPart{TextContent{Text: "prompt"}},
		})
		require.NoError(t, err)
	}

	t.Run("per session", func(t *testing.T) {
		t.Parallel()

		got, err := svc.ListUserMessages(t.Context(), sessionID)
		require.NoError(t, err)
		require.Len(t, got, 200)
		for _, m := range got {
			require.Equal(t, User, m.Role)
		}
	})

	t.Run("across all sessions", func(t *testing.T) {
		t.Parallel()

		got, err := svc.ListAllUserMessages(t.Context())
		require.NoError(t, err)
		require.Len(t, got, 200)
		for _, m := range got {
			require.Equal(t, User, m.Role)
		}
	})
}

// TestUserMessageQueriesSkipWhatNobodyTyped checks that messages the user did
// not type do not take the place of older prompts.
func TestUserMessageQueriesSkipWhatNobodyTyped(t *testing.T) {
	t.Parallel()

	svc, sessionID := newTestService(t)
	add := func(parts ...ContentPart) {
		_, err := svc.Create(t.Context(), sessionID, CreateMessageParams{Role: User, Parts: parts})
		require.NoError(t, err)
	}
	add(TextContent{Text: "prompt"}, BinaryContent{Path: "a.png", MIMEType: "image/png", Data: []byte("png")})
	add(ShellCommand{Command: "ls"})
	for range promptHistoryProbeCount {
		add(SubAgentReport{Label: "job", Output: "done"})
		add(TextContent{Text: "Go on.", Hidden: true})
		add(TextContent{})
		add(TextContent{Text: `<channel source="signal">hi</channel>`})
	}

	session, err := svc.ListUserMessages(t.Context(), sessionID)
	require.NoError(t, err)
	all, err := svc.ListAllUserMessages(t.Context())
	require.NoError(t, err)
	for _, got := range [][]Message{session, all} {
		require.Len(t, got, 2)
		var typed []string
		for _, m := range got {
			typed = append(typed, m.Content().Text)
		}
		require.ElementsMatch(t, []string{"prompt", ""}, typed)
	}
}

// Past the 200 the queries return, so a missing LIMIT shows up.
const promptHistoryProbeCount = 250
