package agent

import (
	"strings"
	"testing"

	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/stretchr/testify/require"
)

func TestBuildSummaryPromptKeepsRecentContext(t *testing.T) {
	t.Parallel()

	msgs := []message.Message{
		{Role: message.User, Parts: []message.ContentPart{message.TextContent{Text: "older request"}}},
		{Role: message.Assistant, Parts: []message.ContentPart{message.TextContent{Text: "older reply"}}},
		{Role: message.User, Parts: []message.ContentPart{message.TextContent{Text: "the latest request"}}},
	}
	prompt := buildSummaryPromptWithContext([]session.Todo{{Content: "finish tests", Status: session.TodoStatusInProgress}}, msgs)

	require.Contains(t, prompt, "the latest request", "recent messages are included verbatim")
	require.Contains(t, prompt, "finish tests", "todo state is included")
	require.Less(t, strings.Index(prompt, "older request"), strings.Index(prompt, "the latest request"),
		"recent context stays in chronological order")
	require.Contains(t, buildSummaryPrompt(nil), "Provide a detailed summary")
}
