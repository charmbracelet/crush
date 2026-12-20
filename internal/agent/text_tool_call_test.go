package agent

import (
	"context"
	"strings"
	"testing"
	"time"

	"charm.land/fantasy/v2"
	fantasyagent "charm.land/fantasy/v2/agent"
	"charm.land/fantasy/v2/fantasytest"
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

// TestTextToolCallNudgesOnce verifies a reply that is only a tool call
// written as text gets one follow-up asking for the real call, and that a
// model which keeps doing it is not nudged forever.
func TestTextToolCallNudgesOnce(t *testing.T) {
	t.Parallel()
	view := fantasyagent.NewTool("view", "Read a file.", func(_ context.Context, _ struct{}) (string, error) {
		return "contents", nil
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
		// The fake answers every tool-bearing request with the next reply,
		// repeating the last one; requests without tools are titles.
		calls := 0
		large := &fantasytest.Fake{Reply: func(_ context.Context, _ int, req *fantasy.Request) fantasytest.Turn {
			if len(req.Tools) == 0 {
				return textTurn("title")
			}
			reply := tt.replies[min(calls, len(tt.replies)-1)]
			calls++
			return textTurn(reply)
		}}
		agent := testSessionAgent(env, large, textModel("title"), "system", view)
		sess, err := env.sessions.Create(t.Context(), "session")
		require.NoError(t, err)
		_, err = agent.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, Prompt: "Read x.py."})
		require.NoError(t, err)
		require.Eventually(t, func() bool { return !agent.IsBusy() && agent.QueuedPrompts(sess.ID) == 0 }, 5*time.Second, 10*time.Millisecond)
		require.Equal(t, tt.calls, calls, "replies %q", tt.replies)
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
