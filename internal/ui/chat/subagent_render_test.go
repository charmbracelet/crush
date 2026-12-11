package chat

import (
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/crush/internal/agent"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

func renderPlain(t *testing.T, item MessageItem) []string {
	t.Helper()
	return strings.Split(ansi.Strip(item.RawRender(100)), "\n")
}

// A report's header names the subagent and its model, and its body starts
// in the same column as the header's text rather than indented past it.
func TestSubagentReportAlignsWithHeader(t *testing.T) {
	t.Parallel()
	sty := styles.CharmtonePantera()
	item := NewSubAgentReportItem(&sty, message.SubAgentReport{Label: "bjorn-date-impl", Model: "hyper/glm-5", Output: "All done."})
	lines := renderPlain(t, item)

	require.Contains(t, lines[0], "Subagent Report → Björn date-impl (model=hyper/glm-5)")
	headerText := ansi.StringWidth(lines[0][:strings.Index(lines[0], "Subagent Report")])
	body := lines[2]
	require.Equal(t, headerText, len(body)-len(strings.TrimLeft(body, " ")), "body: %q", body)
}

// A follow-up names its subagent and shows the message as prose, not the
// call's JSON or the delivery receipt.
func TestAgentSendShowsTheMessage(t *testing.T) {
	t.Parallel()
	sty := styles.CharmtonePantera()
	item := NewToolMessageItem(&sty, "msg-1", message.ToolCall{
		ID:       "call-1",
		Name:     agent.AgentSendToolName,
		Input:    `{"label":"betty-date-impl","message":"Please fix the lint."}`,
		Finished: true,
	}, &message.ToolResult{
		ToolCallID: "call-1",
		Content:    `Delivered to "date-impl", which had finished.`,
	}, false, "/tmp")
	out := strings.Join(renderPlain(t, item), "\n")

	require.Contains(t, out, "Message Subagent → Betty date-impl")
	require.Contains(t, out, "Please fix the lint.")
	require.NotContains(t, out, `"label"`)
	require.NotContains(t, out, "Delivered")
}

// The dispatch header shows the model the subagent actually runs on, which
// the dispatch result records even without an override. A call that
// selected no reasoning level names none.
func TestDispatchHeaderShowsRunModel(t *testing.T) {
	t.Parallel()
	sty := styles.CharmtonePantera()
	item := NewToolMessageItem(&sty, "msg-1", message.ToolCall{
		ID:       "call-1",
		Name:     agent.AgentDispatchToolName,
		Input:    `{"prompt":"look","label":"audit"}`,
		Finished: true,
	}, &message.ToolResult{
		ToolCallID: "call-1",
		Content:    `Started subagent "audit".`,
		Metadata:   `{"label":"sasha-audit","run_model":"hyper/glm-5"}`,
	}, false, "/tmp")
	lines := renderPlain(t, item)
	require.Contains(t, lines[0], "Create Subagent → Sasha audit (model=hyper/glm-5)")
	require.NotContains(t, lines[0], "effort")
}

// The dispatch header names the reasoning level the call selected next to
// the model. It shows what the dispatch recorded, not what the call asked
// for: a refused override never ran, so the header claims none.
func TestDispatchHeaderShowsSelectedReasoning(t *testing.T) {
	t.Parallel()
	sty := styles.CharmtonePantera()
	header := func(result *message.ToolResult) string {
		item := NewToolMessageItem(&sty, "msg-1", message.ToolCall{
			ID:       "call-1",
			Name:     agent.AgentDispatchToolName,
			Input:    `{"prompt":"look","label":"audit","reasoning":"high"}`,
			Finished: true,
		}, result, false, "/tmp")
		return renderPlain(t, item)[0]
	}

	started := header(&message.ToolResult{
		ToolCallID: "call-1",
		Content:    `Started subagent "sasha-audit".`,
		Metadata:   `{"label":"sasha-audit","run_model":"hyper/glm-5","reasoning":"high"}`,
	})
	require.Contains(t, started, "Create Subagent → Sasha audit (model=hyper/glm-5, effort=high)")

	refused := header(&message.ToolResult{
		ToolCallID: "call-1",
		Content:    `model "glm-5" takes reasoning low, medium, high`,
		IsError:    true,
	})
	require.Contains(t, refused, "Create Subagent → audit")
	require.NotContains(t, refused, "effort")
	require.NotContains(t, refused, "(model=")
}

// A follow-up that moved its subagent to another reasoning level says so
// where it says the model it moved it to.
func TestAgentSendHeaderShowsSelectedReasoning(t *testing.T) {
	t.Parallel()
	sty := styles.CharmtonePantera()
	item := NewToolMessageItem(&sty, "msg-1", message.ToolCall{
		ID:       "call-1",
		Name:     agent.AgentSendToolName,
		Input:    `{"label":"betty-date-impl","message":"Take another look.","reasoning":"high"}`,
		Finished: true,
	}, &message.ToolResult{
		ToolCallID: "call-1",
		Content:    `Moved "date-impl" to hyper/glm-5 and delivered the message. It will answer in a new report.`,
		Metadata:   `{"label":"betty-date-impl","reopened":true,"run_model":"hyper/glm-5","reasoning":"high"}`,
	}, false, "/tmp")
	require.Contains(t, renderPlain(t, item)[0], "Message Subagent → Betty date-impl (model=hyper/glm-5, effort=high)")
}

// A long model name on a narrow pane is what hid the override's model: the
// shared header drops key=value pairs once they leave under 30 columns.
func TestSubagentHeaderKeepsLongModelOnNarrowPane(t *testing.T) {
	t.Parallel()
	sty := styles.CharmtonePantera()
	h := ansi.Strip(subagentHeader(&sty, ToolStatusSuccess, "Create Subagent", "smoke-override", subagentRun{Model: "anthropic/claude-haiku-4-5-20251001"}, 72, nil))
	require.Contains(t, h, "(model=")
	require.LessOrEqual(t, ansi.StringWidth(h), 72)
}

// The model comes first and is cut rather than dropped. The reasoning
// level follows it whole or cut to a start of its value that still reads,
// and is left out when the width allows less, since "effort=…" says
// nothing. Under minRunWidth the header names the subagent alone.
func TestSubagentHeaderFitsRunToWidth(t *testing.T) {
	t.Parallel()
	sty := styles.CharmtonePantera()
	bare := ansi.Strip(subagentHeader(&sty, ToolStatusSuccess, "Create Subagent", "smoke-override", subagentRun{}, 200, nil))
	// suffix is what the header says after the subagent's name, given room
	// columns for it.
	suffix := func(run subagentRun, room int) string {
		h := subagentHeader(&sty, ToolStatusSuccess, "Create Subagent", "smoke-override", run, ansi.StringWidth(bare)+1+room, nil)
		return strings.TrimPrefix(strings.TrimPrefix(ansi.Strip(h), bare), " ")
	}
	both := subagentRun{Model: "hyper/glm-5", Reasoning: "minimal"}

	for _, tc := range []struct {
		name string
		run  subagentRun
		room int
		want string
	}{
		{"both fit", both, 35, "(model=hyper/glm-5, effort=minimal)"},
		{"effort cut", both, 34, "(model=hyper/glm-5, effort=minima…"},
		{"effort cut to what still reads", both, 32, "(model=hyper/glm-5, effort=mini…"},
		{"effort too cut to read", both, 31, "(model=hyper/glm-5)"},
		{"model cut", subagentRun{Model: "hyper/glm-5"}, 12, "(model=hype…"},
		{"under minRunWidth", both, 11, ""},
		{"effort alone", subagentRun{Reasoning: "minimal"}, 16, "(effort=minimal)"},
		{"effort alone cut", subagentRun{Reasoning: "minimal"}, 13, "(effort=mini…"},
		{"effort alone too cut to read", subagentRun{Reasoning: "minimal"}, 12, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.want, suffix(tc.run, tc.room))
		})
	}
}

