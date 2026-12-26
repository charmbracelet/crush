package chat

import (
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

// A call that has not started running says so, instead of looking like a
// call that runs: nothing has run, so it shows no took=, and its dot is not
// the dot of a running call.
func TestQueuedToolSaysItIsWaitingToStart(t *testing.T) {
	t.Parallel()

	sty := styles.CharmtonePantera()
	tc := message.ToolCall{
		ID:          "toolu_2",
		Name:        "bash",
		Input:       `{"command":"make test"}`,
		Finished:    true,
		StartedAtMs: 0,
	}
	item := newBaseToolMessageItem(&sty, tc, nil, &BashToolRenderContext{}, false)
	raw := item.RawRender(120)
	out := ansi.Strip(raw)
	require.Contains(t, out, "Waiting for tool to start...")
	require.NotContains(t, out, "took", "nothing has run")
	require.Contains(t, raw, sty.Tool.IconQueued.Render(), "the dot of a call that has not started")
	require.NotContains(t, raw, sty.Tool.IconPending.Render(), "not the dot of a running call")

	// Once it has a start it is a running call again: the line is gone and
	// the dot is the running one. A run a few seconds in also shows how
	// long it has run.
	tc.StartedAtMs = time.Now().UnixMilli()
	item.SetToolCall(tc)
	raw = item.RawRender(120)
	out = ansi.Strip(raw)
	require.NotContains(t, out, "Waiting for tool to start")
	require.NotContains(t, out, "took", "a run of less than a second shows no duration")
	require.Contains(t, raw, sty.Tool.IconPending.Render(), "the dot of a running call")
	require.NotContains(t, raw, sty.Tool.IconQueued.Render())

	tc.StartedAtMs = time.Now().Add(-3 * time.Second).UnixMilli()
	item.SetToolCall(tc)
	out = ansi.Strip(item.RawRender(120))
	require.Regexp(t, `took=[23]s`, out, "a run of a few seconds shows its duration")
	require.NotContains(t, out, "Waiting for tool to start")
}

// Only a call that is waiting to run says so. One waiting for the person
// and one that was canceled first have their own lines.
func TestOnlyARunningCallCanWaitToStart(t *testing.T) {
	t.Parallel()

	sty := styles.CharmtonePantera()
	tc := message.ToolCall{
		ID:       "toolu_2",
		Name:     "bash",
		Input:    `{"command":"make test"}`,
		Finished: true,
	}
	item := newBaseToolMessageItem(&sty, tc, nil, &BashToolRenderContext{}, false)

	item.SetStatus(ToolStatusAwaitingPermission)
	out := ansi.Strip(item.RawRender(120))
	require.Contains(t, out, "Requesting permission...")
	require.NotContains(t, out, "Waiting for tool to start")

	item.SetStatus(ToolStatusCanceled)
	out = ansi.Strip(item.RawRender(120))
	require.Contains(t, out, "Canceled.")
	require.NotContains(t, out, "Waiting for tool to start")
}

// Output is proof of a start: a call that streams some is running, even
// when its start was never recorded.
func TestToolWithOutputIsNotQueued(t *testing.T) {
	t.Parallel()

	sty := styles.CharmtonePantera()
	tc := message.ToolCall{ID: "toolu_2", Name: "bash", Input: `{"command":"make test"}`, Finished: true}
	item := NewBashToolMessageItem(&sty, tc, nil, false, "")
	require.True(t, item.(LiveOutputItem).SetLiveOutput("compiling"))

	out := ansi.Strip(item.RawRender(120))
	require.Contains(t, out, "compiling")
	require.NotContains(t, out, "Waiting for tool to start")
}

// A call the provider runs itself never gets a local start and is running
// all the same.
func TestProviderRunToolIsNotQueued(t *testing.T) {
	t.Parallel()

	sty := styles.CharmtonePantera()
	tc := message.ToolCall{
		ID: "toolu_3", Name: "web_search", Input: `{"query":"crush"}`, Finished: true, ProviderExecuted: true,
	}
	item := newBaseToolMessageItem(&sty, tc, nil, &GenericToolRenderContext{}, false)
	raw := item.RawRender(120)
	require.NotContains(t, ansi.Strip(raw), "Waiting for tool to start")
	require.Contains(t, raw, sty.Tool.IconPending.Render())
	require.NotContains(t, raw, sty.Tool.IconQueued.Render())
}
