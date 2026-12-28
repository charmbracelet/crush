package tools

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	fantasyagent "charm.land/fantasy/v2/agent"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/question"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// askRecorder is a question service that records the request and answers
// it at once with err, or with a skipped answer per question.
type askRecorder struct {
	question.Service
	req question.Request
	err error
}

func (a *askRecorder) Ask(_ context.Context, req question.Request) ([]question.Answer, error) {
	a.req = req
	return make([]question.Answer, len(req.Questions)), a.err
}

// runQuestion sends input to the question tool as a model would, through
// Run, so the strict schema validation applies to it.
func runQuestion(t *testing.T, input string) (*askRecorder, testResponse) {
	t.Helper()
	svc := &askRecorder{}
	ctx := context.WithValue(t.Context(), SessionIDContextKey, "s")
	return svc, asTestResponse(NewQuestionTool(svc).Run(ctx, newToolCall("c", QuestionToolName, input)))
}

func TestQuestionStringEncodedQuestions(t *testing.T) {
	t.Parallel()

	for name, inner := range map[string]string{
		"plain":      `[{"type":"single_choice","question":"Pick","choices":[{"id":"a","label":"A"}]}]`,
		"whitespace": `  [{"type":"single_choice","question":"Pick","choices":[{"id":"a","label":"A"}]}]  `,
		"options":    `[{"type":"single_choice","question":"Pick","options":[{"id":"a","label":"A"}]}]`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			encoded, err := json.Marshal(inner)
			require.NoError(t, err)
			svc, resp := runQuestion(t, `{"questions":`+string(encoded)+`,"confirm_title":"Go?"}`)
			require.False(t, resp.IsError, resp.Content)
			require.Len(t, svc.req.Questions, 1)
			require.Equal(t, "Pick", svc.req.Questions[0].Text)
			require.Equal(t, []question.Choice{{ID: "a", Label: "A"}}, svc.req.Questions[0].Choices)
			require.Equal(t, "Go?", svc.req.ConfirmTitle)
		})
	}

	t.Run("invalid string is rejected", func(t *testing.T) {
		t.Parallel()
		svc, resp := runQuestion(t, `{"questions":"not valid json"}`)
		require.True(t, resp.IsError)
		require.Contains(t, resp.Content, "questions")
		require.Empty(t, svc.req.Questions)
	})
}

func TestFormatAnswer_MultiChoiceWithFillIn(t *testing.T) {
	answer := question.Answer{
		SelectedIDs: []string{"speed", "readability"},
		FillInText:  "maintainability",
	}
	resp := asTestResponse(formatAnswer(&answer, question.TypeMultiChoice))
	require.Contains(t, resp.Content, `User selected: ["speed","readability"]`)
	require.Contains(t, resp.Content, "User provided: maintainability")
}

func TestFormatAnswer_SelectionsOnly(t *testing.T) {
	answer := question.Answer{SelectedIDs: []string{"gardening"}}
	resp := asTestResponse(formatAnswer(&answer, question.TypeSingleChoice))
	require.Contains(t, resp.Content, `User selected: ["gardening"]`)
	require.NotContains(t, resp.Content, "User provided")
}

func TestFormatAnswer_Skipped(t *testing.T) {
	answer := question.Answer{}
	resp := asTestResponse(formatAnswer(&answer, question.TypeFreeText))
	require.Equal(t, "User skipped this question", resp.Content)
}

func TestFormatAnswers_AttachesMetadata(t *testing.T) {
	t.Parallel()
	questions := []question.Question{{Text: "Pick", Type: question.TypeFreeText}}
	answers := []question.Answer{{FillInText: "line one\nline two"}}

	resp := asTestResponse(formatAnswers(answers, questions))
	require.Equal(t, "Q1: Pick\nUser provided: line one\nline two", resp.Content)

	var meta QuestionResponseMetadata
	require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &meta))
	require.Equal(t, questions, meta.Questions)
	require.Equal(t, answers, meta.Answers)
}

// TestQuestionCancellation verifies that a question the user cancels, or
// one still open when the turn is stopped, is an error result marked
// cancelled that ends the turn rather than a failure the model retries.
func TestQuestionCancellation(t *testing.T) {
	t.Parallel()

	for name, cancelQuestion := range map[string]func(question.Service, context.CancelFunc){
		"user cancels": func(svc question.Service, _ context.CancelFunc) { svc.Cancel("") },
		"turn stops":   func(_ question.Service, cancel context.CancelFunc) { cancel() },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			svc := question.NewService()
			tool := NewQuestionTool(svc)

			ctx, cancel := context.WithCancel(context.WithValue(t.Context(), SessionIDContextKey, "s"))
			defer cancel()
			go func() {
				assert.Eventually(t, func() bool { return len(svc.Pending()) == 1 }, 2*time.Second, 5*time.Millisecond)
				cancelQuestion(svc, cancel)
			}()
			res, err := tool.Run(ctx, newToolCall("c", QuestionToolName, `{"questions":[{"type":"yes_no","question":"Proceed?"}]}`))
			require.ErrorIs(t, err, fantasyagent.ErrHalt, "the turn ends instead of retrying")
			resp := asTestResponse(res, err)
			require.True(t, resp.IsError)
			require.Equal(t, "User cancelled this question", resp.Content)
			require.Contains(t, resp.Metadata, string(message.ToolResultOutcomeCancelled))
		})
	}
}

// TestQuestionOptionsAlias verifies "options" is accepted as choices though
// the schema does not list it.
func TestQuestionOptionsAlias(t *testing.T) {
	t.Parallel()

	want := []question.Choice{{ID: "a", Label: "A"}, {ID: "b", Label: "B"}}
	for name, members := range map[string]string{
		"options only":       `"options":[{"id":"a","label":"A"},{"id":"b","label":"B"}]`,
		"empty choices":      `"choices":[],"options":[{"id":"a","label":"A"},{"id":"b","label":"B"}]`,
		"null choices":       `"choices":null,"options":[{"id":"a","label":"A"},{"id":"b","label":"B"}]`,
		"choices take order": `"choices":[{"id":"a","label":"A"},{"id":"b","label":"B"}],"options":[{"id":"z","label":"Z"}]`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			svc, resp := runQuestion(t, `{"questions":[{"type":"single_choice","question":"q",`+members+`}]}`)
			require.False(t, resp.IsError, resp.Content)
			require.Len(t, svc.req.Questions, 1)
			require.Equal(t, want, svc.req.Questions[0].Choices)
		})
	}

	t.Run("schema", func(t *testing.T) {
		t.Parallel()
		params, _ := toolSchemaParams(t, NewQuestionTool(nil))
		items := params["questions"].(map[string]any)["items"].(map[string]any)
		require.Contains(t, items["properties"], "choices")
		require.NotContains(t, items["properties"], "options")
	})
}