// agent_status draws one aligned row per subagent from its metadata.
func TestAgentStatusRendersRows(t *testing.T) {
	t.Parallel()
	sty := styles.CharmtonePantera()
	item := NewToolMessageItem(&sty, "msg-1", message.ToolCall{
		ID: "call-1", Name: agent.AgentStatusToolName, Input: `{}`, Finished: true,
	}, &message.ToolResult{
		ToolCallID: "call-1",
		Content:    "- a: finished",
		Metadata:   `{"agents":[{"label":"betty-a","state":"finished","timing":"5m ago","access":"read","tool_calls":2},{"label":"sasha-long-label","state":"running","timing":"for 1m","access":"write","tool_calls":1}]}`,
	}, false, "/tmp")
	lines := renderPlain(t, item)

	require.NotContains(t, lines[0], "→", "a status of every subagent names no target")
	a, long := lines[2], lines[3]
	require.Contains(t, a, "✓ Betty a")
	require.Contains(t, a, "finished 5m ago · 2 tool calls")
	require.Contains(t, long, "running for 1m · 1 tool call · can write")
	require.Equal(t, strings.Index(a, "finished"), strings.Index(long, "running"), "states line up")
}

// A stopped subagent was stopped on purpose, so it reads as canceled, not failed.
func TestAgentStateIconStoppedIsNotAnError(t *testing.T) {
	t.Parallel()
	sty := styles.CharmtonePantera()
	require.Equal(t, toolIcon(&sty, ToolStatusCanceled), agentStateIcon(&sty, "stopped"))
	require.Equal(t, toolIcon(&sty, ToolStatusError), agentStateIcon(&sty, "failed"))
}

// Markdown output ends with its last line of text, not a painted blank line.
func TestSubagentReportHasNoBlankTail(t *testing.T) {
	t.Parallel()
	sty := styles.CharmtonePantera()
	for _, out := range []string{"Done.\n\nAll good.", "Contents:\n\n```\na\nb\n```"} {
		lines := renderPlain(t, NewSubAgentReportItem(&sty, message.SubAgentReport{Label: "x", Output: out}))
		require.NotEmpty(t, strings.TrimSpace(lines[len(lines)-1]), "%q", out)
	}
}

