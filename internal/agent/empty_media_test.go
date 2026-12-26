package agent

import (
	"testing"

	"charm.land/fantasy/v2"
	"github.com/stretchr/testify/require"
)

// toolMessage builds a tool message holding one result per group of parts.
func toolMessage(results ...[]fantasy.Part) fantasy.Message {
	msg := fantasy.Message{Role: fantasy.RoleTool}
	for i, parts := range results {
		msg.Parts = append(msg.Parts, fantasy.ToolResultPart(fantasy.ToolResult{
			CallID: string(rune('a' + i)),
			Parts:  parts,
		}))
	}
	return msg
}

func partsOf(t *testing.T, part fantasy.Part) []fantasy.Part {
	t.Helper()
	require.Equal(t, fantasy.PartToolResult, part.Kind)
	require.NotNil(t, part.ToolResult)
	return part.ToolResult.Parts
}

func TestDropEmptyToolMediaReplacesOnlyEmptyMedia(t *testing.T) {
	t.Parallel()

	good := fantasy.FilePart("image/png", []byte("png"))
	original := toolMessage(
		[]fantasy.Part{fantasy.TextPart("scrolled"), fantasy.FilePart("image/png", nil)},
		[]fantasy.Part{good},
		[]fantasy.Part{fantasy.TextPart("plain")},
	)
	user := fantasy.User("hi")

	got := dropEmptyToolMedia([]fantasy.Message{user, original})

	require.Equal(t, user, got[0])
	require.Equal(t, []fantasy.Part{fantasy.TextPart("scrolled\n" + emptyMediaNote)},
		partsOf(t, got[1].Parts[0]))
	require.Equal(t, []fantasy.Part{good}, partsOf(t, got[1].Parts[1]))
	require.Equal(t, []fantasy.Part{fantasy.TextPart("plain")}, partsOf(t, got[1].Parts[2]))
}

// The step history fantasy keeps must not be rewritten underneath it.
func TestDropEmptyToolMediaDoesNotMutateSharedParts(t *testing.T) {
	t.Parallel()

	parts := toolMessage([]fantasy.Part{fantasy.FilePart("image/png", nil)}).Parts
	dropEmptyToolMedia([]fantasy.Message{{Role: fantasy.RoleTool, Parts: parts}})

	require.Equal(t, fantasy.PartToolResult, parts[0].Kind)
	require.Equal(t, fantasy.PartFile, parts[0].ToolResult.Parts[0].Kind,
		"the original media part is left in place")
}

func TestConvertToToolResult_EmptyMedia(t *testing.T) {
	t.Parallel()

	tr := (&sessionAgent{}).convertToToolResult(toolResultEvent{Result: fantasy.ToolResult{
		CallID: "call_789",
		Name:   "prickly_computer",
		Parts: []fantasy.Part{
			fantasy.TextPart("scrolled"),
			fantasy.FilePart("image/png", nil),
		},
	}})
	require.False(t, tr.IsError, "the call succeeded, so a retry would only repeat it")
	require.Empty(t, tr.Data)
	require.Equal(t, "scrolled\n"+emptyMediaNote, tr.Content)
}
