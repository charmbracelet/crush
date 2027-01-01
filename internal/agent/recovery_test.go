package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/stretchr/testify/require"
)

func metaJSON(t *testing.T, v any) string {
	t.Helper()
	data, err := json.Marshal(v)
	require.NoError(t, err)
	return string(data)
}

func startedDispatch(t *testing.T, callID, label, instance string) message.ToolResult {
	t.Helper()
	return message.ToolResult{
		ToolCallID: callID, Name: AgentDispatchToolName, Content: "started",
		Metadata: metaJSON(t, AgentDispatchResponseMetadata{Label: label, Instance: instance}),
	}
}

func startedJob(t *testing.T, callID, id, instance string) message.ToolResult {
	t.Helper()
	return message.ToolResult{
		ToolCallID: callID, Name: tools.BashToolName, Content: "started",
		Metadata: metaJSON(t, tools.BashResponseMetadata{Background: true, ShellID: id, Instance: instance}),
	}
}

func bashCall(callID, command string) message.ToolCall {
	return message.ToolCall{ID: callID, Name: tools.BashToolName, Input: `{"command":"` + command + `"}`, Finished: true}
}

func idle(string, string) bool { return false }

func TestInterrupted(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	live := NewInstance(dir)
	t.Cleanup(live.Release)
	other := live.ID
	require.NotEmpty(t, other)

	msgs := []message.Message{
		{ID: "m1", Role: message.Assistant, Parts: []message.ContentPart{
			dispatchCall(t, "c1", "cut-off", ""),
			dispatchCall(t, "c2", "elsewhere", ""),
			dispatchCall(t, "c3", "reported", ""),
			dispatchCall(t, "c4", "old", ""),
			bashCall("b1", "go test ./..."),
			bashCall("b2", "npm run dev"),
			bashCall("b3", "make"),
			bashCall("b4", "sleep 1"),
		}},
		{ID: "m2", Role: message.Tool, Parts: []message.ContentPart{
			startedDispatch(t, "c1", "cut-off", "gone"),
			startedDispatch(t, "c2", "elsewhere", other),
			startedDispatch(t, "c3", "reported", "gone"),
			startedDispatch(t, "c4", "old", ""),
			startedJob(t, "b1", "001", "gone"),
			startedJob(t, "b2", "002", other),
			startedJob(t, "b3", "003", "gone"),
			startedJob(t, "b4", "004", ""),
		}},
		{ID: "m3", Role: message.User, Parts: []message.ContentPart{
			message.SubAgentReport{Label: "reported", Output: "all good"},
			message.SubAgentReport{Label: "make", Output: "ok", Job: "003"},
		}},
	}
	work := Interrupted(msgs, dir, idle)
	require.Equal(t, []message.InterruptedWork{
		{Label: "cut-off", Resumable: true},
		{Label: "old"},
		{Label: "go test ./...", Job: "001", Command: "go test ./...", Instance: "gone"},
	}, work, "work in another window and jobs from before this was recorded are left alone")

	// The prompt that picks the work up settles all of it but what resumed.
	msgs = append(msgs, message.Message{ID: "m4", Role: message.User, Parts: []message.ContentPart{
		message.TextContent{Text: "go on", Recovery: &message.Recovery{Items: work, Instance: other}},
	}})
	require.Empty(t, Interrupted(msgs, dir, idle))
	records := dispatchHistory(msgs)
	require.True(t, records.byLabel["cut-off"].Open)
	require.False(t, records.byLabel["old"].Open)
	require.True(t, records.byLabel["old"].Interrupted)

	// Closing again cuts the resumed subagent off again.
	live.Release()
	again := Interrupted(msgs, dir, idle)
	require.Equal(t, "cut-off", again[0].Label)
	require.True(t, again[0].Resumable)
}

func TestInstanceLockEndsWithTheInstance(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	i := NewInstance(dir)
	require.Equal(t, []string{i.ID}, liveInstances(dir))
	i.Release()
	i.Release()
	require.Empty(t, liveInstances(dir))
}

