package message

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

// An older Crush reads the parts too, and refuses types it does not know.
func TestRecoveryIsStoredInsideTheTextPart(t *testing.T) {
	t.Parallel()
	want := &Recovery{Instance: "i", Items: []InterruptedWork{{Label: "a", Resumable: true}, {Label: "b", Job: "001", Command: "x"}}}
	data, err := marshalParts([]ContentPart{TextContent{Text: "go on", Recovery: want}})
	require.NoError(t, err)

	var raw []struct {
		Type string `json:"type"`
	}
	require.NoError(t, json.Unmarshal(data, &raw))
	require.Len(t, raw, 1)
	require.Equal(t, string(textType), raw[0].Type)

	parts, err := unmarshalParts(data)
	require.NoError(t, err)
	msg := Message{Parts: parts}
	require.Equal(t, want, msg.Recovery())
}
