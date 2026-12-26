package tools

import (
	"context"
	_ "embed"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"strings"

	"charm.land/fantasy/v2"
	fantasyagent "charm.land/fantasy/v2/agent"
	"charm.land/fantasy/v2/schema"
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
	if err := json.Unmarshal(aux.Questions, &p.Questions); err != nil {
		// Fall back to string-encoded JSON array.
		var s string
		if err2 := json.Unmarshal(aux.Questions, &s); err2 != nil {
			return err
		}
		if err2 := json.Unmarshal([]byte(strings.TrimSpace(s)), &p.Questions); err2 != nil {
			return fmt.Errorf("questions must be an array: %w", err2)
		}
	}
	return nil
}

// questionParamsSchema mirrors QuestionParams without its custom
// UnmarshalJSON method. v2 schema generation treats a type that unmarshals
// itself as accepting any JSON, so the Schemer methods below keep a typed
// schema for the model.
type questionParamsSchema struct {
	Questions          []QuestionItem `json:"questions" description:"Questions to ask, 1 to 5"`
	ConfirmTitle       string         `json:"confirm_title,omitempty" description:"Confirmation tab title, for batches"`
	ConfirmDescription string         `json:"confirm_description,omitempty" description:"Confirmation tab summary, for batches"`
}

func (*QuestionParams) JSONSchema() jsontext.Value { return schema.For[questionParamsSchema]() }

// QuestionItem is a single question from the tool input.
type QuestionItem struct {
	Label       string           `json:"label,omitempty" description:"Tab header, 3 words max"`
	Type        string           `json:"type" description:"yes_no, single_choice, multi_choice, or free_text"`
	Question    string           `json:"question" description:"One-line question"`
	Description string           `json:"description,omitempty" description:"Optional markdown context shown below the question"`
	Choices     []QuestionChoice `json:"choices,omitempty" description:"2 to 5 choices, for choice types"`
	Options     []QuestionChoice `json:"-"` // alias for Choices, accepted but not advertised
}

// UnmarshalJSON accepts "options" as an alias for "choices", which some
// models send, without listing it in the schema.
func (q *QuestionItem) UnmarshalJSON(b []byte) error {
	type plain QuestionItem
	var aux struct {
		plain
		Options []QuestionChoice `json:"options"`
	}
	if err := json.Unmarshal(b, &aux); err != nil {
		return err
	}
	*q = QuestionItem(aux.plain)
	q.Options = aux.Options
	return nil
}

// questionItemSchema mirrors QuestionItem without its custom
// UnmarshalJSON method, so its choices are described in the schema.
type questionItemSchema struct {
	Label       string           `json:"label,omitempty" description:"Tab header, 3 words max"`
	Type        string           `json:"type" description:"yes_no, single_choice, multi_choice, or free_text"`
	Question    string           `json:"question" description:"One-line question"`
	Description string           `json:"description,omitempty" description:"Optional markdown context shown below the question"`
	Choices     []QuestionChoice `json:"choices,omitempty" description:"2 to 5 choices, for choice types"`
}

func (*QuestionItem) JSONSchema() jsontext.Value { return schema.For[questionItemSchema]() }

// GetChoices returns choices, preferring the Choices field over Options.
func (q QuestionItem) GetChoices() []QuestionChoice {
	if len(q.Choices) > 0 {
		return q.Choices
	}
	return q.Options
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
					Choices:     convertChoices(item.GetChoices()),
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
					res := withToolOutcome(TextResult("User cancelled this question"), message.ToolResultOutcomeCancelled)
					res.Halt = true
					return res, nil
				}
				return ErrorResult(err.Error())
			}

			return formatAnswers(answers, questions)
		},
	)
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
		b.WriteString(resultText(formatted))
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
