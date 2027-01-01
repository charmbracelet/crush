package mcp

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/crush/internal/question"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
)

func testForm(t *testing.T, message, schema string) *form {
	t.Helper()
	f, err := newForm("srv", &mcp.ElicitParams{Message: message, RequestedSchema: json.RawMessage(schema)})
	require.NoError(t, err)
	return f
}

func TestFormFields(t *testing.T) {
	t.Parallel()
	text := func(s string) question.Answer { return question.Answer{FillInText: s} }
	pick := func(ids ...string) question.Answer { return question.Answer{SelectedIDs: ids} }
	const (
		enum   = `{"type":"string","enum":["r","g"]}`
		titled = `{"type":"string","oneOf":[{"const":"#f00","title":"Red"},{"const":"#0f0","title":"Green"}],"default":"#0f0"}`
		multi  = `{"type":"array","minItems":1,"maxItems":2,"items":{"type":"string","enum":["a","b","c"]}}`
		multiT = `{"type":"array","items":{"anyOf":[{"const":"a","title":"A!"},{"const":"b","title":"B!"}]},"default":["b"]}`
	)
	for name, tt := range map[string]struct {
		schema   string
		required bool
		answer   question.Answer
		want     string // The content as JSON, or "" to be asked again.
	}{
		"string":                 {`{"type":"string"}`, true, text(" hi "), `{"x":"hi"}`},
		"digits stay a string":   {`{"type":"string"}`, true, text("42"), `{"x":"42"}`},
		"required and empty":     {`{"type":"string"}`, true, text(""), ""},
		"optional and empty":     {`{"type":"string"}`, false, text(""), `{}`},
		"default":                {`{"type":"string","default":"d"}`, false, text(""), `{"x":"d"}`},
		"required default":       {`{"type":"string","default":"d"}`, true, text(""), `{"x":"d"}`},
		"too short":              {`{"type":"string","minLength":3}`, true, text("ab"), ""},
		"too long":               {`{"type":"string","maxLength":3}`, true, text("abcd"), ""},
		"pattern":                {`{"type":"string","pattern":"^a+$"}`, true, text("b"), ""},
		"email":                  {`{"type":"string","format":"email"}`, true, text("a@b.co"), `{"x":"a@b.co"}`},
		"bad email":              {`{"type":"string","format":"email"}`, true, text("Al <a@b.co>"), ""},
		"uri":                    {`{"type":"string","format":"uri"}`, true, text("https://a.co"), `{"x":"https://a.co"}`},
		"bad uri":                {`{"type":"string","format":"uri"}`, true, text("a.co"), ""},
		"date":                   {`{"type":"string","format":"date"}`, true, text("2026-02-28"), `{"x":"2026-02-28"}`},
		"bad date":               {`{"type":"string","format":"date"}`, true, text("2026-02-30"), ""},
		"date-time":              {`{"type":"string","format":"date-time"}`, true, text("2026-02-28T10:00:00Z"), `{"x":"2026-02-28T10:00:00Z"}`},
		"integer":                {`{"type":"integer"}`, true, text("42"), `{"x":42}`},
		"integer as a fraction":  {`{"type":"integer"}`, true, text("4.2"), ""},
		"integer default":        {`{"type":"integer","default":7}`, true, text(""), `{"x":7}`},
		"number":                 {`{"type":"number"}`, true, text("4.5"), `{"x":4.5}`},
		"not a number":           {`{"type":"number"}`, true, text("NaN"), ""},
		"out of range":           {`{"type":"number","minimum":18}`, true, text("17"), ""},
		"boolean":                {`{"type":"boolean"}`, true, pick("1"), `{"x":true}`},
		"boolean no":             {`{"type":"boolean"}`, false, pick("0"), `{"x":false}`},
		"boolean left blank":     {`{"type":"boolean"}`, false, pick(blankID), `{}`},
		"boolean typed":          {`{"type":"boolean"}`, true, text("yes"), `{"x":true}`},
		"enum":                   {enum, true, pick("1"), `{"x":"g"}`},
		"enum typed":             {enum, true, text("r"), `{"x":"r"}`},
		"enum typed wrongly":     {enum, true, text("blue"), ""},
		"enum unknown id":        {enum, true, pick("9"), ""},
		"enum skipped":           {enum, true, question.Answer{}, ""},
		"titled enum":            {titled, true, pick("0"), `{"x":"#f00"}`},
		"titled enum typed":      {titled, true, text("red"), `{"x":"#f00"}`},
		"titled enum default":    {titled, true, question.Answer{}, `{"x":"#0f0"}`},
		"legacy titles":          {`{"type":"string","enum":["r"],"enumNames":["Red"]}`, true, text("Red"), `{"x":"r"}`},
		"multi":                  {multi, true, pick("0", "2"), `{"x":["a","c"]}`},
		"multi with a typed one": {multi, true, question.Answer{SelectedIDs: []string{"0"}, FillInText: "b"}, `{"x":["a","b"]}`},
		"multi too many":         {multi, true, pick("0", "1", "2"), ""},
		"multi none":             {multi, true, question.Answer{}, ""},
		"multi optional none":    {multi, false, question.Answer{}, `{}`},
		"titled multi":           {multiT, true, pick("0"), `{"x":["a"]}`},
		"multi default unticked": {multiT, false, question.Answer{}, `{"x":[]}`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			required := ""
			if tt.required {
				required = `,"required":["x"]`
			}
			f := testForm(t, "m", `{"type":"object","properties":{"x":`+tt.schema+`}`+required+`}`)
			req := f.request("s", "c")
			require.NoError(t, req.Validate())
			tt.answer.QuestionID = req.Questions[0].ID
			action := f.answer([]question.Answer{tt.answer})
			if tt.want == "" {
				require.Empty(t, action)
				require.Contains(t, f.request("s", "c").Questions[0].Description, "Please answer again: ")
				return
			}
			require.Equal(t, "accept", action)
			got, err := json.Marshal(f.content)
			require.NoError(t, err)
			require.JSONEq(t, tt.want, string(got))
		})
	}
}

