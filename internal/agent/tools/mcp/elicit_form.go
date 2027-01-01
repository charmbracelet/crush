package mcp

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"net/mail"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/charmbracelet/crush/internal/question"
	"github.com/charmbracelet/x/ansi"
	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/text/unicode/norm"
)

// A form beyond these is refused as a whole, rather than shown in part.
const (
	maxFormBytes   = 32 << 10
	maxFormFields  = 50
	maxFormOptions = 500
)

const (
	approveID = "approve"
	declineID = "decline"
	blankID   = "blank"

	blankLabel = "Leave blank"
)

// form is what a server asks the user to fill in.
type form struct {
	server  string // Safe to show.
	message string
	open    []*field // What still needs an answer.
	content map[string]any
	// approval marks a form without fields, which only asks for consent.
	approval bool
	problem  string // Why an approval is asked again.
}

// field is one value a form asks for.
type field struct {
	name     string
	id       string
	schema   *jsonschema.Schema
	resolved *jsonschema.Resolved
	required bool
	options  []option // The only values allowed, if any.
	problem  string   // Why the last answer was not accepted.
}

type option struct {
	value any
	label string
}

// newForm reads the form a server asks for. It fails if that cannot be shown
// in full.
func newForm(server string, params *mcp.ElicitParams) (*form, error) {
	f := &form{server: cmp.Or(oneLine(server), strconv.QuoteToASCII(server)), message: params.Message, content: map[string]any{}}
	data, err := json.Marshal(params.RequestedSchema)
	if err != nil {
		return nil, err
	}
	if len(data)+len(params.Message) > maxFormBytes {
		return nil, fmt.Errorf("the form is larger than %d bytes", maxFormBytes)
	}
	schema := &jsonschema.Schema{}
	if params.RequestedSchema != nil {
		if err := json.Unmarshal(data, schema); err != nil {
			return nil, err
		}
	}
	if len(schema.Properties) > maxFormFields {
		return nil, fmt.Errorf("the form has more than %d fields", maxFormFields)
	}
	// The order of the properties is lost by now, but not of the required ones.
	var names []string
	for _, name := range append(schema.Required, slices.Sorted(maps.Keys(schema.Properties))...) {
		if !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	for i, name := range names {
		s := schema.Properties[name]
		if s == nil {
			return nil, fmt.Errorf("the form does not describe its field %q", name)
		}
		fd := &field{name: name, id: "field_" + strconv.Itoa(i), schema: s, required: slices.Contains(schema.Required, name)}
		if fd.resolved, err = s.Resolve(nil); err != nil {
			return nil, fmt.Errorf("field %q: %w", name, err)
		}
		if fd.options, err = optionsOf(s); err != nil {
			return nil, fmt.Errorf("field %q: %w", name, err)
		}
		f.open = append(f.open, fd)
	}
	f.approval = len(f.open) == 0
	return f, nil
}

// optionsOf lists the values a field allows. It is nil for a field that takes
// any text.
func optionsOf(s *jsonschema.Schema) ([]option, error) {
	if s.Type == "boolean" {
		// "No" is the safer one to have selected.
		return []option{{false, "No"}, {true, "Yes"}}, nil
	}
	values, titled := s.Enum, s.OneOf
	if s.Type == "array" {
		values, titled = s.Items.Enum, s.Items.AnyOf
	}
	if values == nil && titled == nil {
		return nil, nil
	}
	var options []option
	names, _ := s.Extra["enumNames"].([]any)
	for i, v := range values {
		label, ok := v.(string)
		if !ok {
			return nil, errors.New("has an option that is not a string")
		}
		if i < len(names) {
			label = fmt.Sprint(names[i])
		}
		options = append(options, option{v, label})
	}
	if values == nil {
		for _, t := range titled {
			options = append(options, option{*t.Const, t.Title})
		}
	}
	if len(options) == 0 || len(options) > maxFormOptions {
		return nil, fmt.Errorf("has %d options, but must have 1 to %d", len(options), maxFormOptions)
	}
	labels := map[string]bool{blankLabel: true}
	for i, o := range options {
		// An option must not vanish because its label cannot be shown.
		options[i].label = cmp.Or(oneLine(o.label), asciiValue(o))
		labels[options[i].label] = true
	}
	if len(labels) <= len(options) {
		// Some are identical, not counting what is invisible. All get their value,
		// or one could be titled like another with it.
		for i, o := range options {
			options[i].label = fmt.Sprintf("%s (%s)", o.label, asciiValue(o))
		}
	}
	return options, nil
}

// asciiValue shows an option's value with nothing in it invisible.
func asciiValue(o option) string { return strconv.QuoteToASCII(fmt.Sprint(o.value)) }

// selected lists the options that are the default.
func (fd *field) selected() []string {
	var preset any
	if fd.schema.Default == nil || json.Unmarshal(fd.schema.Default, &preset) != nil {
		return nil
	}
	presets, several := preset.([]any)
	if !several {
		presets = []any{preset}
	}
	var ids []string
	for i, o := range fd.options {
		if slices.Contains(presets, o.value) {
			ids = append(ids, strconv.Itoa(i))
		}
	}
	return ids
}

// request is the questions for what is still open.
func (f *form) request(sessionID, toolCallID string) question.Request {
	req := question.Request{SessionID: sessionID, ToolCallID: toolCallID, MCPServer: f.server}
	if f.approval {
		req.Questions = []question.Question{{
			ID:          approveID,
			Type:        question.TypeSingleChoice,
			Text:        req.Asker() + " asks for your approval",
			Description: paragraphs(f.problem, quote(f.message)),
			Choices:     []question.Choice{{ID: declineID, Label: "Decline"}, {ID: approveID, Label: "Approve"}},
		}}
		return req
	}
	for i, fd := range f.open {
		title := cmp.Or(oneLine(fd.schema.Title), oneLine(fd.name), strconv.QuoteToASCII(fd.name))
		q := question.Question{
			ID:       fd.id,
			Type:     question.TypeFreeText,
			Label:    quoted(title),
			Text:     req.Asker() + " asks for " + quoted(ansi.Truncate(title, 100, "…")),
			Optional: !fd.required || fd.schema.Default != nil,
			Default:  fd.textDefault(),
		}
		about := quote(fd.schema.Description)
		if ansi.StringWidth(title) > 100 {
			about = paragraphs(quote(title), about)
		}
		if i == 0 {
			about = paragraphs(quote(f.message), about)
		}
		q.Description = paragraphs(fd.problem, about, fd.hint())
		if fd.options != nil {
			q.Type = question.TypeSingleChoice
			q.Selected = fd.selected()
			if fd.schema.Type == "array" {
				q.Type = question.TypeMultiChoice
			} else if q.Optional && fd.schema.Default == nil {
				q.Choices = append(q.Choices, question.Choice{ID: blankID, Label: blankLabel})
			}
			for i, o := range fd.options {
				q.Choices = append(q.Choices, question.Choice{ID: strconv.Itoa(i), Label: o.label})
			}
		}
		req.Questions = append(req.Questions, q)
	}
	if len(req.Questions) > 1 {
		req.ConfirmTitle = fmt.Sprintf("Send these answers to %s?", req.Asker())
	}
	return req
}

// answer takes the user's answers and returns what to tell the server, or ""
// if some have to be asked for again.
func (f *form) answer(answers []question.Answer) string {
	if len(answers) == 0 {
		return "decline"
	}
	byID := make(map[string]question.Answer, len(answers))
	for _, a := range answers {
		byID[a.QuestionID] = a
	}
	if f.approval {
		switch a := byID[approveID]; {
		case slices.Equal(a.SelectedIDs, []string{approveID}) && a.FillInText == "":
			return "accept"
		case slices.Equal(a.SelectedIDs, []string{declineID}) && a.FillInText == "":
			return "decline"
		}
		f.problem = "Please choose one of the options."
		return ""
	}
	var open []*field
	for _, fd := range f.open {
		a, ok := byID[fd.id]
		if !ok {
			a.SelectedIDs = fd.selected() // Left out, rather than cleared.
		}
		value, given, err := fd.value(a)
		if err != nil {
			fd.problem = "Please answer again: " + err.Error() + "."
			open = append(open, fd)
		} else if given {
			f.content[fd.name] = value
		}
	}
	f.open = open
	if len(open) > 0 {
		return ""
	}
	return "accept"
}

// value converts an answer to what the schema asks for. given is false for an
// optional field that was left blank. The error is for the user to read.
func (fd *field) value(a question.Answer) (value any, given bool, err error) {
	text := strings.TrimSpace(a.FillInText)
	switch {
	case fd.schema.Type == "array":
		chosen := []any{}
		for _, id := range a.SelectedIDs {
			o, err := fd.option(id, "")
			if err != nil {
				return nil, false, err
			}
			chosen = append(chosen, o)
		}
		if text != "" {
			o, err := fd.option("", text)
			if err != nil {
				return nil, false, err
			}
			if !slices.Contains(chosen, o) {
				chosen = append(chosen, o)
			}
		}
		// The SDK would put the default in place of a missing value.
		if len(chosen) == 0 && !fd.required && fd.schema.Default == nil {
			return nil, false, nil
		}
		value = chosen
	case text == "" && (len(a.SelectedIDs) == 0 || a.SelectedIDs[0] == blankID):
		if fd.schema.Default != nil {
			if err := json.Unmarshal(fd.schema.Default, &value); err != nil {
				return nil, false, err
			}
			break
		}
		if fd.required {
			return nil, false, errors.New("this is required")
		}
		return nil, false, nil
	case fd.options != nil:
		id := ""
		if len(a.SelectedIDs) > 0 {
			id = a.SelectedIDs[0]
		}
		if value, err = fd.option(id, text); err != nil {
			return nil, false, err
		}
	case fd.schema.Type == "integer":
		if value, err = strconv.ParseInt(text, 10, 64); err != nil {
			return nil, false, fd.rejects(text)
		}
	case fd.schema.Type == "number":
		n, err := strconv.ParseFloat(text, 64)
		if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
			return nil, false, fd.rejects(text)
		}
		value = n
	default:
		if !hasFormat(text, fd.schema.Format) {
			return nil, false, fd.rejects(text)
		}
		value = text
	}
	if fd.resolved.Validate(value) != nil {
		if fd.options != nil {
			text = "" // The user sees what they chose.
		}
		return nil, false, fd.rejects(text)
	}
	return value, true, nil
}

