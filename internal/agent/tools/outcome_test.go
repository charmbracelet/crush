package tools

import (
	"encoding/json"
	"testing"

	"github.com/charmbracelet/crush/internal/message"
	"github.com/stretchr/testify/require"
)

func TestPermissionDeniedResponse_OutcomePreservesMetadata(t *testing.T) {
	t.Parallel()

	resp := NewPermissionDeniedResponse(struct {
		Diff  string `json:"diff"`
		Count int    `json:"count"`
	}{Diff: "unchanged", Count: 3})

	var got struct {
		Outcome message.ToolResultOutcome `json:"outcome"`
		Diff    string                    `json:"diff"`
		Count   int                       `json:"count"`
	}
	require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &got))
	require.Equal(t, message.ToolResultOutcomeDenied, got.Outcome)
	require.Equal(t, "unchanged", got.Diff)
	require.Equal(t, 3, got.Count)
	require.Equal(t, "User denied permission", resp.Content)
	require.True(t, resp.StopTurn)
}