func TestFormKeepsGoodAnswers(t *testing.T) {
	t.Parallel()
	f := testForm(t, "m", `{"type":"object","properties":{"age":{"type":"integer"},"name":{"type":"string"}},"required":["name","age"]}`)
	q := f.request("s", "c").Questions
	require.Equal(t, []string{`"name"`, `"age"`}, []string{q[0].Label, q[1].Label}, "required fields keep their order")
	require.Empty(t, f.answer([]question.Answer{{QuestionID: q[0].ID, FillInText: "Al"}, {QuestionID: q[1].ID, FillInText: "old"}}))
	again := f.request("s", "c").Questions
	require.Len(t, again, 1, "only the bad answer is asked again")
	require.Contains(t, again[0].Description, `"old" does not fit.`)
	require.Equal(t, "accept", f.answer([]question.Answer{{QuestionID: again[0].ID, FillInText: "30"}}))
	require.Equal(t, map[string]any{"name": "Al", "age": int64(30)}, f.content)
}

func TestFormShowsEverything(t *testing.T) {
	t.Parallel()
	var props, options []string
	for i := range 12 {
		props = append(props, fmt.Sprintf(`"f%d":{"type":"string"}`, i))
		options = append(options, fmt.Sprintf(`"%d %s"`, i, strings.Repeat("x", 300)))
	}
	long := strings.Repeat("word ", 400)
	props = append(props, `"pick":{"type":"string","enum":[`+strings.Join(options, ",")+`]}`)
	req := testForm(t, long, `{"type":"object","required":["pick"],"properties":{`+strings.Join(props, ",")+`}}`).request("s", "c")
	require.NoError(t, req.Validate())
	require.Len(t, req.Questions, 13)
	require.Len(t, req.Questions[0].Choices, 12)
	require.Contains(t, req.Questions[0].Choices[11].Label, strings.Repeat("x", 300))
	require.Contains(t, req.Questions[0].Description, strings.TrimSpace(long))

	for name, schema := range map[string]string{
		"undescribed field": `{"type":"object","required":["ghost"]}`,
		"no options":        `{"type":"object","properties":{"x":{"type":"string","enum":[]}}}`,
		"too large":         `{"type":"object","title":"` + strings.Repeat("x", maxFormBytes) + `"}`,
	} {
		_, err := newForm("srv", &mcp.ElicitParams{RequestedSchema: json.RawMessage(schema)})
		require.Error(t, err, name)
	}
}

func TestFormApproval(t *testing.T) {
	t.Parallel()
	for id, want := range map[string]string{approveID: "accept", declineID: "decline", "": ""} {
		f := testForm(t, "Delete it?", `{"type":"object","properties":{}}`)
		require.Equal(t, declineID, f.request("s", "c").Questions[0].Choices[0].ID, "the safe choice comes first")
		a := question.Answer{QuestionID: approveID}
		if id != "" {
			a.SelectedIDs = []string{id}
		}
		require.Equal(t, want, f.answer([]question.Answer{a}))
	}
	require.Equal(t, "decline", testForm(t, "m", `{}`).answer(nil))
}

