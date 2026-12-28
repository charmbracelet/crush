package tools

import (
	"context"
	_ "embed"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"strings"

	"charm.land/fantasy/v2"
	fantasyagent "charm.land/fantasy/v2/agent"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/question"
)

const QuestionToolName = "question"

//go:embed question.md
var questionDescription string

// QuestionParams defines the parameters for the question tool.
type QuestionParams struct {
	Questions          []QuestionItem `json:"questions" description:"Questions to ask, 1 to 5"`
	ConfirmTitle       string         `json:"confirm_title,omitempty" description:"Confirmation tab title, for batches"`
	ConfirmDescription string         `json:"confirm_description,omitempty" description:"Confirmation tab summary, for batches"`
}

// QuestionItem is a single question from the tool input.
type QuestionItem struct {
	Label       string           `json:"label,omitempty" description:"Tab header, 3 words max"`
	Type        string           `json:"type" description:"yes_no, single_choice, multi_choice, or free_text"`
	Question    string           `json:"question" description:"One-line question"`
	Description string           `json:"description,omitempty" description:"Optional markdown context shown below the question"`
	Choices     []QuestionChoice `json:"choices,omitempty" description:"2 to 5 choices, for choice types"`
}

// QuestionChoice represents a selectable option.
type QuestionChoice struct {
	ID          string `json:"id" description:"Unique ID"`
	Label       string `json:"label" description:"Display text"`
	Description string `json:"description,omitempty" description:"Short detail"`
}

// QuestionResponseMetadata carries the structured questions and answers so
// the UI can render them without parsing the LLM-facing text.
type QuestionResponseMetadata struct {
	Questions []question.Question `json:"questions"`
	Answers   []question.Answer   `json:"answers"`
}

// questionCancelledError is the error behind a cancelled question. It
// matches ErrHalt so the agent loop ends the turn instead of retrying.
type questionCancelledError struct{}

func (questionCancelledError) Error() string { return "User cancelled this question" }

func (questionCancelledError) Is(target error) bool { return target == fantasyagent.ErrHalt }

// NormalizeQuestionInput rewrites the shapes some models send into the one
// the question tool's schema describes: "questions" double-serialized as a
// JSON string becomes an array, and a question's "options" becomes its
// "choices". Other input is returned unchanged.
func NormalizeQuestionInput(input jsontext.Value) jsontext.Value {
	return editObject(input, func(params map[string]jsontext.Value) bool {
		questions, changed := params["questions"], false

		var encoded string
		if questions.Kind() == '"' && jsonv2.Unmarshal(questions, &encoded) == nil {
			decoded := jsontext.Value(strings.TrimSpace(encoded))
			if decoded.Kind() != '[' || !decoded.IsValid() {
				return false
			}
			questions, changed = decoded, true
		}

		var items []jsontext.Value
		if jsonv2.Unmarshal(questions, &items) != nil {
			return false
		}
		for i, item := range items {
			items[i] = editObject(item, func(q map[string]jsontext.Value) bool {
				options, ok := q["options"]
				if !ok {
					return false
				}
				var choices []jsontext.Value
				if options.Kind() != 'n' && (jsonv2.Unmarshal(q["choices"], &choices) != nil || len(choices) == 0) {
					q["choices"] = options
				}
				delete(q, "options")
				changed = true
				return true
			})
		}
		if !changed {
			return false
		}
		out, err := jsonv2.Marshal(items)
		if err != nil {
			return false
		}
		params["questions"] = out
		return true
	})
}

func normalizeQuestionCall(next fantasyagent.RunFunc) fantasyagent.RunFunc {
	return func(ctx context.Context, call fantasy.ToolCall) (fantasyagent.Result, error) {
		call.Input = NormalizeQuestionInput(call.Input)
		return next(ctx, call)
	}
}

