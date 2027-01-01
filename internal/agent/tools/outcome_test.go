package tools

import (
	"encoding/json"
	"testing"

	fantasyagent "charm.land/fantasy/v2/agent"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/stretchr/testify/require"
)

func TestPermissionDeniedResponse_OutcomePreservesMetadata(t *testing.T) {
	t.Parallel()

	res, err := NewPermissionDeniedResponse(struct {
		Diff  string `json:"diff"`
		Count int    `json:"count"`
	}{Diff: "unchanged", Count: 3})
	require.Error(t, err)
	require.ErrorIs(t, err, fantasyagent.ErrDenied)
	require.ErrorIs(t, err, fantasyagent.ErrHalt)

	resp := asTestResponse(res, err)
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
