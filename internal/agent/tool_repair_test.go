package agent

import (
	"context"
	"errors"
	"testing"

	"charm.land/fantasy/v2"
	fantasyagent "charm.land/fantasy/v2/agent"
	"charm.land/fantasy/v2/fantasytest"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/stretchr/testify/require"
)

func repairTestTools() []fantasyagent.Tool {
	var tools []fantasyagent.Tool
	for _, name := range []string{"view", "grep", "edit", "bash", "todos", "question", "glob", "fetch"} {
		tools = append(tools, fantasyagent.NewTool(name, name,
			func(context.Context, struct{}) (string, error) {
				return "", nil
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
	repaired, ok := repairToolCall(t.Context(),
		fantasy.ToolCall{ID: "c1", Name: "Read", Input: []byte(`{"file_path": "/a.go",}`)},
		errors.New("invalid input"),
		repairTestTools())
	require.True(t, ok)
	require.Equal(t, "view", repaired.Name)
	require.JSONEq(t, `{"file_path": "/a.go"}`, string(repaired.Input))
}

// TestRunRepairsMisnamedToolCall drives a real session: a call to "Read"
// with malformed JSON reaches the view tool instead of failing. The call is
// scripted as invalid, so the Fake streams its raw text rather than JSON.
func TestRunRepairsMisnamedToolCall(t *testing.T) {
	t.Parallel()
	env := testEnv(t)
	var got string
	view := fantasyagent.NewTool("view", "view",
		func(_ context.Context, in struct {
			FilePath string `json:"file_path"`
		},
		) (string, error) {
			got = in.FilePath
			return "contents", nil
		})
	misnamed := fantasy.ToolCall{
		ID:      "c1",
		Name:    "Read",
		Input:   []byte(`{"file_path": "/a.go",}`),
		Invalid: true,
	}
	large := &fantasytest.Fake{Turns: []fantasytest.Turn{
		{Parts: []fantasy.Part{fantasy.ToolCallPart(misnamed)}},
		textTurn("done"),
		textTurn("done again"),
	}}
	agent := testSessionAgent(env, large, textModel("title"), "system", view)
	sess, err := env.sessions.Create(t.Context(), "s")
	require.NoError(t, err)
	_, err = agent.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, Prompt: "read it"})
	require.NoError(t, err)
	require.Equal(t, "/a.go", got, "the misnamed call ran view with the repaired input")

	// The transcript and every later request hold the call that ran.
	msgs, err := env.messages.List(t.Context(), sess.ID)
	require.NoError(t, err)
	var stored []message.ToolCall
	for _, m := range msgs {
		stored = append(stored, m.ToolCalls()...)
	}
	require.Len(t, stored, 1)
	require.Equal(t, "view", stored[0].Name)
	require.JSONEq(t, `{"file_path": "/a.go"}`, stored[0].Input)

	_, err = agent.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, Prompt: "and again"})
	require.NoError(t, err)
	reqs := large.Requests()
	require.Len(t, reqs, 3)
	for _, req := range reqs[1:] {
		var replayed []fantasy.ToolCall
		for _, m := range req.Messages {
			replayed = append(replayed, m.ToolCalls()...)
		}
		require.Len(t, replayed, 1)
		require.Equal(t, "view", replayed[0].Name)
		require.False(t, replayed[0].Invalid)
		require.JSONEq(t, `{"file_path": "/a.go"}`, string(replayed[0].Input))
	}
}
