package agent

import (
	"context"
	"errors"
	"testing"

	"charm.land/fantasy"
	"github.com/stretchr/testify/require"
)

func repairTestTools() []fantasy.AgentTool {
	var tools []fantasy.AgentTool
	for _, name := range []string{"view", "grep", "edit", "bash", "todos", "question", "glob", "fetch"} {
		tools = append(tools, fantasy.NewAgentTool(name, name,
			func(context.Context, map[string]any, fantasy.ToolCall) (fantasy.ToolResponse, error) {
				return fantasy.ToolResponse{}, nil
			}))
	}
	return tools
}

// TestResolveToolName covers the wrong names real sessions sent, each of
// which used to fail with "tool not found".
func TestResolveToolName(t *testing.T) {
	t.Parallel()
	tools := repairTestTools()
	for in, want := range map[string]string{
		"View":                      "view",
		"Edit":                      "edit",
		"Grep":                      "grep",
		"Bash":                      "bash",
		"read":                      "view",
		"read_file":                 "view",
		"search":                    "grep",
		"todo":                      "todos",
		"todo_write":                "todos",
		"ask_user":                  "question",
		"edits":                     "edit",
		"multiedit":                 "edit",
		"download":                  "fetch",
		"view<|channel|>commentary": "view",
		" glob ":                    "glob",
	} {
		got, ok := resolveToolName(in, tools)
		require.True(t, ok, in)
		require.Equal(t, want, got, in)
	}

	for _, unknown := range []string{"git", "web_research", "find_and_replace", ""} {
		_, ok := resolveToolName(unknown, tools)
		require.False(t, ok, unknown)
	}

	// An alias only applies when its target is available.
	_, ok := resolveToolName("ask_user", repairTestTools()[:2])
	require.False(t, ok)
}

// TestRepairToolCallKeepsJSONRepair verifies the hook still repairs
// malformed input, which replacing fantasy's default would otherwise lose.
func TestRepairToolCallKeepsJSONRepair(t *testing.T) {
	t.Parallel()
	repaired, err := repairToolCall(t.Context(), fantasy.ToolCallRepairOptions{
		OriginalToolCall: fantasy.ToolCallContent{ToolName: "Read", Input: `{"file_path": "/a.go",}`},
		AvailableTools:   repairTestTools(),
	})
	require.NoError(t, err)
	require.Equal(t, "view", repaired.ToolName)
	require.JSONEq(t, `{"file_path": "/a.go"}`, repaired.Input)
}

// misnamedToolModel calls "Read" with trailing-comma JSON, then finishes.
type misnamedToolModel struct{ calls int }

func (m *misnamedToolModel) Provider() string { return "fake" }
func (m *misnamedToolModel) Model() string    { return "misnamed" }
func (m *misnamedToolModel) Generate(context.Context, fantasy.Call) (*fantasy.Response, error) {
	return nil, errors.New("not implemented")
}

func (m *misnamedToolModel) GenerateObject(context.Context, fantasy.ObjectCall) (*fantasy.ObjectResponse, error) {
	return nil, errors.New("not implemented")
}

func (m *misnamedToolModel) StreamObject(context.Context, fantasy.ObjectCall) (fantasy.ObjectStreamResponse, error) {
	return nil, errors.New("not implemented")
}

func (m *misnamedToolModel) Stream(context.Context, fantasy.Call) (fantasy.StreamResponse, error) {
	m.calls++
	first := m.calls == 1
	return func(yield func(fantasy.StreamPart) bool) {
		if first {
			yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeToolCall, ID: "c1", ToolCallName: "Read", ToolCallInput: `{"file_path": "/a.go",}`})
			yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonToolCalls})
			return
		}
		yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextStart, ID: "t"})
		yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextDelta, ID: "t", Delta: "done"})
		yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextEnd, ID: "t"})
		yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonStop})
	}, nil
}

// TestRunRepairsMisnamedToolCall drives a real session: a call to "Read"
// with malformed JSON reaches the view tool instead of failing.
func TestRunRepairsMisnamedToolCall(t *testing.T) {
	t.Parallel()
	env := testEnv(t)
	var got string
	view := fantasy.NewAgentTool("view", "view",
		func(_ context.Context, in struct {
			FilePath string `json:"file_path"`
		}, _ fantasy.ToolCall,
		) (fantasy.ToolResponse, error) {
			got = in.FilePath
			return fantasy.NewTextResponse("contents"), nil
		})
	agent := testSessionAgent(env, &misnamedToolModel{}, &finishStreamModel{text: "title"}, "system", view)
	sess, err := env.sessions.Create(t.Context(), "s")
	require.NoError(t, err)
	_, err = agent.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, Prompt: "read it"})
	require.NoError(t, err)
	require.Equal(t, "/a.go", got, "the misnamed call ran view with the repaired input")
}
