package server

import (
	"encoding/json"
	"testing"

	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/question"
	"github.com/stretchr/testify/require"
)

func TestWrapEvent_MCPQuestion(t *testing.T) {
	t.Parallel()
	env := wrapEvent(pubsub.Event[question.Request]{Payload: question.Request{
		MCPServer: "srv", Questions: []question.Question{{Selected: []string{"a"}, Optional: true}},
	}})
	var got pubsub.Event[proto.QuestionRequest]
	require.NoError(t, json.Unmarshal(env.Payload, &got))
	require.Equal(t, "srv", got.Payload.MCPServer)
	require.Equal(t, []string{"a"}, got.Payload.Questions[0].Selected)
	require.True(t, got.Payload.Questions[0].Optional)
}
