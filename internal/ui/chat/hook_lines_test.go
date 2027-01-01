package chat

import (
	"strings"
	"testing"

	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

// In a subagent's list of calls each call leads its row, and a hook shows only
// when it did something to the call.
func TestCompactToolHookLines(t *testing.T) {
	t.Parallel()
	sty := styles.CharmtonePantera()
	for name, tc := range map[string]struct{ hook, compact, full string }{
		"passed":  {`"decision":"none"`, "", "Hook wakatime → OK"},
		"allowed": {`"decision":"allow"`, "", "Hook wakatime → OK"},
		"rewrote": {`"decision":"none","input_rewrite":true`, "  Hook wakatime → OK Rewrote Output", "Hook wakatime → OK Rewrote Output"},
		"denied":  {`"decision":"deny","reason":"not\nhere"`, "  Hook wakatime → Denied not here", "Hook wakatime → Denied not here"},
		"halted":  {`"decision":"none","halt":true,"reason":"stop"`, "  Hook wakatime → Halted stop", "Hook wakatime → Halted stop"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			lines := func(compact bool, width int) []string {
				item := NewToolMessageItem(&sty, "m", message.ToolCall{
					ID: "c", Name: "view", Input: `{"file_path":"/tmp/a.go"}`, Finished: true,
				}, &message.ToolResult{ToolCallID: "c", Metadata: `{"hook":{"hooks":[{"name":"wakatime",` + tc.hook + `}]}}`}, false, "/tmp")
				item.(Compactable).SetCompact(compact)
				var out []string
				for line := range strings.Lines(ansi.Strip(item.Render(width))) {
					out = append(out, strings.TrimRight(line, " \n"))
				}
				return out
			}

			got := lines(true, 80)
			require.Contains(t, got[0], "View")
			if tc.compact == "" {
				require.Len(t, got, 1)
			} else {
				require.Equal(t, tc.compact, got[1])
				require.Len(t, got, 2)
			}
			for _, line := range lines(true, 24) {
				require.LessOrEqual(t, ansi.StringWidth(line), 24)
			}
			require.Contains(t, lines(false, 80)[0], tc.full)
		})
	}
}

// A hook that stops a call gives the reason on its own line, so the error that
// repeats it is left out. A hook that ran after the call hides nothing.
func TestHookReasonReplacesError(t *testing.T) {
	t.Parallel()
	sty := styles.CharmtonePantera()
	render := func(tool, input, event, decision string, width int) []string {
		item := NewToolMessageItem(&sty, "m", message.ToolCall{ID: "c", Name: tool, Input: input, Finished: true}, &message.ToolResult{
			ToolCallID: "c", Name: tool, IsError: true, Content: "ERRTEXT",
			Metadata: `{"hook":{"hooks":[{"name":"shell-policy","event":"` + event + `",` + decision + `,"reason":"this path is shared with the other team so ask them first"}]}}`,
		}, false, "/tmp")
		var out []string
		for line := range strings.Lines(ansi.Strip(item.Render(width))) {
			out = append(out, strings.TrimRight(line, " \n"))
		}
		return out
	}
	for tool, input := range map[string]string{
		"bash": `{"command":"ls","description":"List"}`, "view": `{"file_path":"/tmp/a.go"}`,
		"write": `{"file_path":"/tmp/a.go","content":"x"}`, "edit": `{"file_path":"/tmp/a.go","old_string":"a","new_string":"b"}`,
		"replace_symbol": `{"file_path":"/tmp/a.go","symbol":"A","new_string":"b"}`,
		"grep":           `{"pattern":"x"}`, "glob": `{"pattern":"x"}`, "ls": `{"path":"/tmp"}`, "fetch": `{"url":"https://a.b","format":"text"}`,
		"web_search": `{"query":"x"}`, "agentic_fetch": `{"url":"https://a.b","prompt":"x"}`, "agent": `{"prompt":"x"}`,
		"agent_dispatch": `{"prompt":"x","label":"y"}`, "todos": `{"todos":[]}`, "job_output": `{"shell_id":"1"}`,
		"terminal": `{"action":"start","command":"ls"}`, "question": `{"questions":[{"type":"yes_no","question":"ok?"}]}`,
		"mcp_docs_find": `{"q":"x"}`, "lsp_diagnostics": `{}`, "unknown_tool": `{"a":"b"}`,
	} {
		t.Run(tool, func(t *testing.T) {
			t.Parallel()
			for _, decision := range []string{`"decision":"deny"`, `"decision":"none","halt":true`} {
				out := render(tool, input, "PreToolUse", decision, 100)
				require.Contains(t, out[0], "ask them first")
				require.NotContains(t, strings.Join(out, "\n"), "ERRTEXT")
				require.NotEmpty(t, out[len(out)-1], "no blank line where the error was")
			}
			if tool == "agent_dispatch" {
				return // Its errors never show.
			}
			require.Contains(t, strings.Join(render(tool, input, "PostToolUseFailure", `"decision":"deny"`, 100), "\n"), "ERRTEXT")
		})
	}

	narrow := render("bash", `{"command":"ls","description":"List"}`, "PreToolUse", `"decision":"deny"`, 44)
	text := strings.Join(narrow, "\n")
	require.Contains(t, narrow[0], "Hook shell-policy → Denied")
	require.Contains(t, strings.Join(strings.Fields(text), " "), "this path is shared with the other team so ask them first")
	for _, line := range narrow {
		require.LessOrEqual(t, ansi.StringWidth(line), 44)
	}
}

// A blocked call in a subagent's list has no error to read the rest of a long
// reason in, so the reason wraps under the call and stays inside the tree.
func TestNestedHookReasonWraps(t *testing.T) {
	t.Parallel()
	sty := styles.CharmtonePantera()
	item := NewToolMessageItem(&sty, "m", message.ToolCall{
		ID: "c", Name: "agent", Input: `{"prompt":"look"}`, Finished: true,
	}, &message.ToolResult{ToolCallID: "c", Content: "done"}, false, "/tmp").(*AgentToolMessageItem)
	for _, id := range []string{"n1", "n2"} {
		item.AddNestedTool(NewToolMessageItem(&sty, "m", message.ToolCall{
			ID: id, Name: "view", Input: `{"file_path":"/tmp/a.go"}`, Finished: true,
		}, &message.ToolResult{
			ToolCallID: id, IsError: true, Content: "ERRTEXT",
			Metadata: `{"hook":{"hooks":[{"name":"web-policy","event":"PreToolUse","decision":"deny","reason":"this path is shared with the other team so ask them first"}]}}`,
		}, false, "/tmp"))
	}
	for _, width := range []int{50, 70, 120} {
		out := ansi.Strip(item.Render(width))
		for line := range strings.Lines(out) {
			require.LessOrEqual(t, ansi.StringWidth(strings.TrimRight(line, " \n")), width)
		}
		text := strings.Join(strings.Fields(strings.ReplaceAll(out, "│", " ")), " ")
		require.Equal(t, 2, strings.Count(text, "this path is shared with the other team so ask them first"), "%s", out)
		require.NotContains(t, out, "ERRTEXT")
	}
}