// NewQuestionTool creates a new question tool.
func NewQuestionTool(svc question.Service) fantasyagent.Tool {
	return NewTool(
		QuestionToolName,
		questionDescription,
		func(ctx context.Context, params QuestionParams, call fantasy.ToolCall) (fantasyagent.Result, error) {
			sessionID := GetSessionFromContext(ctx)

			if len(params.Questions) == 0 {
				return ErrorResult("at least one question is required")
			}
			if len(params.Questions) > question.MaxQuestions {
				return ErrorResult(fmt.Sprintf("exceeds maximum of %d questions per batch (got %d). Split into multiple batches and tell the user there will be follow-up questions", question.MaxQuestions, len(params.Questions)))
			}

			questions := make([]question.Question, len(params.Questions))
			for i, item := range params.Questions {
				questions[i] = question.Question{
					Type:        question.Type(item.Type),
					Label:       item.Label,
					Text:        item.Question,
					Description: item.Description,
					Choices:     convertChoices(item.Choices),
				}
			}

			req := question.Request{
				SessionID:          sessionID,
				ToolCallID:         call.ID,
				Questions:          questions,
				ConfirmTitle:       params.ConfirmTitle,
				ConfirmDescription: params.ConfirmDescription,
			}

			answers, err := svc.Ask(ctx, req)
			if err != nil {
				// The turn ending while the question is open cancels it too.
				if errors.Is(err, question.ErrCancelled) || errors.Is(err, context.Canceled) {
					cancelled := questionCancelledError{}
					return withToolOutcome(TextResult(cancelled.Error()), message.ToolResultOutcomeCancelled), cancelled
				}
				return ErrorResult(err.Error())
			}

			return formatAnswers(answers, questions)
		},
	).With(normalizeQuestionCall)
}

func convertChoices(in []QuestionChoice) []question.Choice {
	out := make([]question.Choice, len(in))
	for i, c := range in {
		out[i] = question.Choice{ID: c.ID, Label: c.Label, Description: c.Description}
	}
	return out
}

// formatAnswers converts answers into a tool response string for the LLM.
func formatAnswers(answers []question.Answer, questions []question.Question) (fantasyagent.Result, error) {
	var b strings.Builder
	for i, answer := range answers {
		if i > 0 {
			b.WriteString("\n\n")
		}
		if i < len(questions) {
			fmt.Fprintf(&b, "Q%d: %s\n", i+1, questions[i].Text)
		}
		formatted, _ := formatAnswer(&answer, question.Type(""))
		b.WriteString(ResultText(formatted))
	}
	meta := QuestionResponseMetadata{Questions: questions, Answers: answers}
	return WithMetadata(TextResult(b.String()), meta), nil
}

// formatAnswer formats a single answer for the LLM.
func formatAnswer(answer *question.Answer, _ question.Type) (fantasyagent.Result, error) {
	var b strings.Builder

	switch {
	case answer.Yes != nil:
		if *answer.Yes {
			b.WriteString("User answered: yes")
		} else {
			b.WriteString("User answered: no")
		}
	case len(answer.SelectedIDs) > 0 || answer.FillInText != "":
		// Selections and free-text can coexist for multi-choice;
		// report both so the model sees the complete answer.
		var parts []string
		if len(answer.SelectedIDs) > 0 {
			data, _ := json.Marshal(answer.SelectedIDs)
			parts = append(parts, fmt.Sprintf("User selected: %s", string(data)))
		}
		if answer.FillInText != "" {
			parts = append(parts, fmt.Sprintf("User provided: %s", answer.FillInText))
		}
		b.WriteString(strings.Join(parts, "\n"))
	default:
		b.WriteString("User skipped this question")
	}

	if len(answer.Notes) > 0 {
		b.WriteString("\n\nNotes:")
		for key, note := range answer.Notes {
			if key == question.QuestionNoteKey {
				fmt.Fprintf(&b, "\n- %s", note)
			} else {
				fmt.Fprintf(&b, "\n- [%s]: %s", key, note)
			}
		}
	}

	return TextResult(b.String()), nil
}
