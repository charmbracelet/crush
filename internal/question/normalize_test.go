package question

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/require"
)

// TestNormalizeRepairsCommonModelMistakes covers the request shapes that
// made half of real question calls fail, each of which the dialog can show
// once repaired.
func TestNormalizeRepairsCommonModelMistakes(t *testing.T) {
	t.Parallel()

	long := strings.Repeat("é", MaxDescriptionLength)
	req := Request{Questions: []Question{
		{Type: "boolean", Text: "Ship it?"},
		{Type: "Multi-Select", Text: "Which?", Choices: []Choice{{Label: "Option A"}, {Label: "Option B"}}},
		{Type: "", Text: "Pick", Choices: []Choice{{ID: "a", Label: "A"}, {ID: "b", Label: "B"}}},
		{Type: "", Text: "Thoughts?", Description: long},
	}}
	req.normalize()

	q := req.Questions
	require.Equal(t, TypeYesNo, q[0].Type)
	require.Equal(t, TypeMultiChoice, q[1].Type)
	require.Equal(t, []string{"option_a", "option_b"}, []string{q[1].Choices[0].ID, q[1].Choices[1].ID})
	require.Equal(t, TypeSingleChoice, q[2].Type, "choices without a type mean single choice")
	require.Equal(t, TypeFreeText, q[3].Type)
	require.LessOrEqual(t, len(q[3].Description), MaxDescriptionLength)
	require.True(t, utf8.ValidString(q[3].Description), "clipping never splits a rune")
	require.True(t, strings.HasSuffix(q[3].Description, "…"))
	require.Equal(t, "Ready to go?", req.ConfirmTitle)

	require.NoError(t, req.Validate(), "a repaired request is valid")
}

// TestValidateStillRejectsUnshowableRequests keeps the rules that guard
// what the dialog cannot render.
func TestValidateStillRejectsUnshowableRequests(t *testing.T) {
	t.Parallel()

	for name, q := range map[string]Question{
		"no text":      {Type: TypeFreeText},
		"unknown type": {Type: "slider", Text: "x"},
		"dup ids":      {Type: TypeSingleChoice, Text: "x", Choices: []Choice{{ID: "a", Label: "A"}, {ID: "a", Label: "B"}}},
	} {
		req := Request{Questions: []Question{q}}
		req.normalize()
		require.Error(t, req.Validate(), name)
	}

	// A question without a description is fine now.
	req := Request{Questions: []Question{{Type: TypeYesNo, Text: "Proceed?"}}}
	req.normalize()
	require.NoError(t, req.Validate())
}

// TestNormalizeChoices verifies a pick list needs two choices and derived
// choice IDs never collide or come out empty.
func TestNormalizeChoices(t *testing.T) {
	t.Parallel()

	for _, choices := range [][]Choice{nil, {{Label: "A"}}} {
		req := Request{Questions: []Question{{Type: TypeSingleChoice, Text: "x", Choices: choices}}}
		req.normalize()
		require.ErrorContains(t, req.Validate(), "needs 2 to 5 choices", "a pick list without two choices is sent back to the model")
	}

	q := Question{Type: TypeSingleChoice, Text: "x", Choices: []Choice{{Label: "Option A"}, {Label: "option a"}, {Label: "  "}}}
	req := Request{Questions: []Question{q}}
	req.normalize()
	require.NoError(t, req.Validate())
	got := req.Questions[0].Choices
	require.Equal(t, []string{"option_a", "choice_2", "choice_3"}, []string{got[0].ID, got[1].ID, got[2].ID})
	require.NotEmpty(t, req.ID)
	require.NotEmpty(t, req.Questions[0].ID)
}
