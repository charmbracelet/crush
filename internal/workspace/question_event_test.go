package workspace

import (
	"testing"

	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/question"
	"github.com/stretchr/testify/require"
)

func TestTranslateEvent_MCPQuestion(t *testing.T) {
	t.Parallel()
	got := NewClientWorkspace(nil, proto.Workspace{}).translateEvent(pubsub.Event[proto.QuestionRequest]{Payload: proto.QuestionRequest{
		MCPServer: "srv", Questions: []proto.QuestionItem{{Selected: []string{"a"}, Optional: true}},
	}}).(pubsub.Event[question.Request]).Payload
	require.Equal(t, "srv", got.MCPServer)
	require.Equal(t, []string{"a"}, got.Questions[0].Selected)
	require.True(t, got.Questions[0].Optional)
}
