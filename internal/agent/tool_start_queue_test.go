package agent

import (
	"context"
	"runtime"
	"strconv"
	"testing"
	"time"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/stretchr/testify/require"
)

// twoToolCallModel streams two tool calls on the first step and ends the
// turn afterwards. Side calls (title generation) carry no tools and must not
// consume the scripted calls.
type twoToolCallModel struct {
	fakeLanguageModel
	toolSent bool
}

func (m *twoToolCallModel) Stream(_ context.Context, call fantasy.Call) (fantasy.StreamResponse, error) {
	first := len(call.Tools) > 0 && !m.toolSent
	if first {
		m.toolSent = true
	}
	return func(yield func(fantasy.StreamPart) bool) {
		if first {
			for _, id := range []string{"call-1", "call-2"} {
				if !yield(fantasy.StreamPart{
					Type:          fantasy.StreamPartTypeToolCall,
					ID:            id,
					ToolCallName:  "asker",
					ToolCallInput: "{}",
				}) {
					return
				}
			}
			yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonToolCalls})
			return
		}
		yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonStop})
	}, nil
}

// A parallel call held behind the prompt of another is stored as not started
// until its own prompt opens, so a session shows no duration for the time it
// waited its turn.
func TestQueuedPermissionCallIsNotTimedWhileItWaits(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("skipping on windows for now")
	}

	env := testEnv(t)
	service := permission.NewPermissionService(env.workingDir, nil, nil)
	events := service.Subscribe(t.Context())
	entered := make(chan string, 2)
	asker := fantasy.NewParallelAgentTool("asker", "Asks for permission", func(ctx context.Context, _ struct{}, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
		entered <- call.ID
		ok, err := service.Request(ctx, permission.CreatePermissionRequest{
			SessionID: "s", ToolCallID: call.ID, ToolName: "asker", Action: "run", Path: env.workingDir,
		})
		if err != nil {
			return fantasy.ToolResponse{}, err
		}
		return fantasy.NewTextResponse(strconv.FormatBool(ok)), nil
	})
	inner := &twoToolCallModel{}
	agent := testSessionAgent(env, inner, inner, "", asker)

	session, err := env.sessions.Create(t.Context(), "queued permission session")
	require.NoError(t, err)
	done := make(chan error, 1)
	go func() {
		_, err := agent.Run(t.Context(), SessionAgentCall{Prompt: "Hello", SessionID: session.ID, MaxOutputTokens: 1000})
		done <- err
	}()

	starts := func() map[string]int64 {
		msgs, err := env.messages.List(t.Context(), session.ID)
		require.NoError(t, err)
		out := map[string]int64{}
		for _, msg := range msgs {
			for _, call := range msg.ToolCalls() {
				out[call.ID] = call.StartedAtMs
			}
		}
		return out
	}

	asked := (<-events).Payload
	for range 2 {
		<-entered
	}
	other := "call-2"
	if asked.ToolCallID == "call-2" {
		other = "call-1"
	}

	// The earlier prompt stays open for a while: the call behind it must not
	// record a start meanwhile.
	require.Never(t, func() bool { return starts()[other] > 0 }, 500*time.Millisecond, 10*time.Millisecond,
		"a call waiting its turn has not started")
	require.Eventually(t, func() bool { return starts()[asked.ToolCallID] > 0 }, 5*time.Second, 10*time.Millisecond,
		"the call that is asked about has started")

	service.Deny(asked)
	request := (<-events).Payload
	require.Equal(t, other, request.ToolCallID)
	require.Eventually(t, func() bool { return starts()[other] > 0 }, 5*time.Second, 10*time.Millisecond,
		"its clock starts when its own prompt opens")
	service.Deny(request)
	require.NoError(t, <-done)
}