// A job of another window keeps its ID apart from this one's.
func TestJobsOfTwoInstancesShareIDs(t *testing.T) {
	t.Parallel()
	msgs := []message.Message{
		{Role: message.Assistant, Parts: []message.ContentPart{bashCall("a", "first"), bashCall("b", "second")}},
		{Role: message.Tool, Parts: []message.ContentPart{startedJob(t, "a", "001", "A"), startedJob(t, "b", "001", "B")}},
		{Role: message.User, Parts: []message.ContentPart{message.SubAgentReport{Job: "001", Instance: "A"}}},
	}
	open := openJobs(msgs)
	require.Len(t, open, 1)
	require.Equal(t, "second", open[0].Command)
}

// recoveryFixture is a session whose instance "gone" ran a subagent and a
// job, and a coordinator that comes after it.
func recoveryFixture(t *testing.T, instance, access string) (*coordinator, fakeEnv, string) {
	t.Helper()
	c, env := newOverrideTestCoordinator(t)
	c.interactive = true
	c.cfg.Config().Options.DataDirectory = t.TempDir()
	me := NewInstance(c.cfg.Config().Options.DataDirectory)
	t.Cleanup(me.Release)
	c.instance = me.ID
	parent, err := env.sessions.Create(t.Context(), "parent")
	require.NoError(t, err)
	call, err := env.messages.Create(t.Context(), parent.ID, message.CreateMessageParams{
		Role:  message.Assistant,
		Parts: []message.ContentPart{dispatchCall(t, "c1", "cut-off", access), bashCall("b1", "deploy")},
	})
	require.NoError(t, err)
	_, err = env.messages.Create(t.Context(), parent.ID, message.CreateMessageParams{
		Role:  message.Tool,
		Parts: []message.ContentPart{startedDispatch(t, "c1", "cut-off", instance), startedJob(t, "b1", "001", instance)},
	})
	require.NoError(t, err)
	_, err = env.sessions.CreateTaskSession(t.Context(), env.sessions.CreateAgentToolSessionID(call.ID, "c1"), parent.ID, "Subagent")
	require.NoError(t, err)
	return c, env, parent.ID
}

// planned returns what a prompt would do with cut-off work, storing nothing.
func planned(t *testing.T, c *coordinator, agentName, sessionID string) (got *message.Recovery) {
	t.Helper()
	stop := errors.New("not stored")
	err := c.storeWithRecovery(t.Context(), agentName, sessionID, func(recovery *message.Recovery) error {
		got = recovery
		return stop
	})
	require.ErrorIs(t, err, stop)
	require.Zero(t, c.dispatched.Len(), "nothing is registered unless the prompt is stored")
	return got
}

func TestOnePromptPicksTheWorkUp(t *testing.T) {
	t.Parallel()
	c, env, parent := recoveryFixture(t, "gone", "write")
	agent := testSessionAgent(env, &finishStreamModel{text: "ok"}, &finishStreamModel{text: "title"}, "system")
	_, err := agent.Run(t.Context(), SessionAgentCall{
		SessionID: parent, Prompt: "go on",
		storePrompt: func(ctx context.Context, store func(*message.Recovery) error) error {
			return c.storeWithRecovery(ctx, config.AgentPlan, parent, store)
		},
	})
	require.NoError(t, err)
	msgs, err := env.messages.List(t.Context(), parent)
	require.NoError(t, err)
	i := slices.IndexFunc(msgs, func(m message.Message) bool { return m.Recovery() != nil })
	require.GreaterOrEqual(t, i, 0)
	require.Equal(t, "go on", msgs[i].Content().Text)
	require.Contains(t, msgs[i].Content().Context, "Stopped subagents, which will not report: cut-off", "plan mode resumes nothing that can write")
	require.Contains(t, msgs[i].Content().Context, "job 001: deploy")
	require.Nil(t, planned(t, c, config.AgentCoder, parent))
}

// Work can be started and cut off between two prompts of this window.
func TestRecoveryLooksAgainForEachPrompt(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	other := NewInstance(dir)
	c, _, parent := recoveryFixture(t, other.ID, "")
	c.cfg.Config().Options.DataDirectory = dir
	require.Nil(t, planned(t, c, config.AgentCoder, parent))
	other.Release()
	require.NotNil(t, planned(t, c, config.AgentCoder, parent))
}