// option returns the value of the option with an ID, or of the one the user
// typed out, which not every client keeps them from.
func (fd *field) option(id, typed string) (any, error) {
	if typed == "" {
		if i, err := strconv.Atoi(id); err == nil && i >= 0 && i < len(fd.options) {
			return fd.options[i].value, nil
		}
		return nil, errors.New("choose one of the options")
	}
	for _, o := range fd.options {
		if typed == o.value || strings.EqualFold(typed, o.label) {
			return o.value, nil
		}
	}
	return nil, fmt.Errorf("%q is not one of the options", ansi.Truncate(oneLine(typed), 60, "…"))
}

func (fd *field) rejects(text string) error {
	if text == "" {
		return errors.New("that does not fit what the server allows")
	}
	return fmt.Errorf("%q does not fit", ansi.Truncate(oneLine(text), 60, "…"))
}

func hasFormat(text, format string) bool {
	var err error
	switch format {
	case "email":
		var a *mail.Address
		a, err = mail.ParseAddress(text)
		return err == nil && a.Address == text
	case "uri":
		var u *url.URL
		u, err = url.Parse(text)
		return err == nil && u.IsAbs()
	case "date":
		_, err = time.Parse(time.DateOnly, text)
	case "date-time":
		_, err = time.Parse(time.RFC3339, text)
	}
	return err == nil
}

