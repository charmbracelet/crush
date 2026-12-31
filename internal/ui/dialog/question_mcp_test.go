package dialog

import (
	"image"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/question"
	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/stretchr/testify/require"
)

func mcpForm(questions ...question.Question) (*QuestionForm, *[][]question.Answer) {
	s := styles.CharmtonePantera()
	f := NewQuestionForm(&s, question.Request{ID: "b", MCPServer: "srv", Questions: questions})
	f.SetFocused(true)
	answers := &[][]question.Answer{}
	f.OnAnswer = func(a []question.Answer) { *answers = append(*answers, a) }
	return f, answers
}

func drawForm(f *QuestionForm, width, height int) string {
	scr := uv.NewScreenBuffer(width, height)
	f.Draw(scr, image.Rect(0, 0, width, height))
	return scr.String()
}

func TestMCPQuestionChoices(t *testing.T) {
	t.Parallel()
	choices := []question.Choice{{ID: "a", Label: "Alpha"}, {ID: "b", Label: "Beta"}}
	for _, typ := range []question.Type{question.TypeSingleChoice, question.TypeMultiChoice} {
		f, answers := mcpForm(question.Question{ID: "q", Type: typ, Text: "Pick", Description: "> **bold**", Choices: choices, Selected: []string{"b"}})
		out := drawForm(f, 60, f.Height(60))
		require.NotContains(t, out, "Something else?", "a server only takes its own choices")
		require.Contains(t, out, "> **bold**", "its words are not markdown")
		done, _ := f.HandleKey(tea.KeyPressMsg{Code: tea.KeyEnter})
		require.True(t, done)
		require.Equal(t, []string{"b"}, (*answers)[0][0].SelectedIDs, "the default is preselected")
	}
}

func TestMCPQuestionDecline(t *testing.T) {
	t.Parallel()
	f, answers := mcpForm(question.Question{ID: "q", Type: question.TypeFreeText, Text: "Name"})
	require.Equal(t, "decline", helpFor(f.ShortHelp(), "ctrl+x"))
	done, _ := f.HandleKey(tea.KeyPressMsg{Code: 'x', Mod: tea.ModCtrl})
	require.True(t, done)
	require.Equal(t, [][]question.Answer{nil}, *answers)

	form, _ := newTestBatchForm(t)
	require.Empty(t, helpFor(form.ShortHelp(), "ctrl+x"), "the agent's questions have no decline")
}

func TestMCPQuestionFreeText(t *testing.T) {
	t.Parallel()
	f, answers := mcpForm(question.Question{
		ID: "q", Type: question.TypeFreeText, Text: `MCP server "srv" asks for "Name"`, Optional: true,
		Description: strings.Repeat("> long\n", 40),
	})
	require.Contains(t, drawForm(f, 60, 10), `Srv asks for "Name"`, "who asks stays in view")
	done, _ := f.HandleKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	require.True(t, done, "an optional question can be left empty")
	require.Empty(t, (*answers)[0][0].FillInText)
}

func TestMCPQuestionConfirm(t *testing.T) {
	t.Parallel()
	s := styles.CharmtonePantera()
	f := NewQuestionForm(&s, question.Request{
		MCPServer: "srv", ConfirmTitle: `Send these answers to MCP server "srv"?`,
		Questions: []question.Question{
			{ID: "a", Type: question.TypeFreeText, Label: `"Name"`, Text: "Name"},
			{ID: "b", Type: question.TypeFreeText, Label: `"Nick"`, Text: "Nick", Optional: true},
		},
	})
	f.switchTab(2)
	out := drawForm(f, 60, f.Height(60))
	require.Contains(t, out, "Send these answers to Srv?")
	require.Contains(t, out, `"Name": (not answered)`)
	require.Contains(t, out, "1 question unanswered", "an optional one may stay empty")
}

// What a skipped tab starts with is what the summary shows and what is sent.
func TestMCPQuestionSkippedTabs(t *testing.T) {
	t.Parallel()
	choices := []question.Choice{{ID: "0", Label: "No"}, {ID: "1", Label: "Yes"}}
	f, answers := mcpForm(
		question.Question{ID: "name", Type: question.TypeFreeText, Label: "Name", Text: "Name"},
		question.Question{ID: "public", Type: question.TypeSingleChoice, Label: "Public", Text: "Public", Choices: choices, Selected: []string{"1"}, Optional: true},
		question.Question{ID: "tags", Type: question.TypeMultiChoice, Label: "Tags", Text: "Tags", Choices: choices, Selected: []string{"0", "1"}, Optional: true},
		question.Question{ID: "size", Type: question.TypeFreeText, Label: "Size", Text: "Size", Default: "7", Optional: true},
	)
	f.switchTab(-1) // The confirm tab comes before the first.
	out := drawForm(f, 60, f.Height(60))
	for _, want := range []string{"Name: (not answered)", "Public: Yes", "Tags: No, Yes", "Size: 7 (default)"} {
		require.Contains(t, out, want)
	}
	done, _ := f.HandleKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	require.True(t, done)
	require.Equal(t, []question.Answer{
		{QuestionID: "name"},
		{QuestionID: "public", SelectedIDs: []string{"1"}},
		{QuestionID: "tags", SelectedIDs: []string{"0", "1"}},
		{QuestionID: "size"},
	}, (*answers)[0])
}

func TestFreeTextHeaderIsPinned(t *testing.T) {
	t.Parallel()
	s := styles.CharmtonePantera()
	f := NewQuestionForm(&s, question.Request{Questions: []question.Question{{
		ID: "q", Type: question.TypeFreeText, Text: "Anything else?", Description: strings.Repeat("long\n\n", 20),
	}}})
	f.SetFocused(true)
	require.Contains(t, drawForm(f, 60, 8), "Anything else?")
}

// A long list stays compact. A short one is spaced like the agent's.
func TestMCPQuestionSpacing(t *testing.T) {
	t.Parallel()
	height := func(n int) int {
		choices := make([]question.Choice, n)
		for i := range choices {
			choices[i] = question.Choice{ID: string(rune('a' + i)), Label: "Choice"}
		}
		f, _ := mcpForm(question.Question{ID: "q", Type: question.TypeSingleChoice, Text: "Pick", Choices: choices})
		return f.Height(60)
	}
	require.Equal(t, 2, height(3)-height(2))
	require.Equal(t, 1, height(21)-height(20))

	// Without a fill-in the cursor wraps within the choices.
	f, answers := mcpForm(question.Question{ID: "q", Type: question.TypeSingleChoice, Text: "Pick", Choices: []question.Choice{{ID: "a", Label: "A"}, {ID: "b", Label: "B"}}})
	f.HandleKey(tea.KeyPressMsg{Code: tea.KeyUp})
	f.HandleKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	require.Equal(t, []string{"b"}, (*answers)[0][0].SelectedIDs)
}