func TestTwoWindowsDoNotBothRecover(t *testing.T) {
	t.Parallel()
	c, _, parent := recoveryFixture(t, "gone", "")
	stop := errors.New("not stored")
	err := c.storeWithRecovery(t.Context(), config.AgentCoder, parent, func(recovery *message.Recovery) error {
		require.NotNil(t, recovery)
		require.Nil(t, planned(t, c, config.AgentCoder, parent), "the first has yet to store its prompt")
		return stop
	})
	require.ErrorIs(t, err, stop)
}

func TestRecoveryNeedsAnInstance(t *testing.T) {
	t.Parallel()
	c, _, parent := recoveryFixture(t, "gone", "")
	c.instance = ""
	require.Nil(t, planned(t, c, config.AgentCoder, parent))
}

func TestPlanModeResumesOnlyReaders(t *testing.T) {
	t.Parallel()
	c, _, parent := recoveryFixture(t, "gone", "write")
	require.False(t, planned(t, c, config.AgentPlan, parent).Items[0].Resumable)
	require.True(t, planned(t, c, config.AgentCoder, parent).Items[0].Resumable)
}

func TestSubagentOfAnotherWindowIsLeftAlone(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	other := NewInstance(dir)
	c, env, parent := recoveryFixture(t, other.ID, "")
	c.cfg.Config().Options.DataDirectory = dir
	_, err := c.rehydrateDispatch(t.Context(), parent, "cut-off")
	require.ErrorContains(t, err, "another Crush window")
	msgs, err := env.messages.List(t.Context(), parent)
	require.NoError(t, err)
	record := dispatchHistory(msgs).byLabel["cut-off"]
	require.Equal(t, SubagentRunning, c.summarizeDispatch(parent, record, subAgentProgress{}).State)
	other.Release()
	_, err = c.rehydrateDispatch(t.Context(), parent, "cut-off")
	require.NoError(t, err)
}

// A script's prompt on a shared server leaves the work to a person.
func TestHeadlessPromptDoesNotRecover(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"id":"1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
	}))
	t.Cleanup(srv.Close)
	c, env := newProviderCoordinator(t, srv.URL)
	c.interactive = true
	c.cfg.Config().Options.DataDirectory = t.TempDir()
	me := NewInstance(c.cfg.Config().Options.DataDirectory)
	t.Cleanup(me.Release)
	c.instance = me.ID
	sess, err := env.sessions.Create(t.Context(), "parent")
	require.NoError(t, err)
	for role, part := range map[message.MessageRole]message.ContentPart{
		message.Assistant: bashCall("b1", "deploy"),
		message.Tool:      startedJob(t, "b1", "001", "gone"),
	} {
		_, err = env.messages.Create(t.Context(), sess.ID, message.CreateMessageParams{Role: role, Parts: []message.ContentPart{part}})
		require.NoError(t, err)
	}
	recovered := func() bool {
		msgs, err := env.messages.List(t.Context(), sess.ID)
		require.NoError(t, err)
		return slices.ContainsFunc(msgs, func(m message.Message) bool { return m.Recovery() != nil })
	}
	_, err = c.Run(message.WithHeadless(t.Context()), sess.ID, "script")
	require.NoError(t, err)
	require.False(t, recovered())
	_, err = c.Run(t.Context(), sess.ID, "person")
	require.NoError(t, err)
	require.True(t, recovered())
}

