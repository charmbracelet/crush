package message

import (
	"encoding/json"
	"runtime"
	"strings"
	"testing"

	"github.com/charmbracelet/crush/internal/db"
	"github.com/stretchr/testify/require"
)

// legacyUnmarshalParts is the decoder fromDBItem used before it decoded in
// place: a []byte copy of the row, and a json.RawMessage copy of each part.
func legacyUnmarshalParts(data string) ([]ContentPart, error) {
	var wrapped []struct {
		Type partType        `json:"type"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal([]byte(data), &wrapped); err != nil {
		return nil, err
	}
	parts := make([]ContentPart, 0, len(wrapped))
	for _, w := range wrapped {
		part, err := unmarshalPart(w.Type, rawPart(w.Data))
		if err != nil {
			return nil, err
		}
		parts = append(parts, part)
	}
	return parts, nil
}

// bigToolOutput is tool output the size of a long file read, with the
// newlines, quotes and non-ASCII text that JSON has to escape.
func bigToolOutput() string {
	var b strings.Builder
	for i := 0; b.Len() < 4<<20; i++ {
		b.WriteString("\tline \"quoted\" with a tab, ünïcode and a \\ backslash\n")
	}
	return b.String()
}

// allocatedBy returns the bytes fn allocates.
func allocatedBy(fn func()) uint64 {
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	fn()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

// TestFromDBItemDecodesInPlace pins the cost of loading history, which every
// turn repeats for the whole session: decoding a row must not copy the
// stored JSON on the way to the decoder. Comparing against the legacy decode
// rather than an absolute ratio keeps it stable under -race, which inflates
// both.
//
// Not parallel: the allocation count is process-wide, so it runs before the
// parallel tests start.
func TestFromDBItemDecodesInPlace(t *testing.T) {
	output := bigToolOutput()
	encoded, err := marshalParts([]ContentPart{
		ToolResult{ToolCallID: "c1", Name: "view", Content: output},
	})
	require.NoError(t, err)
	row := db.Message{ID: "m1", SessionID: "s1", Role: string(Tool), Parts: string(encoded)}
	s := &service{}

	var msg Message
	var legacy []ContentPart
	legacyAllocated := allocatedBy(func() {
		legacy, err = legacyUnmarshalParts(row.Parts)
	})
	require.NoError(t, err)
	allocated := allocatedBy(func() {
		msg, err = s.fromDBItem(row)
	})
	require.NoError(t, err)

	require.Equal(t, legacy, msg.Parts)
	result, ok := msg.Parts[0].(ToolResult)
	require.True(t, ok)
	require.Equal(t, output, result.Content)
	require.GreaterOrEqual(t, int64(legacyAllocated)-int64(allocated), int64(len(output)),
		"decoding allocated %.1fx the output, legacy %.1fx",
		float64(allocated)/float64(len(output)), float64(legacyAllocated)/float64(len(output)))
}

// TestListDecodesLikeLegacy checks history read through the service against
// the old decoder for rows written by every kind of change a session sees:
// creation, in-place updates while streaming, tool results, summaries and
// deletions.
func TestListDecodesLikeLegacy(t *testing.T) {
	t.Parallel()

	svc, sessionID := newTestService(t)
	impl := svc.(*service)
	ctx := t.Context()

	_, err := svc.Create(ctx, sessionID, CreateMessageParams{
		Role:  User,
		Parts: []ContentPart{TextContent{Text: "Fix \"it\"\n\tplease ✨"}},
	})
	require.NoError(t, err)

	assistant, err := svc.Create(ctx, sessionID, CreateMessageParams{Role: Assistant})
	require.NoError(t, err)
	assistant.Parts = []ContentPart{
		ReasoningContent{Thinking: "let me <look>", Signature: "sig"},
		TextContent{Text: "Running it."},
	}
	require.NoError(t, svc.Update(ctx, assistant))
	assistant.Parts = append(assistant.Parts,
		ToolCall{ID: "c1", Name: "view", Input: `{"file_path":"a.go"}`, Finished: true},
		ToolCall{ID: "c2", Name: "bash", Input: `{"command":"false"}`, Finished: true},
		Finish{Reason: FinishReasonToolUse, Time: 1},
	)
	require.NoError(t, svc.Update(ctx, assistant))
	require.NoError(t, svc.Flush(ctx, assistant.ID))

	_, err = svc.Create(ctx, sessionID, CreateMessageParams{
		Role: Tool,
		Parts: []ContentPart{
			ToolResult{ToolCallID: "c1", Name: "view", Content: bigToolOutput(), Metadata: `{"lines":2}`},
			ToolResult{ToolCallID: "c2", Name: "bash", Content: "exit status 1", IsError: true},
			BinaryContent{Path: "a.png", MIMEType: "image/png", Data: []byte{0, 1, 2, 255}},
		},
	})
	require.NoError(t, err)

	summary, err := svc.Create(ctx, sessionID, CreateMessageParams{
		Role:             Assistant,
		Parts:            []ContentPart{TextContent{Text: "Summary so far."}},
		IsSummaryMessage: true,
	})
	require.NoError(t, err)

	gone, err := svc.Create(ctx, sessionID, CreateMessageParams{
		Role:  User,
		Parts: []ContentPart{TextContent{Text: "never mind"}},
	})
	require.NoError(t, err)
	require.NoError(t, svc.Delete(ctx, gone.ID))

	rows, err := impl.q.ListMessagesBySession(ctx, sessionID)
	require.NoError(t, err)
	require.Len(t, rows, 4)
	want := make(map[string][]ContentPart, len(rows))
	for _, row := range rows {
		parts, err := legacyUnmarshalParts(row.Parts)
		require.NoError(t, err)
		want[row.ID] = parts
	}

	all, err := svc.List(ctx, sessionID)
	require.NoError(t, err)
	fromSummary, err := svc.ListFromSummary(ctx, sessionID, summary.ID)
	require.NoError(t, err)
	require.NotEmpty(t, fromSummary)
	for _, msg := range append(all, fromSummary...) {
		require.Equal(t, want[msg.ID], msg.Parts, msg.ID)
	}
}
