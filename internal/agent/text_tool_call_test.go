package agent

import (
	"context"
	"strings"
	"testing"
	"time"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/stretchr/testify/require"
)

func TestTextToolCall(t *testing.T) {
	t.Parallel()
	names := []string{"view", "edit", "bash", "ls", "question"}
	for _, reply := range []string{
		"view /work/solution.py",
		"view /work/calc.py\nview /work/main.py\nview /work/test_solution.py",
		`view("/work/solution.py")`,
		"`ls /work`",
		`": {"entry": "Add --json flag to output results in JSON format"}}`,
		"question\n{\n  \"questions\": [{\"type\": \"single_choice\", \"question\": \"Which database?\"}]\n}",
		"question {\n  \"questions\": [\n    {\"type\": \"single_choice\", \"question\": \"Which database should I use for the Go service? " + strings.Repeat("Some context. ", 40) + "\"}\n  ]\n}",
	} {
		require.True(t, textToolCall(reply, names), reply)
	}
	for _, reply := range []string{
		"",
		"Done",
		"view",
		"I viewed the file and fixed the bug.",
		"view /work/x.py and then I changed line 3 to handle None values properly",
		"grep -n foo bar.go",
		"Edit the config, then rerun the tests.",
		"view {not json at all, just prose that happens to start with braces}",
	} {
		require.False(t, textToolCall(reply, names), reply)
	}
}

// scriptedTextModel replies with each text in turn, repeating the last.
type scriptedTextModel struct {
	finishStreamModel
	replies []string
	calls   int
}

func (m *scriptedTextModel) Stream(ctx context.Context, call fantasy.Call) (fantasy.StreamResponse, error) {
	if len(call.Tools) == 0 {
		return (&finishStreamModel{text: "title"}).Stream(ctx, call)
	}
	m.text = m.replies[min(m.calls, len(m.replies)-1)]
	m.calls++
	return m.finishStreamModel.Stream(ctx, call)
}

// TestTextToolCallNudgesOnce verifies a reply that is only a tool call
// written as text gets one follow-up asking for the real call, and that a
// model which keeps doing it is not nudged forever.
func TestTextToolCallNudgesOnce(t *testing.T) {
	t.Parallel()
	view := fantasy.NewAgentTool("view", "Read a file.", func(_ context.Context, _ struct{}, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
		return fantasy.NewTextResponse("ok"), nil
	})
	for _, tt := range []struct {
		replies []string
		calls   int
	}{
		{[]string{"view /work/x.py", "Done"}, 2},
		{[]string{"view /work/x.py"}, 2},
		{[]string{"Done"}, 1},
	} {
		env := testEnv(t)
		large := &scriptedTextModel{replies: tt.replies}
		agent := testSessionAgent(env, large, &finishStreamModel{text: "title"}, "system", view)
		sess, err := env.sessions.Create(t.Context(), "session")
		require.NoError(t, err)
		_, err = agent.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, Prompt: "Read x.py."})
		require.NoError(t, err)
		require.Eventually(t, func() bool { return !agent.IsBusy() && agent.QueuedPrompts(sess.ID) == 0 }, 5*time.Second, 10*time.Millisecond)
		require.Equal(t, tt.calls, large.calls, "replies %q", tt.replies)
	}
}

// TestNudgeKeepsTheRequest verifies a nudge sends no attachments again, and
// that compaction after a nudge resumes the user's request, not the nudge.
func TestNudgeKeepsTheRequest(t *testing.T) {
	t.Parallel()
	call := SessionAgentCall{Prompt: "Read x.py.", Attachments: []message.Attachment{{FileName: "a.png"}}}

	nudged := call.nudge()
	require.Equal(t, textToolCallNudge, nudged.modelPrompt())
	require.Empty(t, nudged.Attachments)
	require.True(t, nudged.HiddenUserMessage)

	resumed := nudged.resumeAfterCompaction(false)
	require.Contains(t, resumed.modelPrompt(), "Read x.py.")
	require.True(t, resumed.continuation.nudged, "a resumed request is still not nudged twice")
}