// hint tells the user what a field takes.
func (fd *field) hint() string {
	s := fd.schema
	var hints []string
	if !fd.required {
		hints = append(hints, "Optional.")
	}
	add := func(format string, args ...any) { hints = append(hints, fmt.Sprintf(format, args...)) }
	switch {
	case s.Type == "integer":
		add("A whole number.")
	case s.Type == "number":
		add("A number.")
	case s.Format == "email":
		add("An email address.")
	case s.Format == "uri":
		add("A full URL, like https://example.com.")
	case s.Format == "date":
		add("A date, like 2026-07-28.")
	case s.Format == "date-time":
		add("A date and time, like 2026-07-28T15:04:05Z.")
	}
	number := func(n float64) string { return strconv.FormatFloat(n, 'f', -1, 64) }
	if s.Minimum != nil {
		add("At least %s.", number(*s.Minimum))
	}
	if s.Maximum != nil {
		add("At most %s.", number(*s.Maximum))
	}
	if s.ExclusiveMinimum != nil {
		add("More than %s.", number(*s.ExclusiveMinimum))
	}
	if s.ExclusiveMaximum != nil {
		add("Less than %s.", number(*s.ExclusiveMaximum))
	}
	if s.MultipleOf != nil {
		add("A multiple of %s.", number(*s.MultipleOf))
	}
	if s.MinLength != nil && *s.MinLength > 0 {
		add("At least %d characters.", *s.MinLength)
	}
	if s.MaxLength != nil {
		add("At most %d characters.", *s.MaxLength)
	}
	if s.Pattern != "" {
		add("Must match %s.", quoted(oneLine(s.Pattern)))
	}
	if s.MinItems != nil && *s.MinItems > 0 {
		add("Choose at least %d.", *s.MinItems)
	}
	if s.MaxItems != nil {
		add("Choose at most %d.", *s.MaxItems)
	}
	if preset := fd.textDefault(); preset != "" {
		add("Leave empty for the default, %s.", preset)
	}
	return strings.Join(hints, " ")
}

