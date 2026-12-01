package tools

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/question"
)

const QuestionToolName = "question"

//go:embed question.md
var questionDescription string

// QuestionParams defines the parameters for the question tool. It mirrors
// OpenCode's schema exactly.
type QuestionParams struct {
	Questions []QuestionItem `json:"questions" description:"Questions to ask"`
}

// UnmarshalJSON handles models that double-serialize the questions field as a
// JSON string instead of a native array.
func (p *QuestionParams) UnmarshalJSON(data []byte) error {
	type Alias QuestionParams
	aux := &struct {
		Questions json.RawMessage `json:"questions"`
		*Alias
	}{
		Alias: (*Alias)(p),
	}
	if err := json.Unmarshal(data, aux); err != nil {
		return err
	}
	if len(aux.Questions) == 0 {
		return nil
	}
	// Try array first.
	if err := json.Unmarshal(aux.Questions, &p.Questions); err == nil {
		return nil
	}
	// Fall back to a string-encoded JSON array.
	var s string
	if err := json.Unmarshal(aux.Questions, &s); err != nil {
		return fmt.Errorf("questions must be an array: %w", err)
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(s)), &p.Questions); err != nil {
		return fmt.Errorf("questions must be an array: %w", err)
	}
	return nil
}

// QuestionItem is a single question from the tool input, matching OpenCode's
// Question.Prompt.
type QuestionItem struct {
	Question string           `json:"question" description:"Complete question"`
	Header   string           `json:"header" description:"Very short label (max 30 chars)"`
	Options  []QuestionChoice `json:"options" description:"Available choices"`
	Multiple bool             `json:"multiple,omitempty" description:"Allow selecting multiple choices"`
}

// QuestionChoice represents a selectable option.
type QuestionChoice struct {
	Label       string `json:"label" description:"Display text (1-5 words, concise)"`
	Description string `json:"description" description:"Explanation of choice"`
}

// toQuestion converts an OpenCode question into the internal question model.
// Questions without options become free text, and `multiple` asks for a
// multi-select list. Option labels double as their IDs, as OpenCode answers
// with the labels themselves.
func (item QuestionItem) toQuestion() (question.Question, error) {
	label := strings.TrimSpace(item.Header)
	if label == "" {
		label = item.Question
	}
	qType := question.TypeSingleChoice
	switch {
	case len(item.Options) == 0:
		qType = question.TypeFreeText
	case item.Multiple:
		qType = question.TypeMultiChoice
	}
	choices := make([]question.Choice, len(item.Options))
	seen := make(map[string]bool, len(item.Options))
	for i, opt := range item.Options {
		id := strings.TrimSpace(opt.Label)
		if id == "" {
			return question.Question{}, fmt.Errorf("[%s] option %d must have a label", label, i+1)
		}
		if seen[id] {
			return question.Question{}, fmt.Errorf("[%s] duplicate option label %q", label, id)
		}
		seen[id] = true
		choices[i] = question.Choice{ID: id, Label: opt.Label, Description: opt.Description}
	}
	return question.Question{
		Type:    qType,
		Label:   label,
		Text:    item.Question,
		Choices: choices,
	}, nil
}

// QuestionResponseMetadata carries the structured questions and answers so
// the UI can render them without parsing the LLM-facing text.
type QuestionResponseMetadata struct {
	Questions []question.Question `json:"questions"`
	Answers   []question.Answer   `json:"answers"`
}

// NewQuestionTool creates a new question tool.
func NewQuestionTool(svc question.Service) fantasy.AgentTool {
	return fantasy.NewAgentTool(
		QuestionToolName,
		questionDescription,
		func(ctx context.Context, params QuestionParams, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
			sessionID := GetSessionFromContext(ctx)

			if len(params.Questions) == 0 {
				return fantasy.NewTextErrorResponse("at least one question is required"), nil
			}
			if len(params.Questions) > question.MaxQuestions {
				return fantasy.NewTextErrorResponse(fmt.Sprintf("exceeds maximum of %d questions per batch (got %d). Split into multiple batches and tell the user there will be follow-up questions", question.MaxQuestions, len(params.Questions))), nil
			}

			questions := make([]question.Question, len(params.Questions))
			for i, item := range params.Questions {
				q, err := item.toQuestion()
				if err != nil {
					return fantasy.NewTextErrorResponse(fmt.Sprintf("question %d: %v", i+1, err)), nil
				}
				questions[i] = q
			}

			req := question.Request{
				SessionID:  sessionID,
				ToolCallID: call.ID,
				Questions:  questions,
			}

			answers, err := svc.Ask(ctx, req)
			if err != nil {
				if errors.Is(err, question.ErrCancelled) {
					resp := fantasy.NewTextErrorResponse("User cancelled this question")
					resp.StopTurn = true
					return resp, nil
				}
				return fantasy.NewTextErrorResponse(err.Error()), nil
			}

			return formatAnswers(answers, questions)
		},
	)
}

// formatAnswers converts answers into the OpenCode-compatible tool response
// string and attaches the structured metadata for the UI.
func formatAnswers(answers []question.Answer, questions []question.Question) (fantasy.ToolResponse, error) {
	parts := make([]string, len(questions))
	for i, q := range questions {
		parts[i] = fmt.Sprintf("%q=%q", q.Text, answerText(answers, i))
	}
	content := "User has answered your questions: " + strings.Join(parts, ", ") + ". You can now continue with the user's answers in mind."

	meta := QuestionResponseMetadata{Questions: questions, Answers: answers}
	return fantasy.WithResponseMetadata(fantasy.NewTextResponse(content), meta), nil
}

// answerText renders one answer as a comma-separated string of the selected
// option labels, any free-text, or a yes/no value.
func answerText(answers []question.Answer, i int) string {
	if i >= len(answers) {
		return "Unanswered"
	}
	answer := answers[i]
	var values []string
	if answer.Yes != nil {
		if *answer.Yes {
			values = append(values, "Yes")
		} else {
			values = append(values, "No")
		}
	}
	values = append(values, answer.SelectedIDs...)
	if answer.FillInText != "" {
		values = append(values, answer.FillInText)
	}
	if len(values) == 0 {
		return "Unanswered"
	}
	return strings.Join(values, ", ")
}