// Resuming runs the child again with its history and reports to the parent.
func TestResumedSubAgentReports(t *testing.T) {
	t.Parallel()
	c, env, parent := recoveryFixture(t, "gone", "")
	large := c.mainModels().Large
	model := Model{Model: &finishStreamModel{text: "found it"}, CatwalkCfg: large.CatwalkCfg, ModelCfg: large.ModelCfg}
	runner := NewSessionAgent(SessionAgentOptions{
		MCP: mcp.NewManager(nil), Cfg: c.cfg, Models: fixedModels(model, model),
		Sessions: env.sessions, Messages: env.messages, IsSubAgent: true,
	})
	c.mainAgent = testSessionAgent(env, &finishStreamModel{text: "thanks"}, &finishStreamModel{text: "title"}, "system")
	msgs, err := env.messages.List(t.Context(), parent)
	require.NoError(t, err)
	child := env.sessions.CreateAgentToolSessionID(msgs[0].ID, "c1")
	err = c.storeWithRecovery(t.Context(), config.AgentCoder, parent, func(recovery *message.Recovery) error {
		require.True(t, recovery.Items[0].Resumable)
		// Stands in for the real model.
		c.dispatched.Set(dispatchKey(parent, "cut-off"), newDispatchedAgent("cut-off", accessRead, child, parent, runner))
		_, err := env.messages.Create(t.Context(), parent, message.CreateMessageParams{
			Role: message.User, Parts: []message.ContentPart{message.TextContent{Text: "go on", Recovery: recovery}},
		})
		return err
	})
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		msgs, err := env.messages.List(t.Context(), child)
		return err == nil && len(msgs) > 0 && msgs[0].Content().Text == resumePrompt
	}, 5*time.Second, 10*time.Millisecond, "the child is told to go on")
	require.Eventually(t, func() bool {
		msgs, err := env.messages.List(t.Context(), parent)
		return err == nil && slices.ContainsFunc(msgs, func(m message.Message) bool {
			reports := m.DispatchReports()
			return len(reports) == 1 && reports[0].Output == "found it"
		})
	}, 5*time.Second, 10*time.Millisecond, "the parent gets the report")
}

func TestFinishedJobsAreNotInterrupted(t *testing.T) {
	t.Parallel()
	for name, result := range map[string]message.ToolResult{
		"killed": {Name: tools.JobKillToolName, Metadata: metaJSON(t, tools.JobKillResponseMetadata{ShellID: "001", Instance: "A"})},
		"slow":   {Name: tools.JobKillToolName, IsError: true, Metadata: metaJSON(t, tools.JobKillResponseMetadata{ShellID: "001", Instance: "A"})},
		"read":   {Name: tools.JobOutputToolName, Metadata: metaJSON(t, tools.JobOutputResponseMetadata{ShellID: "001", Instance: "A", Done: true})},
	} {
		msgs := []message.Message{
			{Role: message.Assistant, Parts: []message.ContentPart{bashCall("a", "x")}},
			{Role: message.Tool, Parts: []message.ContentPart{startedJob(t, "a", "001", "A")}},
			{Role: message.Tool, Parts: []message.ContentPart{result}},
		}
		require.Len(t, openJobs(msgs[:2]), 1)
		require.Empty(t, openJobs(msgs), name)
	}
}

// Some providers repeat tool call IDs across messages.
func TestSubAgentsWithTheSameCallIDBothResume(t *testing.T) {
	t.Parallel()
	c, env, parent := recoveryFixture(t, "gone", "")
	call, err := env.messages.Create(t.Context(), parent, message.CreateMessageParams{
		Role: message.Assistant, Parts: []message.ContentPart{dispatchCall(t, "c1", "second", "")},
	})
	require.NoError(t, err)
	_, err = env.messages.Create(t.Context(), parent, message.CreateMessageParams{
		Role: message.Tool, Parts: []message.ContentPart{startedDispatch(t, "c1", "second", "gone")},
	})
	require.NoError(t, err)
	_, err = env.sessions.CreateTaskSession(t.Context(), env.sessions.CreateAgentToolSessionID(call.ID, "c1"), parent, "Subagent")
	require.NoError(t, err)
	records, err := c.claimCutOff(t.Context(), config.AgentCoder, parent, func(*message.Recovery) error { return nil })
	require.NoError(t, err)
	require.Len(t, records, 2)
	children := map[string]bool{}
	for _, record := range records {
		entry, err := c.rebuildDispatch(t.Context(), parent, record)
		require.NoError(t, err)
		children[entry.SessionID] = true
	}
	require.Len(t, children, 2)
}

