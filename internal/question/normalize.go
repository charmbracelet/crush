package question

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
)

// typeAliases maps the names models reach for to the type they mean.
var typeAliases = map[string]Type{
	"yes_no":       TypeYesNo,
	"yesno":        TypeYesNo,
	"yes/no":       TypeYesNo,
	"boolean":      TypeYesNo,
	"bool":         TypeYesNo,
	"confirm":      TypeYesNo,
	"confirmation": TypeYesNo,

	"single_choice": TypeSingleChoice,
	"single":        TypeSingleChoice,
	"choice":        TypeSingleChoice,
	"select":        TypeSingleChoice,
	"radio":         TypeSingleChoice,

	"multi_choice": TypeMultiChoice,
	"multi":        TypeMultiChoice,
	"multiple":     TypeMultiChoice,
	"multi_select": TypeMultiChoice,
	"multiselect":  TypeMultiChoice,
	"checkbox":     TypeMultiChoice,

	"free_text": TypeFreeText,
	"freetext":  TypeFreeText,
	"text":      TypeFreeText,
	"string":    TypeFreeText,
}

// normalize repairs what a model commonly gets wrong but the dialog can
// show anyway, so Validate only rejects requests that cannot be asked.
func (r *Request) normalize() {
	if r.ID == "" {
		r.ID = uuid.New().String()
	}
	if len(r.Questions) >= 2 {
		if r.ConfirmTitle == "" {
			r.ConfirmTitle = "Ready to go?"
		}
		if r.ConfirmDescription == "" {
			r.ConfirmDescription = "Review your answers above and confirm."
		}
	}
	for i := range r.Questions {
		r.Questions[i].normalize()
		if r.MCPServer == "" {
			r.Questions[i].clip()
		}
	}
}

func (q *Question) normalize() {
	if q.ID == "" {
		q.ID = uuid.New().String()
	}
	key := strings.ToLower(strings.TrimSpace(string(q.Type)))
	key = strings.NewReplacer("-", "_", " ", "_").Replace(key)
	if t, ok := typeAliases[key]; ok {
		q.Type = t
	}
	if q.Type == "" {
		q.Type = TypeFreeText
		if len(q.Choices) > 0 {
			q.Type = TypeSingleChoice
		}
	}
	seen := make(map[string]bool, len(q.Choices))
	for i := range q.Choices {
		c := &q.Choices[i]
		if c.ID == "" {
			c.ID = strings.Join(strings.Fields(strings.ToLower(c.Label)), "_")
			if c.ID == "" || seen[c.ID] {
				c.ID = fmt.Sprintf("choice_%d", i+1)
			}
		}
		seen[c.ID] = true
	}
}

// clip shortens the descriptions to what a model may send.
func (q *Question) clip() {
	q.Description = clip(q.Description, MaxDescriptionLength)
	for i := range q.Choices {
		q.Choices[i].Description = clip(q.Choices[i].Description, MaxChoiceDescriptionLength)
	}
}

// clip shortens s to at most limit bytes on a rune boundary, marking the cut.
func clip(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	cut := limit - len("…")
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return strings.TrimSpace(s[:cut]) + "…"
}