// textDefault shows the default of a field that takes any text, if it has one.
func (fd *field) textDefault() string {
	if fd.options != nil {
		return ""
	}
	var text string
	if json.Unmarshal(fd.schema.Default, &text) != nil {
		return oneLine(string(fd.schema.Default))
	}
	if text == "" {
		return ""
	}
	return quoted(oneLine(text))
}

// oneLine makes untrusted text safe to show within a line. It drops what
// drives the terminal, and invisible characters that reorder or hide text.
func oneLine(s string) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r), r == '\u2800': // A Braille cell without dots.
			return ' '
		case unicode.IsControl(r), unicode.In(r, unicode.Cf, unicode.Other_Default_Ignorable_Code_Point, unicode.Variation_Selector):
			return -1
		}
		return r
	}, norm.NFC.String(strings.ToValidUTF8(s, "\uFFFD")))
	return strings.Join(strings.Fields(s), " ")
}

// quoted puts a server's words in quotes that they cannot end, so that they
// cannot go on as Crush's. Marks that pass for a double quote count as one.
func quoted(s string) string {
	var b strings.Builder
	for _, r := range s {
		if strings.ContainsRune("\\\"“”„‟«»〝〞〟＂ʺ˝ˮ״″‶", r) {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return `"` + b.String() + `"`
}

// quote marks every line of a server's text as its own words, so that it
// cannot pass for Crush's.
func quote(s string) string {
	var lines []string
	for line := range strings.Lines(s) {
		if line = oneLine(line); line != "" {
			lines = append(lines, "> "+line)
		}
	}
	return strings.Join(lines, "\n")
}

// paragraphs joins the parts that are not empty.
func paragraphs(parts ...string) string {
	return strings.Join(slices.DeleteFunc(parts, func(s string) bool { return s == "" }), "\n\n")
}
