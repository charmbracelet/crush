package tools

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/question"
	"github.com/stretchr/testify/require"
)

func TestQuestionParamsUnmarshalJSON_NativeArray(t *testing.T) {
	t.Parallel()
	input := `{"questions": [{"type": "yes_no", "question": "OK?", "description": "test"}]}`
	var p QuestionParams
	require.NoError(t, json.Unmarshal([]byte(input), &p))
	require.Len(t, p.Questions, 1)
	require.Equal(t, "OK?", p.Questions[0].Question)
}

func TestQuestionParamsUnmarshalJSON_StringEncodedArray(t *testing.T) {
	t.Parallel()
	// Simulates a model that double-serializes the questions field.
	inner := `[{"type":"yes_no","question":"OK?","description":"test"}]`
	encoded, _ := json.Marshal(inner)
	input := `{"questions": ` + string(encoded) + `}`
	var p QuestionParams
	require.NoError(t, json.Unmarshal([]byte(input), &p))
	require.Len(t, p.Questions, 1)
	require.Equal(t, "OK?", p.Questions[0].Question)
}

func TestQuestionParamsUnmarshalJSON_StringEncodedWithWhitespace(t *testing.T) {
	t.Parallel()
	inner := `  [{"type":"single_choice","question":"Pick","description":"d","choices":[{"id":"a","label":"A"}]}]  `
	encoded, _ := json.Marshal(inner)
	input := `{"questions": ` + string(encoded) + `, "confirm_title": "Go?"}`
	var p QuestionParams
	require.NoError(t, json.Unmarshal([]byte(input), &p))
	require.Len(t, p.Questions, 1)
	require.Equal(t, "Pick", p.Questions[0].Question)
	require.Equal(t, "Go?", p.ConfirmTitle)
}

func TestQuestionParamsUnmarshalJSON_InvalidString(t *testing.T) {
	t.Parallel()
	encoded, _ := json.Marshal("not valid json")
	input := `{"questions": ` + string(encoded) + `}`
	var p QuestionParams
	require.Error(t, json.Unmarshal([]byte(input), &p))
}

func TestFormatAnswer_MultiChoiceWithFillIn(t *testing.T) {
	answer := question.Answer{
		SelectedIDs: []string{"speed", "readability"},
		FillInText:  "maintainability",
	}
	resp, err := formatAnswer(&answer, question.TypeMultiChoice)
	require.NoError(t, err)
	require.Contains(t, resp.Content, `User selected: ["speed","readability"]`)
	require.Contains(t, resp.Content, "User provided: maintainability")
}

func TestFormatAnswer_SelectionsOnly(t *testing.T) {
	answer := question.Answer{SelectedIDs: []string{"gardening"}}
	resp, err := formatAnswer(&answer, question.TypeSingleChoice)
	require.NoError(t, err)
	require.Contains(t, resp.Content, `User selected: ["gardening"]`)
	require.NotContains(t, resp.Content, "User provided")
}

func TestFormatAnswer_Skipped(t *testing.T) {
	answer := question.Answer{}
	resp, err := formatAnswer(&answer, question.TypeFreeText)
	require.NoError(t, err)
	require.Equal(t, "User skipped this question", resp.Content)
}

func TestFormatAnswers_AttachesMetadata(t *testing.T) {
	t.Parallel()
	questions := []question.Question{{Text: "Pick", Type: question.TypeFreeText}}
	answers := []question.Answer{{FillInText: "line one\nline two"}}

	resp, err := formatAnswers(answers, questions)
	require.NoError(t, err)
	require.Equal(t, "Q1: Pick\nUser provided: line one\nline two", resp.Content)

	var meta QuestionResponseMetadata
	require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &meta))
	require.Equal(t, questions, meta.Questions)
	require.Equal(t, answers, meta.Answers)
}

// TestQuestionCancelledTurnIsACancellation verifies that a turn stopped
// while a question is open reads as the user cancelling it, not as a tool
// failure the model should retry.
func TestQuestionCancelledTurnIsACancellation(t *testing.T) {
	t.Parallel()
	svc := question.NewService()
	tool := NewQuestionTool(svc)

	ctx, cancel := context.WithCancel(context.WithValue(t.Context(), SessionIDContextKey, "s"))
	go func() {
		require.Eventually(t, func() bool { return len(svc.Pending()) == 1 }, 2*time.Second, 5*time.Millisecond)
		cancel()
	}()
	resp, err := tool.Run(ctx, fantasy.ToolCall{
		ID: "c", Name: QuestionToolName,
		Input: `{"questions":[{"type":"yes_no","question":"Proceed?"}]}`,
	})
	require.NoError(t, err)
	require.True(t, resp.StopTurn, "the turn ends instead of retrying")
	require.Contains(t, resp.Content, "cancelled")
	require.Contains(t, resp.Metadata, string(message.ToolResultOutcomeCancelled))
}

// TestQuestionOptionsAlias verifies "options" still decodes as choices
// though the schema no longer lists it.
func TestQuestionOptionsAlias(t *testing.T) {
	t.Parallel()
	var p QuestionParams
	require.NoError(t, json.Unmarshal([]byte(`{"questions":[{"type":"single_choice","question":"q","options":[{"id":"a","label":"A"},{"id":"b","label":"B"}]}]}`), &p))
	require.Len(t, p.Questions[0].GetChoices(), 2)
	items := NewQuestionTool(nil).Info().Parameters["questions"].(map[string]any)["items"].(map[string]any)
	require.NotContains(t, items["properties"], "options")
}
