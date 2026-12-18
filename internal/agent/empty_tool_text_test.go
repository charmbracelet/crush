package agent

import (
	"errors"
	"testing"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/stretchr/testify/require"
)

func TestSanitizeEmptyToolText(t *testing.T) {
	t.Parallel()

	mediaWithCaption := fantasy.ToolResultOutputContentMedia{
		Data:      "iVBORw==",
		MediaType: "image/png",
		Text:      "captured",
	}
	mediaWithoutCaption := fantasy.ToolResultOutputContentMedia{
		Data:      "iVBORw==",
		MediaType: "image/png",
	}
	mediaWithBlankCaption := fantasy.ToolResultOutputContentMedia{
		Data:      "iVBORw==",
		MediaType: "image/png",
		Text:      " \t\n\u2003",
	}

	original := toolMessage(
		fantasy.ToolResultOutputContentText{Text: ""},
		fantasy.ToolResultOutputContentText{Text: " \t\n\u2003"},
		fantasy.ToolResultOutputContentText{Text: "plain output"},
		fantasy.ToolResultOutputContentError{Error: errors.New("")},
		fantasy.ToolResultOutputContentError{Error: errors.New(" \n")},
		fantasy.ToolResultOutputContentError{Error: nil},
		fantasy.ToolResultOutputContentError{Error: errors.New("boom")},
		mediaWithCaption,
		mediaWithoutCaption,
		mediaWithBlankCaption,
	)
	user := fantasy.NewUserMessage("hi")

	got := sanitizeEmptyToolText([]fantasy.Message{user, original})

	require.Equal(t, user, got[0])
	require.Equal(t,
		fantasy.ToolResultOutputContentText{Text: message.EmptyToolResultPlaceholder},
		outputOf(t, got[1].Content[0]),
	)
	require.Equal(t,
		fantasy.ToolResultOutputContentText{Text: message.EmptyToolResultPlaceholder},
		outputOf(t, got[1].Content[1]),
	)
	require.Equal(t,
		fantasy.ToolResultOutputContentText{Text: "plain output"},
		outputOf(t, got[1].Content[2]),
	)

	errEmpty, ok := outputOf(t, got[1].Content[3]).(fantasy.ToolResultOutputContentError)
	require.True(t, ok)
	require.EqualError(t, errEmpty.Error, message.EmptyToolResultPlaceholder)

	errWS, ok := outputOf(t, got[1].Content[4]).(fantasy.ToolResultOutputContentError)
	require.True(t, ok)
	require.EqualError(t, errWS.Error, message.EmptyToolResultPlaceholder)

	errNil, ok := outputOf(t, got[1].Content[5]).(fantasy.ToolResultOutputContentError)
	require.True(t, ok)
	require.EqualError(t, errNil.Error, message.EmptyToolResultPlaceholder)

	errReal, ok := outputOf(t, got[1].Content[6]).(fantasy.ToolResultOutputContentError)
	require.True(t, ok)
	require.EqualError(t, errReal.Error, "boom")

	require.Equal(t, mediaWithCaption, outputOf(t, got[1].Content[7]))
	require.Equal(t, mediaWithoutCaption, outputOf(t, got[1].Content[8]))
	require.Equal(t,
		fantasy.ToolResultOutputContentMedia{Data: "iVBORw==", MediaType: "image/png", Text: ""},
		outputOf(t, got[1].Content[9]),
	)
}

// The step history fantasy keeps must not be rewritten underneath it.
func TestSanitizeEmptyToolTextDoesNotMutateSharedParts(t *testing.T) {
	t.Parallel()

	parts := toolMessage(fantasy.ToolResultOutputContentText{Text: ""}).Content
	sanitizeEmptyToolText([]fantasy.Message{{Role: fantasy.MessageRoleTool, Content: parts}})

	text, ok := fantasy.AsToolResultOutputType[fantasy.ToolResultOutputContentText](outputOf(t, parts[0]))
	require.True(t, ok)
	require.Empty(t, text.Text)
}