// The prompt says that a subagent resumes, so the same turn must hear that it
// did not.
func TestFailedResumeReachesTheTurnThatPromisedIt(t *testing.T) {
	var mu sync.Mutex
	var requests []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		requests = append(requests, string(body))
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"id":"1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
	}))
	t.Cleanup(srv.Close)
	c, env := newProviderCoordinator(t, srv.URL)
	c.interactive = true
	c.cfg.Config().Options.DataDirectory = t.TempDir()
	me := NewInstance(c.cfg.Config().Options.DataDirectory)
	t.Cleanup(me.Release)
	c.instance = me.ID
	sess, err := env.sessions.Create(t.Context(), "parent")
	require.NoError(t, err)
	// Its child session was never made, so it cannot be rebuilt.
	_, err = env.messages.Create(t.Context(), sess.ID, message.CreateMessageParams{
		Role: message.Assistant, Parts: []message.ContentPart{dispatchCall(t, "c1", "cut-off", "")},
	})
	require.NoError(t, err)
	_, err = env.messages.Create(t.Context(), sess.ID, message.CreateMessageParams{
		Role: message.Tool, Parts: []message.ContentPart{startedDispatch(t, "c1", "cut-off", "gone")},
	})
	require.NoError(t, err)

	_, err = c.Run(t.Context(), sess.ID, "go on")
	require.NoError(t, err)
	require.True(t, c.dispatchRuns.wait(10*time.Second))
	mu.Lock()
	defer mu.Unlock()
	require.True(t, slices.ContainsFunc(requests, func(r string) bool {
		return strings.Contains(r, "go on") && strings.Contains(r, "Could not resume this subagent")
	}), "the model is told")
}

// Another run in this window may have had the same label.
func TestResumeIsNotTakenOverByTheSameLabel(t *testing.T) {
	t.Parallel()
	c, env, parent := recoveryFixture(t, "gone", "")
	key := dispatchKey(parent, "cut-off")
	older := newDispatchedAgent("cut-off", accessRead, "older-child", parent, c.mainAgent)
	c.dispatched.Set(key, older)
	msgs, err := env.messages.List(t.Context(), parent)
	require.NoError(t, err)
	child := env.sessions.CreateAgentToolSessionID(msgs[0].ID, "c1")

	entry, err := c.rehydrateDispatch(t.Context(), parent, "cut-off")
	require.NoError(t, err)
	require.Equal(t, child, entry.SessionID)
	c.dispatched.Set(key, older)
	require.True(t, c.reopen(entry, resumePrompt, nil))
	current, ok := c.dispatched.Get(key)
	require.True(t, ok)
	require.Equal(t, child, current.SessionID)
	current.stop(stopForShutdown)
	require.True(t, current.awaitSettled(10*time.Second))
}

// A subagent that finished here can have been reopened in another window.
func TestFinishedSubAgentReopenedElsewhereIsLeftAlone(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	other := NewInstance(dir)
	t.Cleanup(other.Release)
	c, env, parent := recoveryFixture(t, other.ID, "")
	c.cfg.Config().Options.DataDirectory = dir
	msgs, err := env.messages.List(t.Context(), parent)
	require.NoError(t, err)
	record := dispatchHistory(msgs).byLabel["cut-off"]
	c.dispatched.Set(dispatchKey(parent, "cut-off"), newDispatchedAgent("cut-off", accessRead, env.sessions.CreateAgentToolSessionID(msgs[0].ID, "c1"), parent, nil))
	require.Equal(t, SubagentRunning, c.summarizeDispatch(parent, record, subAgentProgress{}).State)
	ctx := context.WithValue(t.Context(), tools.SessionIDContextKey, parent)
	resp, err := c.agentSendTool(config.AgentCoder).Run(ctx, fantasy.ToolCall{ID: "s1", Name: AgentSendToolName, Input: `{"label":"cut-off","message":"hi"}`})
	require.NoError(t, err)
	require.True(t, resp.IsError)
	require.Contains(t, resp.Content, "another Crush window")
	resp, err = c.agentStopTool().Run(ctx, fantasy.ToolCall{ID: "s2", Name: AgentStopToolName, Input: `{"label":"cut-off"}`})
	require.NoError(t, err)
	require.Contains(t, resp.Content, "another Crush window")
}
