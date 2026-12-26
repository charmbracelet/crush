package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"iter"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"charm.land/catwalk/v3/pkg/catwalk"
	"charm.land/fantasy/v2"
	"github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/compaction"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/stretchr/testify/require"
)

// recordingModel is a fantasy.Model that keeps a rendering of every call it
// receives, so tests can assert on what actually reached the model.
type recordingModel struct {
	calls     []string
	sent      []*fantasy.Request
	maxOutput []int
	text      string
	fail      error
}

func (m *recordingModel) Stream(ctx context.Context, req *fantasy.Request) iter.Seq2[fantasy.Event, error] {
	if m.fail != nil {
		return func(yield func(fantasy.Event, error) bool) {
			yield(fantasy.Event{}, m.fail)
		}
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(req); err != nil {
		panic("render request: " + err.Error())
	}
	m.calls = append(m.calls, buf.String())
	m.sent = append(m.sent, req)
	m.maxOutput = append(m.maxOutput, req.MaxTokens)
	return textTurn(m.text).Seq(ctx, "", "", 0)
}

// derefMaxTokens reports 0 when the caller left max_tokens to the provider.
func derefMaxTokens(tokens *int64) int64 {
	if tokens == nil {
		return 0
	}
	return *tokens
}

// seedSizedTurns creates turns user/assistant pairs whose text is about the
// given number of context tokens each.
func seedSizedTurns(t *testing.T, env fakeEnv, sessionID string, turns, tokensPerMessage int) {
	t.Helper()

	body := strings.Repeat("x", tokensPerMessage*4)
	for i := range turns {
		for _, role := range []message.MessageRole{message.User, message.Assistant} {
			_, err := env.messages.Create(t.Context(), sessionID, message.CreateMessageParams{
				Role:  role,
				Parts: []message.ContentPart{message.TextContent{Text: fmt.Sprintf("%s turn %d %s", role, i, body)}},
			})
			require.NoError(t, err)
		}
	}
}

func TestSummarizeKeepsRecentTurnsVerbatim(t *testing.T) {
	env := testEnv(t)
	model := &recordingModel{text: "the new checkpoint"}
	sa := testSessionAgent(env, model, nil, "test prompt").(*sessionAgent)
	ctx := t.Context()

	sess, err := env.sessions.Create(ctx, "test")
	require.NoError(t, err)
	// Eight turns well past the retained-tail budget.
	seedSizedTurns(t, env, sess.ID, 8, 5_000)

	require.NoError(t, sa.Summarize(ctx, sess.ID, sa.Model(), "", ProviderOptions{}, nil))

	updated, err := env.sessions.Get(ctx, sess.ID)
	require.NoError(t, err)
	require.NotEmpty(t, updated.SummaryMessageID)
	require.NotEmpty(t, updated.SummaryCutMessageID, "the checkpoint must record where the retained tail starts")
	require.Positive(t, updated.PromptTokens, "a compacted session does not start from an empty context")

	require.Len(t, model.calls, 1)
	require.Equal(t, int(compaction.MaxCheckpointTokens), model.maxOutput[0],
		"the checkpoint request must not inherit an unbounded provider default")
	require.NotContains(t, model.calls[0], "turn 7", "the retained tail must not be re-sent to be summarized")
	require.Contains(t, model.calls[0], "turn 0", "the replaced region is what the checkpoint is built from")
	require.NotContains(t, model.calls[0], "todo list is currently empty",
		"the summarizer has no tools, so the todo reminder must not reach it")

	view, err := sa.getSessionMessages(ctx, updated)
	require.NoError(t, err)
	require.True(t, view[0].IsSummaryMessage)
	require.Equal(t, message.User, view[0].Role)
	require.Contains(t, view[0].Content().Text, "the new checkpoint")
	require.Contains(t, view[0].Content().Text, `<compaction_info replaced_messages=`)
	require.NotContains(t, view[0].Content().Text, "Full text of the replaced region",
		"no pointer is promised when no transcript was written")

	// The most recent turn is present character for character, not described.
	last := view[len(view)-1]
	require.Equal(t, message.Assistant, last.Role)
	require.Contains(t, last.Content().Text, "assistant turn 7 "+strings.Repeat("x", 4))
}

func TestSummarizeMergesThePreviousCheckpoint(t *testing.T) {
	env := testEnv(t)
	model := &recordingModel{text: "checkpoint one"}
	sa := testSessionAgent(env, model, nil, "test prompt").(*sessionAgent)
	ctx := t.Context()

	sess, err := env.sessions.Create(ctx, "test")
	require.NoError(t, err)
	seedSizedTurns(t, env, sess.ID, 8, 5_000)
	require.NoError(t, sa.Summarize(ctx, sess.ID, sa.Model(), "", ProviderOptions{}, nil))

	// Grow the session and compact again.
	seedSizedTurns(t, env, sess.ID, 2, 5_000)
	model.text = "checkpoint two"
	require.NoError(t, sa.Summarize(ctx, sess.ID, sa.Model(), "", ProviderOptions{}, nil))

	require.Len(t, model.calls, 2)
	require.Contains(t, model.calls[1], "<previous_checkpoint>",
		"an existing checkpoint is merged, not compressed a second time")
	require.Contains(t, model.calls[1], "checkpoint one")
	require.NotContains(t, model.calls[1], "<compaction_info",
		"generated bookkeeping is not fed back to the model as prose")
}

func TestSummarizeOnAnEmptySessionDoesNothing(t *testing.T) {
	env := testEnv(t)
	model := &recordingModel{text: "should never run"}
	sa := testSessionAgent(env, model, nil, "test prompt").(*sessionAgent)
	ctx := t.Context()

	sess, err := env.sessions.Create(ctx, "test")
	require.NoError(t, err)

	require.NoError(t, sa.Summarize(ctx, sess.ID, sa.Model(), "", ProviderOptions{}, nil))
	require.Empty(t, model.calls)

	updated, err := env.sessions.Get(ctx, sess.ID)
	require.NoError(t, err)
	require.Empty(t, updated.SummaryMessageID)
	require.Empty(t, updated.SummaryCutMessageID)
}

func TestCompactionTranscriptDirFollowsTheDataDirectory(t *testing.T) {
	env := testEnv(t)
	sa := testSessionAgent(env, nil, nil, "test prompt").(*sessionAgent)

	// Tests build the agent without a config store, which means nowhere to
	// keep displaced transcript.
	require.Empty(t, sa.compactionTranscriptDir())
	require.Equal(t, filepath.Join("/data", "compaction"), compaction.TranscriptDir("/data"))
	require.Empty(t, compaction.TranscriptDir(""))
}

func TestSummarizeAppliesUserInstructions(t *testing.T) {
	env := testEnv(t)
	model := &recordingModel{text: "the checkpoint"}
	sa := testSessionAgent(env, model, nil, "test prompt").(*sessionAgent)
	ctx := t.Context()

	sess, err := env.sessions.Create(ctx, "test")
	require.NoError(t, err)
	seedSizedTurns(t, env, sess.ID, 8, 5_000)

	require.NoError(t, sa.Summarize(ctx, sess.ID, sa.Model(), "focus on the failing tests", ProviderOptions{}, nil))

	require.Len(t, model.calls, 1)
	require.Contains(t, model.calls[0], "<instructions>")
	require.Contains(t, model.calls[0], "focus on the failing tests")
	require.NotContains(t, model.calls[0], "<previous_checkpoint>", "there is no checkpoint to merge yet")
}

// seedToolTurn creates one user turn whose tool call returns a blob of roughly
// tokens tokens, so pruning has something stale enough to be worth removing.
func seedToolTurn(t *testing.T, env fakeEnv, sessionID, label string, tokens int) {
	t.Helper()
	ctx := t.Context()
	call := "call-" + label

	_, err := env.messages.Create(ctx, sessionID, message.CreateMessageParams{
		Role:  message.User,
		Parts: []message.ContentPart{message.TextContent{Text: "read " + label}},
	})
	require.NoError(t, err)
	_, err = env.messages.Create(ctx, sessionID, message.CreateMessageParams{
		Role:  message.Assistant,
		Parts: []message.ContentPart{message.ToolCall{ID: call, Name: "view"}},
	})
	require.NoError(t, err)
	_, err = env.messages.Create(ctx, sessionID, message.CreateMessageParams{
		Role: message.Tool,
		Parts: []message.ContentPart{message.ToolResult{
			ToolCallID: call, Name: "view", Content: strings.Repeat("o", tokens*4),
		}},
	})
	require.NoError(t, err)
}

// TestSummarizeKeepsFullTextWhenItFits is half the design: a checkpoint is the
// last moment the text is in hand, so a region that still fits the request is
// summarized whole rather than from skeletons.
func TestSummarizeKeepsFullTextWhenItFits(t *testing.T) {
	env := testEnv(t)
	model := &recordingModel{text: "the checkpoint"}
	sa := testSessionAgent(env, model, nil, "test prompt").(*sessionAgent)
	ctx := t.Context()
	sess, err := env.sessions.Create(ctx, "test")
	require.NoError(t, err)

	seedToolTurn(t, env, sess.ID, "old", 60_000)
	seedSizedTurns(t, env, sess.ID, 2, 10)

	require.NoError(t, sa.Summarize(ctx, sess.ID, sa.Model(), "", ProviderOptions{}, nil))
	require.Len(t, model.calls, 1)
	require.Contains(t, model.calls[0], strings.Repeat("o", 4_000))
	require.NotContains(t, model.calls[0], "[tool output pruned:")
}

// TestSummarizeFallsBackToTheSentView covers the other half: a region no
// request can carry is truncated by some providers rather than rejected, which
// would write a checkpoint that never saw most of what it replaced. Pruning at
// least keeps the request honest about what is missing.
func TestSummarizeFallsBackToTheSentView(t *testing.T) {
	env := testEnv(t)
	model := &recordingModel{text: "the checkpoint"}
	sa := testSessionAgent(env, model, nil, "test prompt").(*sessionAgent)
	ctx := t.Context()
	sess, err := env.sessions.Create(ctx, "test")
	require.NoError(t, err)

	seedToolTurn(t, env, sess.ID, "ancient", 300_000)
	seedSizedTurns(t, env, sess.ID, 2, 10)

	require.NoError(t, sa.Summarize(ctx, sess.ID, sa.Model(), "", ProviderOptions{}, nil))
	require.Len(t, model.calls, 1)
	require.Contains(t, model.calls[0], "[tool output pruned: view")
	require.NotContains(t, model.calls[0], strings.Repeat("o", 4_000))
}

func TestBuildSummaryPromptOrdersItsSections(t *testing.T) {
	t.Parallel()

	out := buildSummaryPrompt(
		[]session.Todo{{Content: "ship it", Status: session.TodoStatusPending}},
		"focus on the failing tests",
		"earlier work",
		"/data/compaction/sess/1-checkpoint.txt",
		"",
	)

	instructions := strings.Index(out, "<instructions>")
	previous := strings.Index(out, "<previous_checkpoint>")
	todos := strings.Index(out, "## Current Todo List")
	pointer := strings.Index(out, "/data/compaction/sess/1-checkpoint.txt")
	require.Less(t, instructions, previous, "the user's emphasis leads")
	require.Less(t, previous, todos, "the merged checkpoint precedes the task list")
	require.Less(t, todos, pointer, "the recovery pointer is last")
	require.Contains(t, out, "ship it")

	// Every block is optional and independent.
	bare := buildSummaryPrompt(nil, "", "", "", "")
	require.NotContains(t, bare, "<instructions>")
	require.NotContains(t, bare, "<previous_checkpoint>")
	require.NotContains(t, bare, "Current Todo List")
	require.Equal(t, "Write the checkpoint for the conversation above.", bare)
}

// A region too large for the request is summarized from its pruned view, but
// the transcript the checkpoint points to keeps the output pruning hid: that
// is where the checkpoint sends the model to look it up.
func TestSummarizeKeepsPrunedOutputInTheTranscript(t *testing.T) {
	env := testEnv(t)
	model := &recordingModel{text: "the checkpoint"}
	dataDir := t.TempDir()
	small := Model{Model: model, CatwalkCfg: catwalk.Model{ContextWindow: 40_000, DefaultMaxTokens: 4_000}}
	sa := NewSessionAgent(SessionAgentOptions{
		MCP:      mcp.NewManager(nil),
		Models:   fixedModels(small, small),
		Sessions: env.sessions,
		Messages: env.messages,
		Cfg: config.NewTestStore(&config.Config{
			Options:   &config.Options{DataDirectory: dataDir},
			Providers: csync.NewMap[string, config.ProviderConfig](),
		}),
	}).(*sessionAgent)
	ctx := t.Context()

	sess, err := env.sessions.Create(ctx, "test")
	require.NoError(t, err)
	for i := range 12 {
		id := fmt.Sprintf("call-%d", i)
		for _, params := range []message.CreateMessageParams{
			{Role: message.User, Parts: []message.ContentPart{message.TextContent{Text: fmt.Sprintf("read file %d", i)}}},
			{Role: message.Assistant, Parts: []message.ContentPart{message.ToolCall{ID: id, Name: "view", Finished: true}}},
			{Role: message.Tool, Parts: []message.ContentPart{message.ToolResult{
				ToolCallID: id, Name: "view",
				Content: fmt.Sprintf("output-marker-%d %s", i, strings.Repeat("o", 4_000*4)),
			}}},
		} {
			_, err := env.messages.Create(ctx, sess.ID, params)
			require.NoError(t, err)
		}
	}

	require.NoError(t, sa.Summarize(ctx, sess.ID, sa.Model(), "", ProviderOptions{}, nil))
	require.Len(t, model.calls, 1)
	require.NotContains(t, model.calls[0], "output-marker-0", "the request carries the pruned view")

	files, err := filepath.Glob(filepath.Join(compaction.TranscriptDir(dataDir), "*", "*.txt"))
	require.NoError(t, err)
	require.Len(t, files, 1)
	transcript, err := os.ReadFile(files[0])
	require.NoError(t, err)
	require.Contains(t, string(transcript), "output-marker-0", "the transcript keeps what pruning hid")
}

// Anthropic binds signed thinking to the system prompt and tools it was
// written under. The checkpoint request has its own prompt and no tools, so
// replaying those blocks failed every compaction of a thinking session.
func TestSummarizeDropsSignedThinking(t *testing.T) {
	env := testEnv(t)
	model := &recordingModel{text: "the checkpoint"}
	sa := testSessionAgent(env, model, nil, "test prompt").(*sessionAgent)
	ctx := t.Context()
	sess, err := env.sessions.Create(ctx, "test")
	require.NoError(t, err)

	for _, params := range []message.CreateMessageParams{
		{Role: message.User, Parts: []message.ContentPart{message.TextContent{Text: "first question"}}},
		{Role: message.Assistant, Parts: []message.ContentPart{
			message.ReasoningContent{Thinking: "signed thought", Signature: "sig-1"},
			message.TextContent{Text: "first answer"},
		}},
		{Role: message.User, Parts: []message.ContentPart{message.TextContent{Text: "second question"}}},
		{Role: message.Assistant, Parts: []message.ContentPart{
			message.ReasoningContent{Thinking: "interrupted thought", Signature: "sig-2"},
		}},
		{Role: message.User, Parts: []message.ContentPart{message.TextContent{Text: "third question"}}},
		{Role: message.Assistant, Parts: []message.ContentPart{
			message.ReasoningContent{Thinking: "unsigned thought"},
			message.TextContent{Text: "third answer"},
		}},
	} {
		_, err := env.messages.Create(ctx, sess.ID, params)
		require.NoError(t, err)
	}

	opts := ProviderOptions{Reasoning: &fantasy.ReasoningConfig{
		Effort: fantasy.EffortHigh,
		Budget: 2_000,
	}}
	require.NoError(t, sa.Summarize(ctx, sess.ID, sa.Model(), "", opts, nil))

	require.Len(t, model.sent, 1)
	var reasoning []string
	for _, msg := range model.sent[0].Messages {
		require.NotEmpty(t, msg.Parts, "a message left empty by the strip is dropped, not sent bare")
		for _, part := range msg.Parts {
			if part.Kind == fantasy.PartReasoning && part.Reasoning != nil {
				require.Empty(t, part.Reasoning.Signature, "signed thinking must not reach the summarizer")
				reasoning = append(reasoning, part.Reasoning.Text)
			}
		}
	}
	require.Equal(t, []string{"unsigned thought"}, reasoning, "unsigned reasoning, which some providers require, is kept")
	require.Contains(t, model.calls[0], "first answer", "what the thinking led to is still summarized")

	require.Nil(t, model.sent[0].Reasoning, "a checkpoint is written without thinking")
	require.NotNil(t, opts.Reasoning, "the caller's options are not mutated")
	require.Equal(t, fantasy.EffortHigh, opts.Reasoning.Effort)
	require.Equal(t, 2000, opts.Reasoning.Budget)
}