// A dispatch goes by the label it asked for until its result names the
// subagent, and from then on by that name, which its report shares.
func TestDispatchAdoptsTheNameItWasGiven(t *testing.T) {
	t.Parallel()
	sty := styles.CharmtonePantera()
	item := NewToolMessageItem(&sty, "msg-1", message.ToolCall{
		ID:       "call-1",
		Name:     agent.AgentDispatchToolName,
		Input:    `{"prompt":"look","label":"audit"}`,
		Finished: true,
	}, nil, false, "/tmp")
	dispatch := item.(*AgentToolMessageItem)
	require.Equal(t, "audit", dispatch.DispatchLabel())

	dispatch.SetResult(&message.ToolResult{
		ToolCallID: "call-1",
		Content:    `Started subagent "xochitl-audit".`,
		Metadata:   `{"label":"xochitl-audit"}`,
	})
	require.Equal(t, "xochitl-audit", dispatch.DispatchLabel())
	require.Contains(t, renderPlain(t, dispatch)[0], "Create Subagent → Xóchitl audit")
}

// A busy subagent's item shows only its latest tool calls until expanded,
// so it stays readable and cheap to redraw however much the subagent does.
func TestDispatchCollapsesOlderToolCalls(t *testing.T) {
	t.Parallel()
	sty := styles.CharmtonePantera()
	item := NewToolMessageItem(&sty, "m", message.ToolCall{
		ID: "c", Name: agent.AgentDispatchToolName, Input: `{"prompt":"look","label":"r"}`, Finished: true,
	}, &message.ToolResult{ToolCallID: "c", Metadata: `{"label":"betty-r"}`}, false, "/tmp").(*AgentToolMessageItem)
	for i := range collapsedNestedTools + 5 {
		id := fmt.Sprintf("n%02d", i)
		item.AddNestedTool(NewToolMessageItem(&sty, "m", message.ToolCall{
			ID: id, Name: "view", Input: fmt.Sprintf(`{"file_path":"/tmp/f%02d.go"}`, i), Finished: true,
		}, &message.ToolResult{ToolCallID: id}, false, "/tmp"))
	}

	out := strings.Join(renderPlain(t, item), "\n")
	require.Contains(t, out, "… 5 earlier tool calls")
	require.NotContains(t, out, "f04.go")
	require.Contains(t, out, "f05.go")
	require.Contains(t, out, fmt.Sprintf("f%02d.go", collapsedNestedTools+4))

	item.ToggleExpanded()
	out = strings.Join(renderPlain(t, item), "\n")
	require.NotContains(t, out, "earlier tool calls")
	require.Contains(t, out, "f00.go")
}

// A report's render is cached, but a focus flip still changes the gutter
// and expanding it still shows the full report.
func TestSubagentReportRenderCache(t *testing.T) {
	t.Parallel()
	sty := styles.CharmtonePantera()
	var b strings.Builder
	for i := range 40 {
		fmt.Fprintf(&b, "line %d of the report\n\n", i)
	}
	item := NewSubAgentReportItem(&sty, message.SubAgentReport{Label: "audit", Model: "hyper/glm-5", Output: b.String()}).(*SubAgentReportItem)

	blurred := item.Render(100)
	require.Equal(t, blurred, item.Render(100))
	raw := item.RawRender(98)
	require.Equal(t, raw, item.RawRender(98))

	item.SetFocused(true)
	focused := item.Render(100)
	require.NotEqual(t, blurred, focused)
	require.True(t, strings.HasPrefix(focused, sty.Messages.ToolCallFocused.Render()))
	item.SetFocused(false)
	require.Equal(t, blurred, item.Render(100))

	item.ToggleExpanded()
	expanded := item.Render(100)
	require.Greater(t, strings.Count(expanded, "\n"), strings.Count(blurred, "\n"))
	require.Contains(t, ansi.Strip(expanded), "line 39 of the report")
}

// A job report names the job rather than a subagent, and shows its output
// as the shell printed it rather than as markdown.
func TestJobReportRendersPlainOutput(t *testing.T) {
	t.Parallel()
	sty := styles.CharmtonePantera()
	report := message.SubAgentReport{Job: "07A", Label: "build-it now", Output: "Command: make\nExit code 2\n\n# not a heading"}
	items := ExtractMessageItems(&sty, &message.Message{Role: message.User, Parts: []message.ContentPart{report}}, nil, "")
	require.Len(t, items, 1)
	require.IsType(t, &JobReportItem{}, items[0])
	lines := renderPlain(t, items[0])
	require.Contains(t, lines[0], "Job Report")
	require.Contains(t, lines[0], "build-it now", "the label is not split into a subagent name")
	require.Contains(t, strings.Join(lines, "\n"), "# not a heading")

	title := ansi.Strip(ReportTitle(&sty, report))
	require.Contains(t, title, "Job Report")
	require.Contains(t, title, "build-it now")
}
