package tools

import (
	"encoding/json"
	"testing"

	"github.com/charmbracelet/crush/internal/question"
	"github.com/stretchr/testify/require"
)

func TestQuestionParamsUnmarshalJSON_NativeArray(t *testing.T) {
	t.Parallel()
	input := `{"questions": [{"question": "Pick", "header": "Pick", "options": [{"label": "A", "description": "a"}]}]}`
	var p QuestionParams
	require.NoError(t, json.Unmarshal([]byte(input), &p))
	require.Len(t, p.Questions, 1)
	require.Equal(t, "Pick", p.Questions[0].Question)
	require.Equal(t, "Pick", p.Questions[0].Header)
}

func TestQuestionParamsUnmarshalJSON_StringEncodedArray(t *testing.T) {
	t.Parallel()
	// Simulates a model that double-serializes the questions field.
	inner := `[{"question":"Pick","header":"Pick","options":[{"label":"A","description":"a"}]}]`
	encoded, _ := json.Marshal(inner)
	input := `{"questions": ` + string(encoded) + `}`
	var p QuestionParams
	require.NoError(t, json.Unmarshal([]byte(input), &p))
	require.Len(t, p.Questions, 1)
	require.Equal(t, "Pick", p.Questions[0].Question)
}

func TestQuestionParamsUnmarshalJSON_StringEncodedWithWhitespace(t *testing.T) {
	t.Parallel()
	inner := `  [{"question":"Pick","header":"Pick","options":[{"label":"A","description":"a"}]}]  `
	encoded, _ := json.Marshal(inner)
	input := `{"questions": ` + string(encoded) + `}`
	var p QuestionParams
	require.NoError(t, json.Unmarshal([]byte(input), &p))
	require.Len(t, p.Questions, 1)
	require.Equal(t, "Pick", p.Questions[0].Question)
}

func TestQuestionParamsUnmarshalJSON_InvalidString(t *testing.T) {
	t.Parallel()
	encoded, _ := json.Marshal("not valid json")
	input := `{"questions": ` + string(encoded) + `}`
	var p QuestionParams
	require.Error(t, json.Unmarshal([]byte(input), &p))
}

func TestQuestionItemToQuestion(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		item     QuestionItem
		wantType question.Type
		wantIDs  []string
	}{
		{
			name: "single choice",
			item: QuestionItem{
				Question: "Which?",
				Header:   "Pick",
				Options: []QuestionChoice{
					{Label: "A", Description: "a"},
					{Label: "B", Description: "b"},
				},
			},
			wantType: question.TypeSingleChoice,
			wantIDs:  []string{"A", "B"},
		},
		{
			name: "multiple becomes multi choice",
			item: QuestionItem{
				Question: "Which?",
				Header:   "Pick",
				Options:  []QuestionChoice{{Label: "A"}, {Label: "B"}},
				Multiple: true,
			},
			wantType: question.TypeMultiChoice,
			wantIDs:  []string{"A", "B"},
		},
		{
			name: "no options becomes free text",
			item: QuestionItem{
				Question: "Anything else?",
				Header:   "Notes",
			},
			wantType: question.TypeFreeText,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			q, err := tc.item.toQuestion()
			require.NoError(t, err)
			require.Equal(t, tc.wantType, q.Type)
			require.Equal(t, tc.item.Question, q.Text)
			require.Equal(t, tc.item.Header, q.Label)
			var ids []string
			for _, c := range q.Choices {
				ids = append(ids, c.ID)
			}
			require.Equal(t, tc.wantIDs, ids)
		})
	}
}

func TestQuestionItemToQuestionRejectsBadOptions(t *testing.T) {
	t.Parallel()

	_, err := (QuestionItem{Question: "Q", Header: "H", Options: []QuestionChoice{{Label: "A"}, {Label: "A"}}}).toQuestion()
	require.ErrorContains(t, err, "duplicate option label")

	_, err = (QuestionItem{Question: "Q", Header: "H", Options: []QuestionChoice{{Description: "no label"}}}).toQuestion()
	require.ErrorContains(t, err, "must have a label")
}

func TestAnswerText(t *testing.T) {
	t.Parallel()

	yes := true
	no := false
	tests := []struct {
		name    string
		answers []question.Answer
		index   int
		want    string
	}{
		{name: "missing", answers: nil, index: 0, want: "Unanswered"},
		{name: "empty", answers: []question.Answer{{}}, index: 0, want: "Unanswered"},
		{name: "selected", answers: []question.Answer{{SelectedIDs: []string{"A", "B"}}}, index: 0, want: "A, B"},
		{name: "fill in", answers: []question.Answer{{FillInText: "custom"}}, index: 0, want: "custom"},
		{name: "yes", answers: []question.Answer{{Yes: &yes}}, index: 0, want: "Yes"},
		{name: "no", answers: []question.Answer{{Yes: &no}}, index: 0, want: "No"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.want, answerText(tc.answers, tc.index))
		})
	}
}

func TestFormatAnswers_OpenCodeShape(t *testing.T) {
	t.Parallel()
	questions := []question.Question{
		{Text: "Pick one", Type: question.TypeSingleChoice},
		{Text: "Anything else?", Type: question.TypeFreeText},
	}
	answers := []question.Answer{
		{SelectedIDs: []string{"A"}},
		{FillInText: "looks good"},
	}

	resp, err := formatAnswers(answers, questions)
	require.NoError(t, err)
	require.Equal(t,
		`User has answered your questions: "Pick one"="A", "Anything else?"="looks good". You can now continue with the user's answers in mind.`,
		resp.Content)

	var meta QuestionResponseMetadata
	require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &meta))
	require.Equal(t, questions, meta.Questions)
	require.Equal(t, answers, meta.Answers)
}
