package proto

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestMessageUnmarshalSkipsUnknownPartType guards that a part type from a
// newer server is dropped on its own instead of failing the whole decode.
func TestMessageUnmarshalSkipsUnknownPartType(t *testing.T) {
	t.Parallel()

	const data = `{"id":"m-1","role":"assistant","parts":[` +
		`{"type":"text","data":{"text":"hello"}},` +
		`{"type":"future_widget","data":{"blob":"x"}}]}`

	var msg Message
	require.NoError(t, json.Unmarshal([]byte(data), &msg))
	require.Equal(t, []ContentPart{TextContent{Text: "hello"}}, msg.Parts)
}

func TestMessageKeepsCard(t *testing.T) {
	t.Parallel()

	sent := Message{ID: "m-1", Role: Plugin, Parts: []ContentPart{Card{Kind: "demo/deploy", Data: json.RawMessage(`{"steps":[1,2]}`)}}}
	data, err := json.Marshal(sent)
	require.NoError(t, err)

	var got Message
	require.NoError(t, json.Unmarshal(data, &got))
	require.Equal(t, sent.Role, got.Role)
	require.Equal(t, sent.Parts, got.Parts)
}
