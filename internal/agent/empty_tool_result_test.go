package agent

import (
	"context"
	"errors"
	"testing"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func toolMessage(outputs ...fantasy.ToolResultOutputContent) fantasy.Message {
	msg := fantasy.Message{Role: fantasy.MessageRoleTool}
	for i, out := range outputs {
		msg.Content = append(msg.Content, fantasy.ToolResultPart{
			ToolCallID: string(rune('a' + i)),
			Output:     out,
		})
	}
	return msg
}

func outputOf(t *testing.T, part fantasy.MessagePart) fantasy.ToolResultOutputContent {
	t.Helper()
	result, ok := fantasy.AsMessagePart[fantasy.ToolResultPart](part)
	require.True(t, ok)
	return result.Output
}

func TestFillEmptyToolResults(t *testing.T) {
	t.Parallel()

	const blank = " \t\n\u2003"
	text := func(s string) fantasy.ToolResultOutputContent {
		return fantasy.ToolResultOutputContentText{Text: s}
	}
	failure := func(s string) fantasy.ToolResultOutputContent {
		return fantasy.ToolResultOutputContentError{Error: errors.New(s)}
	}
	media := func(data, caption string) fantasy.ToolResultOutputContent {
		return fantasy.ToolResultOutputContentMedia{Data: data, MediaType: "image/png", Text: caption}
	}
	for name, tc := range map[string]struct {
		output, want fantasy.ToolResultOutputContent
	}{
		"empty text":           {text(""), text(tools.EmptyResultText)},
		"blank text":           {text(blank), text(tools.EmptyResultText)},
		"text":                 {text("  plain "), text("  plain ")},
		"empty error":          {failure(""), failure(tools.EmptyResultText)},
		"blank error":          {failure(blank), failure(tools.EmptyResultText)},
		"error":                {failure("boom"), failure("boom")},
		"empty media":          {media("", ""), text(emptyMediaNote)},
		"empty media, text":    {media("", "scrolled"), text("scrolled\n" + emptyMediaNote)},
		"media":                {media("iVBORw==", ""), media("iVBORw==", "")},
		"media, caption":       {media("iVBORw==", "captured"), media("iVBORw==", "captured")},
		"media, blank caption": {media("iVBORw==", blank), media("iVBORw==", "")},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			user := fantasy.NewUserMessage("hi")
			neighbor := text("neighbor")

			got := fillEmptyToolResults([]fantasy.Message{user, toolMessage(neighbor, tc.output)})

			require.Equal(t, []fantasy.Message{user, toolMessage(neighbor, tc.want)}, got)
		})
	}
}

// The step history fantasy keeps must not be rewritten underneath it.
func TestFillEmptyToolResultsDoesNotMutateSharedParts(t *testing.T) {
	t.Parallel()

	shared := toolMessage(fantasy.ToolResultOutputContentText{})
	fillEmptyToolResults([]fantasy.Message{shared})

	require.Equal(t, toolMessage(fantasy.ToolResultOutputContentText{}), shared)
}

// A tool result the model cannot take, blank or an image for a text-only
// model, must be replaced in every request: in the turn that called the tool,
// in a later turn that replays it from the database, and when the session is
// compacted.
func TestE2E_UnsendableToolResultNeverReachesModel(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		response fantasy.ToolResponse
		want     fantasy.ToolResultOutputContent
	}{
		"text": {
			fantasy.NewTextResponse(""),
			fantasy.ToolResultOutputContentText{Text: tools.EmptyResultText},
		},
		"error": {
			fantasy.NewTextErrorResponse(""),
			fantasy.ToolResultOutputContentError{Error: errors.New(tools.EmptyResultText)},
		},
		"image": {
			fantasy.NewImageResponse([]byte("png"), "image/png"),
			fantasy.ToolResultOutputContentText{Text: "[Image/media content not supported by this model]"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			env := testEnv(t)
			model := &replayProbeModel{}
			echo := fantasy.NewAgentTool("echo", "Return the response.",
				func(context.Context, struct{}, fantasy.ToolCall) (fantasy.ToolResponse, error) {
					return tc.response, nil
				})
			sa := testSessionAgent(env, model, &finishStreamModel{text: "title"}, "system", echo).(*sessionAgent)
			sess, err := env.sessions.Create(t.Context(), "session")
			require.NoError(t, err)

			for _, prompt := range []string{"first turn", "second turn"} {
				_, err = sa.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, Prompt: prompt})
				require.NoError(t, err)
			}
			// Push the tool call out of the tail that compaction keeps.
			seedSizedTurns(t, env, sess.ID, 8, 5_000)
			require.NoError(t, sa.Summarize(t.Context(), sess.ID, sa.Model(), "", nil, nil))

			calls := model.recordedCalls()
			require.Len(t, calls, 4)
			for i, request := range []string{"live", "replay", "compaction"} {
				var outputs []fantasy.ToolResultOutputContent
				for _, msg := range calls[i+1].Prompt {
					if msg.Role == fantasy.MessageRoleTool {
						for _, part := range msg.Content {
							outputs = append(outputs, outputOf(t, part))
						}
					}
				}
				assert.Equal(t, []fantasy.ToolResultOutputContent{tc.want}, outputs, request)
			}
		})
	}
}

func TestConvertToToolResult_EmptyMedia(t *testing.T) {
	t.Parallel()

	tr := (&sessionAgent{}).convertToToolResult(fantasy.ToolResultContent{
		ToolCallID: "call_789",
		ToolName:   "prickly_computer",
		Result:     fantasy.ToolResultOutputContentMedia{MediaType: "image/png", Text: "scrolled"},
	})
	require.False(t, tr.IsError, "the call succeeded, so a retry would only repeat it")
	require.Empty(t, tr.Data)
	require.Equal(t, "scrolled\n"+emptyMediaNote, tr.Content)
}
