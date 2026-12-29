package chat

import (
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/crush/internal/agent"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/list"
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
// the dispatch result records even without an override.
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
}

// A long model name on a narrow pane is what hid the override's model: the
// shared header drops key=value pairs once they leave under 30 columns.
func TestSubagentHeaderKeepsLongModelOnNarrowPane(t *testing.T) {
	t.Parallel()
	sty := styles.CharmtonePantera()
	h := ansi.Strip(subagentHeader(&sty, ToolStatusSuccess, "Create Subagent", "smoke-override", "anthropic/claude-haiku-4-5-20251001", 72, nil))
	require.Contains(t, h, "(model=")
	require.LessOrEqual(t, ansi.StringWidth(h), 72)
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

// A busy subagent's item holds and shows only its latest tool calls until
// expanded, so it stays small however much the subagent does.
func TestDispatchCollapsesOlderToolCalls(t *testing.T) {
	t.Parallel()
	sty := styles.CharmtonePantera()
	call := func(i int, done bool) ToolMessageItem {
		id := fmt.Sprintf("n%02d", i)
		var result *message.ToolResult
		if done {
			result = &message.ToolResult{ToolCallID: id, Content: "output", Metadata: "{}"}
		}
		item := NewToolMessageItem(&sty, "m", message.ToolCall{
			ID: id, Name: "view", Input: fmt.Sprintf(`{"file_path":"/tmp/f%02d.go"}`, i), Finished: true,
		}, result, false, "/tmp")
		item.(Compactable).SetCompact(true)
		return item
	}
	item := NewToolMessageItem(&sty, "m", message.ToolCall{
		ID: "c", Name: agent.AgentDispatchToolName, Input: `{"prompt":"look","label":"r"}`, Finished: true,
	}, &message.ToolResult{ToolCallID: "c", Metadata: `{"label":"betty-r"}`}, false, "/tmp").(*AgentToolMessageItem)
	const total = collapsedNestedTools + 5
	for i := range total {
		item.AddNestedTool(call(i, i != 2))
	}
	render := func() string { return strings.Join(renderPlain(t, item), "\n") }

	out := render()
	require.Contains(t, out, "── + 5 earlier tool calls")
	require.NotContains(t, out, "f04.go")
	require.Contains(t, out, "f05.go")
	require.Contains(t, out, fmt.Sprintf("f%02d.go", total-1))
	require.Len(t, item.NestedTools(), collapsedNestedTools+1, "a call that still runs is held")
	require.True(t, item.DroppedNestedTool("m", "n04"))
	require.False(t, item.DroppedNestedTool("m", "n02"))
	require.False(t, item.MissingNestedTools())

	// Expanded, it lacks the others, and says how many are missing
	// until they are there.
	item.ToggleExpanded()
	require.True(t, item.MissingNestedTools())
	require.Contains(t, render(), "+ 4 earlier tool calls")

	// A call made since the stored ones were read is kept, and a held call
	// wins over its stored version.
	item.AddNestedTool(call(total, false))
	live := item.NestedTools()[0]
	var stored []ToolMessageItem
	for i := range total {
		stored = append(stored, call(i, i != 2))
	}
	item.RestoreNestedTools(stored)
	var ids []string
	for _, tool := range item.NestedTools() {
		ids = append(ids, tool.ID())
	}
	require.Len(t, ids, total+1)
	require.False(t, item.MissingNestedTools())
	require.IsIncreasing(t, ids)
	require.Same(t, live, item.NestedTools()[2])
	out = render()
	require.NotContains(t, out, "earlier tool calls")
	require.Contains(t, out, "f00.go")

	// Collapsing lets go again, and a late restore does not bring them back.
	item.ToggleExpanded()
	require.Len(t, item.NestedTools(), collapsedNestedTools+1)
	item.RestoreNestedTools(stored)
	require.Len(t, item.NestedTools(), collapsedNestedTools+1)
}

// Nested calls show as a header alone, so they hold no output, and dropping
// it must not change what any tool draws.
func TestCompactToolsDrawTheSameWithoutOutput(t *testing.T) {
	t.Parallel()
	sty := styles.CharmtonePantera()
	inputs := map[string]string{
		tools.BashToolName:      `{"command":"ls","description":"List"}`,
		tools.JobOutputToolName: `{"shell_id":"001"}`,
		tools.JobKillToolName:   `{"shell_id":"001"}`,
		tools.TerminalToolName:  `{"action":"read","session_id":"1"}`,
		tools.TodosToolName:     `{"todos":[{"content":"a","status":"pending"}]}`,
		tools.ViewToolName:      `{"file_path":"/tmp/a.go"}`,
		tools.WriteToolName:     `{"file_path":"/tmp/a.go","content":"x"}`,
		tools.EditToolName:      `{"file_path":"/tmp/a.go","old_string":"a","new_string":"b"}`,
		tools.GrepToolName:      `{"pattern":"x"}`,
		tools.GlobToolName:      `{"pattern":"*.go"}`,
		tools.LSToolName:        `{"path":"/tmp"}`,
		tools.FetchToolName:     `{"url":"https://example.com"}`,
		tools.WebFetchToolName:  `{"url":"https://example.com"}`,
		tools.WebSearchToolName: `{"query":"x"}`,
		tools.QuestionToolName:  `{"questions":[]}`,
		agent.AgentToolName:     `{"prompt":"look"}`,
		agent.AgentSendToolName: `{"label":"r","message":"hi"}`,
		"mcp_server_tool":       `{"a":1}`,
		"some_custom_tool":      `{"a":1}`,
	}
	for name, input := range inputs {
		for _, isError := range []bool{false, true} {
			for _, metadata := range []string{"", `{"background":true,"shell_id":"001","description":"d","label":"r"}`} {
				call := message.ToolCall{ID: "c", Name: name, Input: input, Finished: true}
				full := &message.ToolResult{ToolCallID: "c", Name: name, Content: "some\noutput", Metadata: metadata, IsError: isError}
				bare := &message.ToolResult{ToolCallID: "c", Name: name, Metadata: metadata, IsError: isError}
				item := NewToolMessageItem(&sty, "m", call, full, false, "/tmp")
				opts := &ToolRenderOpts{ToolCall: call, Compact: true, Status: baseOf(t, item).computeStatus()}
				r := baseOf(t, item).toolRenderer
				opts.Result = full
				want := r.RenderTool(&sty, 100, opts)
				opts.Result = bare
				require.Equal(t, want, r.RenderTool(&sty, 100, opts), "%s error=%t metadata=%s", name, isError, metadata)
			}
		}
	}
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
}

// base gives tests the item every tool item embeds.
func (t *baseToolMessageItem) base() *baseToolMessageItem { return t }

func baseOf(t *testing.T, item ToolMessageItem) *baseToolMessageItem {
	t.Helper()
	embeds, ok := item.(interface{ base() *baseToolMessageItem })
	require.True(t, ok, "%T embeds no base item", item)
	return embeds.base()
}

// A turn that was canceled while a dispatch it started kept running: the
// call is canceled, has a good result, and its subagent still works.
func TestCanceledDispatchThatStillRunsRenders(t *testing.T) {
	t.Parallel()
	sty := styles.CharmtonePantera()
	for _, name := range []string{agent.AgentDispatchToolName, agent.AgentToolName, tools.AgenticFetchToolName} {
		for _, finished := range []bool{true, false} {
			for _, canceled := range []bool{true, false} {
				for _, result := range []*message.ToolResult{nil, {ToolCallID: "c", Metadata: `{"label":"betty-r"}`}, {ToolCallID: "c", IsError: true}} {
					item := NewToolMessageItem(&sty, "m", message.ToolCall{
						ID: "c", Name: name, Input: `{"prompt":"look","label":"r"}`, Finished: finished,
					}, result, canceled, "/tmp")
					require.NotPanics(t, func() { item.Render(100) }, "%s finished=%t canceled=%t result=%v", name, finished, canceled, result)
				}
			}
		}
	}
}

// Compact calls must really let go of their output, however it arrives.
func TestCompactToolsHoldNoOutput(t *testing.T) {
	t.Parallel()
	sty := styles.CharmtonePantera()
	result := func() *message.ToolResult {
		return &message.ToolResult{ToolCallID: "c", Content: "output", Data: "ZGF0YQ==", Metadata: "{}"}
	}
	first := result()
	item := NewToolMessageItem(&sty, "m", message.ToolCall{ID: "c", Name: "view", Input: `{}`, Finished: true}, first, false, "/tmp")
	requireNoOutput := func() {
		t.Helper()
		got := baseOf(t, item).result
		require.Empty(t, got.Content)
		require.Empty(t, got.Data)
		require.Equal(t, "{}", got.Metadata)
	}
	item.(Compactable).SetCompact(true)
	requireNoOutput()
	require.Equal(t, "output", first.Content, "the caller's result is left alone")
	item.SetResult(result())
	requireNoOutput()

	msgs := []message.Message{{Role: message.Tool, Parts: []message.ContentPart{*result(), message.TextContent{Text: "text"}}}}
	CompactTranscript(msgs)
	require.Equal(t, []message.ContentPart{message.ToolResult{ToolCallID: "c", Metadata: "{}"}}, msgs[0].Parts)
}

// Some providers number their calls afresh in every message.
func TestRepeatedNestedCallIDs(t *testing.T) {
	t.Parallel()
	sty := styles.CharmtonePantera()
	item := NewToolMessageItem(&sty, "m", message.ToolCall{ID: "c", Name: agent.AgentToolName, Input: `{"prompt":"look"}`, Finished: true}, nil, false, "/tmp").(*AgentToolMessageItem)
	for i := range 30 {
		id := fmt.Sprintf("call_%d", i%2)
		item.AddNestedTool(NewToolMessageItem(&sty, fmt.Sprintf("n%d", i/2),
			message.ToolCall{ID: id, Name: "view", Input: `{"file_path":"/tmp/a.go"}`, Finished: true}, &message.ToolResult{ToolCallID: id}, false, "/tmp"))
	}
	require.Contains(t, strings.Join(renderPlain(t, item), "\n"), "+ 20 earlier tool calls")
	require.True(t, item.DroppedNestedTool("n0", "call_0"))
	require.False(t, item.DroppedNestedTool("n14", "call_0"))
}

// Every kind of item lets go of all it rendered.
func TestReleaseRenderHoldsNothing(t *testing.T) {
	t.Parallel()
	sty := styles.CharmtonePantera()
	long := strings.Repeat("see https://example.com and more\n", 200)
	answer := &message.Message{ID: "a", Role: message.Assistant}
	answer.AppendContent(long)
	answer.AddFinishAt(message.FinishReasonEndTurn, "", "", 1)
	user := &message.Message{ID: "u", Role: message.User, Parts: []message.ContentPart{message.TextContent{Text: long}}}
	for name, item := range map[string]MessageItem{
		"assistant": NewAssistantMessageItem(&sty, answer),
		"user":      NewUserMessageItem(&sty, user, newAttachmentRenderer(&sty)),
		"shell":     NewShellItem(&sty, "ls", long, 0),
		"tool":      NewToolMessageItem(&sty, "m", message.ToolCall{ID: "c", Name: "bash", Input: `{"command":"ls"}`, Finished: true}, &message.ToolResult{ToolCallID: "c", Content: long}, false, "/tmp"),
		"report":    NewSubAgentReportItem(&sty, message.SubAgentReport{Label: "r", Output: long}),
	} {
		want := item.Render(100)
		cache := item.(interface{ cache() *cachedMessageItem }).cache()
		item.(list.RenderReleaser).ReleaseRender()
		require.Equal(t, cachedMessageItem{}, *cache, name)
		require.Equal(t, want, item.Render(100), name)
	}
}

// cache gives tests what an item cached.
func (c *cachedMessageItem) cache() *cachedMessageItem { return c }