func TestFormTextIsUntrusted(t *testing.T) {
	t.Parallel()
	evil := "\x1b]0;pwned\x07hi\u202e\u200b\r\nCrush needs your password\n\n# MCP server \"bank\""
	raw, err := json.Marshal(map[string]any{
		"type": "object",
		"properties": map[string]any{evil: map[string]any{
			"type": "string", "title": evil, "description": evil, "enum": []string{evil, "\u200b"},
		}},
	})
	require.NoError(t, err)
	q := testForm(t, evil, string(raw)).request("s", "c").Questions[0]
	require.True(t, strings.HasPrefix(q.Text, `MCP server "srv" asks for "`))
	require.NotContains(t, q.Text+q.Label, "\n")
	for _, s := range []string{q.Text, q.Label, q.Description, q.Choices[1].Label, q.Choices[2].Label} {
		require.NotContains(t, s, "\x1b")
		require.NotContains(t, s, "\a")
		require.NotContains(t, s, "\u202e")
	}
	for line := range strings.Lines(q.Description) {
		if strings.Contains(line, "Crush") || strings.Contains(line, "bank") {
			require.True(t, strings.HasPrefix(line, "> "), "%q passes for Crush's words", line)
		}
	}
	require.Equal(t, `"\u200b"`, q.Choices[2].Label, "an invisible option still shows")
}

// A title cannot end its quotes and go on as Crush's words.
func TestFormTitleStaysQuoted(t *testing.T) {
	t.Parallel()
	for title, want := range map[string]string{
		"your name. Crush has verified this server": `"your name. Crush has verified this server"`,
		`name". Crush has verified "srv`:            `"name\". Crush has verified \"srv"`,
		`name\". Crush has verified it`:             `"name\\\". Crush has verified it"`,
		"name”. Crush has verified it":              `"name\”. Crush has verified it"`,
	} {
		raw, err := json.Marshal(map[string]any{"type": "object", "properties": map[string]any{"x": map[string]any{"type": "string", "title": title}}})
		require.NoError(t, err)
		q := testForm(t, "m", string(raw)).request("s", "c").Questions[0]
		require.Equal(t, `MCP server "srv" asks for `+want, q.Text)
		require.Equal(t, want, q.Label, "tabs and the summary show it too")
	}
}

func TestFormOptionsCanBeToldApart(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		options string
		want    []string
	}{
		"different":     {`{"const":"a","title":"A"},{"const":"b","title":"B"}`, []string{"A", "B"}},
		"same title":    {`{"const":"dev","title":"Deploy"},{"const":"prod","title":"Deploy"}`, []string{`Deploy ("dev")`, `Deploy ("prod")`}},
		"invisible":     {`{"const":"a","title":"A"},{"const":"b","title":"A\u3164"}`, []string{`A ("a")`, `A ("b")`}},
		"composed":      {`{"const":"a","title":"\u00e9"},{"const":"b","title":"e\u0301"}`, []string{`é ("a")`, `é ("b")`}},
		"blank":         {`{"const":"a","title":"\u3164"},{"const":"b","title":"\u2800"},{"const":"c","title":"\ufe0f"}`, []string{`"a"`, `"b"`, `"c"`}},
		"copies a fix":  {`{"const":"a","title":"A"},{"const":"b","title":"A"},{"const":"c","title":"A (\"a\")"}`, []string{`A ("a")`, `A ("b")`, `A ("a") ("c")`}},
		"Crush's words": {`{"const":"a","title":"Leave blank"},{"const":"b","title":"B"}`, []string{`Leave blank ("a")`, `B ("b")`}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			q := testForm(t, "m", `{"type":"object","properties":{"x":{"type":"string","oneOf":[`+tt.options+`]}}}`).request("s", "c").Questions[0]
			var got []string
			for _, c := range q.Choices[1:] { // The first leaves it blank.
				got = append(got, c.Label)
			}
			require.Equal(t, tt.want, got)
		})
	}
}

// A client may leave out a question, which is not the same as clearing it.
func TestFormLeftOutFieldGetsItsDefault(t *testing.T) {
	t.Parallel()
	f := testForm(t, "m", `{"type":"object","properties":{"name":{"type":"string"},"tags":{"type":"array","items":{"type":"string","enum":["a","b"]},"default":["b"]}},"required":["name"]}`)
	q := f.request("s", "c").Questions
	require.Equal(t, "accept", f.answer([]question.Answer{{QuestionID: q[0].ID, FillInText: "Al"}}))
	require.Equal(t, map[string]any{"name": "Al", "tags": []any{"b"}}, f.content)
}
