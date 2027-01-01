package chat

import (
	"strings"
	"testing"

	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/stretchr/testify/require"
)

func TestQuestionSummaryTruncatesByCell(t *testing.T) {
	t.Parallel()

	item := tools.QuestionItem{Question: strings.Repeat("é", 80)}
	require.Equal(t, strings.Repeat("é", 59)+"…",
		questionSummary(tools.QuestionParams{Questions: []tools.QuestionItem{item}}))
	require.Equal(t, strings.Repeat("é", 39)+"… (+1 more)",
		questionSummary(tools.QuestionParams{Questions: []tools.QuestionItem{item, item}}))
}
