package agent

import (
	"encoding/base64"
	"testing"

	"charm.land/fantasy/v2"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/stretchr/testify/require"
)

func TestConvertToToolResult_Outcome(t *testing.T) {
	t.Parallel()

	tr := (&sessionAgent{}).convertToToolResult(toolResultEvent{
		Result: fantasy.ToolResult{
			CallID:  "call_denied",
			Name:    "write",
			Parts:   []fantasy.Part{fantasy.TextPart("User denied permission")},
			IsError: true,
		},
		Meta: `{"outcome":"denied","diff":"unchanged"}`,
	})
	require.Equal(t, message.ToolResultOutcomeDenied, tr.Outcome)
	require.Equal(t, `{"outcome":"denied","diff":"unchanged"}`, tr.Metadata)
	require.Equal(t, "User denied permission", tr.Content)
}

// v2 file parts carry raw bytes, so any media content can be stored: the
// base64 encoding that used to fail happens on the way out.
func TestConvertToToolResult_BinaryMedia(t *testing.T) {
	t.Parallel()

	a := &sessionAgent{}
	tr := a.convertToToolResult(toolResultEvent{
		Result: fantasy.ToolResult{
			CallID: "call_123",
			Name:   "test_tool",
			Parts:  []fantasy.Part{fantasy.FilePart("image/png", []byte("abc\x80def"))},
		},
	})
	require.False(t, tr.IsError)
	require.Equal(t, base64.StdEncoding.EncodeToString([]byte("abc\x80def")), tr.Data)
	require.Equal(t, "call_123", tr.ToolCallID)
	require.Equal(t, "test_tool", tr.Name)
}

func TestConvertToToolResult_ValidMedia(t *testing.T) {
	t.Parallel()

	a := &sessionAgent{}
	validData := []byte("test image data")

	tr := a.convertToToolResult(toolResultEvent{
		Result: fantasy.ToolResult{
			CallID: "call_456",
			Name:   "screenshot",
			Parts: []fantasy.Part{
				fantasy.TextPart("Screenshot captured"),
				fantasy.FilePart("image/png", validData),
			},
		},
	})
	require.False(t, tr.IsError)
	require.Equal(t, base64.StdEncoding.EncodeToString(validData), tr.Data)
	require.Equal(t, "image/png", tr.MIMEType)
	require.Equal(t, "Screenshot captured", tr.Content)
}

func TestConvertToToolResult_ValidMediaNoText(t *testing.T) {
	t.Parallel()

	a := &sessionAgent{}
	validData := []byte("test image data")

	tr := a.convertToToolResult(toolResultEvent{
		Result: fantasy.ToolResult{
			CallID: "call_789",
			Name:   "view",
			Parts:  []fantasy.Part{fantasy.FilePart("image/jpeg", validData)},
		},
	})
	require.False(t, tr.IsError)
	require.Equal(t, base64.StdEncoding.EncodeToString(validData), tr.Data)
	require.Equal(t, "image/jpeg", tr.MIMEType)
	require.Equal(t, "Loaded image/jpeg content", tr.Content)
}
