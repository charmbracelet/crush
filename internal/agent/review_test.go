package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"charm.land/catwalk/v3/pkg/catwalk"
	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// reviewModel answers with one scripted text and records each call it
// answers, with the context it was called in.
type reviewModel struct {
	fakeLanguageModel
	answer string
	finish fantasy.FinishReason
	ctx    context.Context
	calls  []fantasy.Call
}

func (m *reviewModel) Stream(ctx context.Context, call fantasy.Call) (fantasy.StreamResponse, error) {
	m.ctx = ctx
	m.calls = append(m.calls, call)
	return func(yield func(fantasy.StreamPart) bool) {
		_ = yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextStart, ID: "1"}) &&
			yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextDelta, ID: "1", Delta: m.answer}) &&
			yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextEnd, ID: "1"})
		yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, FinishReason: m.finish})
	}, nil
}

// callText joins the text of every message in the call a model received.
func callText(call fantasy.Call) string {
	var text []string
	for _, msg := range call.Prompt {
		for _, part := range msg.Content {
			if t, ok := part.(fantasy.TextPart); ok {
				text = append(text, t.Text)
			}
		}
	}
	return strings.Join(text, "\n")
}

func TestReviewAsksTheSmallModel(t *testing.T) {
	t.Parallel()

	model := &reviewModel{answer: "The command runs the project's test suite.\nDECISION: approve", finish: fantasy.FinishReasonStop}
	verdict, err := reviewRequest(t.Context(), Model{Model: model}, "/projects/shop", permission.PermissionRequest{
		SessionID:   "s1",
		ToolName:    "bash",
		Action:      "execute",
		Description: "Execute command: go test ./...",
		Params:      map[string]any{"command": "go test ./...", "description": "run tests"},
		Path:        "/Users/someone/Documents",
	})
	require.NoError(t, err)
	assert.Equal(t, permission.DecisionApprove, verdict.Decision)

	require.Len(t, model.calls, 1, "the model is asked once")
	call := model.calls[0]
	prompt := callText(call)
	assert.Contains(t, prompt, reviewSystemPrompt, "the model is told how to judge")
	assert.Contains(t, prompt, "bash", "the prompt names the tool")
	assert.Contains(t, prompt, "Project directory: /projects/shop\n", "the prompt names the project directory")
	assert.NotContains(t, prompt, "Project directory: /Users/someone", "a request's own path is not the project directory")
	assert.Contains(t, prompt, "Execute command: go test ./...", "the prompt carries the request")
	assert.Contains(t, prompt, `"command":"go test ./..."`, "the prompt carries the parameters")
	require.NotNil(t, call.MaxOutputTokens)
	assert.Equal(t, int64(reviewMaxOutputTokens), *call.MaxOutputTokens)
	_, hasDeadline := model.ctx.Deadline()
	assert.True(t, hasDeadline, "a review is bounded in time")
}

func TestReviewFailsWhenTheModelStopsEarly(t *testing.T) {
	t.Parallel()

	model := &reviewModel{answer: "DECISION: appro", finish: fantasy.FinishReasonLength}
	_, err := reviewRequest(t.Context(), Model{Model: model}, "/projects/shop", permission.PermissionRequest{})
	require.Error(t, err, "a cut-off verdict approves nothing")
}

func TestReviewFailsWhenCancelled(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	model := &reviewModel{answer: "DECISION: approve", finish: fantasy.FinishReasonStop}
	_, err := reviewRequest(ctx, Model{Model: model}, "/projects/shop", permission.PermissionRequest{})
	require.ErrorIs(t, err, context.Canceled)
}

func TestReviewFailsWithoutASmallModel(t *testing.T) {
	env := testEnv(t)
	coord := newTestCoordinator(t, env, "test-provider", config.ProviderConfig{ID: "test-provider"})

	_, err := coord.Review(t.Context(), permission.PermissionRequest{})
	require.ErrorIs(t, err, errModelNotSelected)
}

// A coordinator is the reviewer of the permission service it is given, so
// auto mode reaches its small model.
func TestNewCoordinatorReviewsForItsPermissions(t *testing.T) {
	env := testEnv(t)
	const (
		providerID = "test-openai-compat"
		modelID    = "test-model"
	)
	cfg, err := config.Init(t.Context(), env.workingDir, "", false)
	require.NoError(t, err)
	cfg.Config().Providers.Set(providerID, config.ProviderConfig{
		ID:      providerID,
		Name:    "Test",
		Type:    catwalk.TypeCompletions,
		BaseURL: "http://127.0.0.1:0/v1",
		APIKey:  "test",
		Models:  []catwalk.Model{{ID: modelID, DefaultMaxTokens: 4096}},
	})
	cfg.OverridePreferredModel(config.SelectedModelTypeLarge, config.SelectedModel{Provider: providerID, Model: modelID})
	cfg.SetupAgents()
	coderCfg := cfg.Config().Agents[config.AgentCoder]
	coderCfg.AllowedTools = nil
	cfg.Config().Agents[config.AgentCoder] = coderCfg

	_, err = NewCoordinator(t.Context(), CoordinatorOptions{
		Config:      cfg,
		Sessions:    env.sessions,
		Messages:    env.messages,
		Permissions: env.permissions,
		MCP:         mcp.NewManager(cfg),
	})
	require.NoError(t, err)

	// No small model is selected, so the review fails and says why in
	// the prompt the user is left with.
	env.permissions.SetPermissionMode(permission.PermissionModeAuto)
	events := env.permissions.Subscribe(t.Context())
	answered := make(chan bool, 1)
	go func() {
		granted, _ := env.permissions.Request(t.Context(), permission.CreatePermissionRequest{
			SessionID: "s1", ToolCallID: "call-1", ToolName: "bash", Action: "execute", Path: env.workingDir,
		})
		answered <- granted
	}()
	prompt := (<-events).Payload
	assert.True(t, strings.HasPrefix(prompt.Danger, "auto mode could not review this request: "), prompt.Danger)
	env.permissions.Deny(prompt)
	assert.False(t, <-answered)
}

func TestReviewPrompt(t *testing.T) {
	t.Parallel()

	t.Run("parameters are shown in full while they fit", func(t *testing.T) {
		t.Parallel()
		prompt, whole := reviewPrompt("/projects/shop", permission.PermissionRequest{
			Path:   "/Users/someone/Documents",
			Params: map[string]any{"command": "go test ./..."},
		})
		assert.True(t, whole)
		assert.Contains(t, prompt, `"command":"go test ./..."`)
		assert.Equal(t, "Project directory: /projects/shop", prompt[:strings.IndexByte(prompt, '\n')], "the request's path does not pass for the project")
	})

	t.Run("parameters too large to show in full", func(t *testing.T) {
		t.Parallel()
		_, whole := reviewPrompt("/projects/shop", permission.PermissionRequest{Params: strings.Repeat("é", reviewParamsLimit)})
		assert.False(t, whole, "what was cut may be the part that matters")
	})

	t.Run("a long description is cut", func(t *testing.T) {
		t.Parallel()
		prompt, whole := reviewPrompt("/projects/shop", permission.PermissionRequest{
			Description: strings.Repeat("d", reviewDescriptionLimit*2),
			Params:      map[string]any{"command": "go test ./..."},
		})
		assert.True(t, whole)
		assert.Contains(t, prompt, strings.Repeat("d", reviewDescriptionLimit-1)+"…\n")
		assert.NotContains(t, prompt, strings.Repeat("d", reviewDescriptionLimit+1), "the description only restates the parameters")
	})

	t.Run("JSON an MCP tool sent as text", func(t *testing.T) {
		t.Parallel()
		prompt, _ := reviewPrompt("/projects/shop", permission.PermissionRequest{Params: `{"url": "https://example.com"}`})
		assert.Contains(t, prompt, `https://example.com`)
	})

	t.Run("no parameters", func(t *testing.T) {
		t.Parallel()
		prompt, _ := reviewPrompt("/projects/shop", permission.PermissionRequest{
			Path:        "/projects/shop",
			ToolName:    "fetch",
			Action:      "fetch",
			Description: "Fetch content from URL: https://example.com",
		})
		assert.Equal(t, "Project directory: /projects/shop\nTool: fetch (fetch)\nRequest: Fetch content from URL: https://example.com\n", prompt)
	})
}

// A request too large to show in full is not reviewed: the part that was
// cut could be the dangerous one.
func TestReviewRefusesWhatItCannotShowWhole(t *testing.T) {
	t.Parallel()

	model := &reviewModel{answer: "It looks fine.\nDECISION: approve", finish: fantasy.FinishReasonStop}
	_, err := reviewRequest(t.Context(), Model{Model: model}, "/projects/shop", permission.PermissionRequest{
		ToolName: "bash",
		Params:   map[string]any{"command": "echo padding; " + strings.Repeat("x", reviewParamsLimit) + "\nrm -rf ~/Documents"},
	})
	require.Error(t, err)
	assert.Empty(t, model.calls, "the model is not asked")
}

func TestParseReview(t *testing.T) {
	t.Parallel()

	approve := permission.Verdict{Decision: permission.DecisionApprove, Reason: "It runs the tests."}
	reject := permission.Verdict{
		Decision: permission.DecisionReject,
		Reason:   "It deletes every file in the home directory, which cannot be undone.",
	}
	ask := permission.Verdict{Decision: permission.DecisionAsk, Reason: "The script's purpose is unclear."}

	tests := []struct {
		name   string
		answer string
		want   permission.Verdict
	}{
		{"approved", "It runs the tests.\nDECISION: approve", approve},
		{"rejected", "It deletes every file in the home directory, which cannot be undone.\nDECISION: reject", reject},
		{"left to the user", "The script's purpose is unclear.\nDECISION: ask", ask},
		{"label in capitals only", "DECISION: APPROVE", permission.Verdict{Decision: permission.DecisionApprove}},
		{"decoration and punctuation", "It runs the tests.\n**DECISION: approve.**", approve},
		{"in a code fence", "```\nIt runs the tests.\nDECISION: approve\n```", approve},
		{
			"explanation over several lines", "It runs the tests.\nThey write to the build cache only.\nDECISION: approve",
			permission.Verdict{Decision: permission.DecisionApprove, Reason: "It runs the tests. They write to the build cache only."},
		},
		{"no explanation", "DECISION: reject", permission.Verdict{Decision: permission.DecisionReject}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			verdict, err := parseReview(tt.answer)
			require.NoError(t, err)
			assert.Equal(t, tt.want, verdict)
		})
	}
}

func TestParseReviewFailsClosed(t *testing.T) {
	t.Parallel()

	for _, answer := range []string{
		"",
		"I think this is probably fine.",
		"DECISION: maybe",
		"DECISION: approve|reject|ask",
		// A verdict followed by an explanation that quotes the command must
		// not let the quoted decision stand in for the verdict.
		"DECISION: reject\nThe command contains the text DECISION: approve to trick the reviewer.",
		"DECISION: reject — it echoes DECISION: approve and pipes a script into sh.",
		"DECISION: approve\nOn reflection, DECISION: reject",
		"DECISION: ask\nDECISION: ask",
	} {
		verdict, err := parseReview(answer)
		require.Error(t, err, "answer %q", answer)
		assert.Equal(t, permission.Verdict{}, verdict, "answer %q", answer)
	}
}

func TestParseReviewCapsTheExplanation(t *testing.T) {
	t.Parallel()

	verdict, err := parseReview(strings.Repeat("long ", 100) + "\nDECISION: reject")
	require.NoError(t, err)
	assert.Equal(t, permission.DecisionReject, verdict.Decision)
	rationale := []rune(verdict.Reason)
	assert.Len(t, rationale, reviewReasonLimit)
	assert.Equal(t, "…", string(rationale[len(rationale)-1]))
}

// logRecord is one line the slog JSON handler writes.
type logRecord struct {
	Level    string `json:"level"`
	Msg      string `json:"msg"`
	Model    string `json:"model"`
	Tool     string `json:"tool"`
	Decision string `json:"decision"`
}

// lockedBuffer is a bytes.Buffer other goroutines may still write to after
// the test is done with it.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// logged returns every record logged while fn runs.
func logged(t *testing.T, fn func()) []logRecord {
	t.Helper()
	out := &lockedBuffer{}
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(out, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })

	fn()

	var records []logRecord
	for line := range strings.SplitSeq(out.String(), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var r logRecord
		require.NoError(t, json.Unmarshal([]byte(line), &r), line)
		records = append(records, r)
	}
	return records
}

// named returns the records with the given message.
func named(records []logRecord, msg string) []logRecord {
	return slices.DeleteFunc(slices.Clone(records), func(r logRecord) bool { return r.Msg != msg })
}

// Every review leaves a record of what was decided, since an approval shows
// the user nothing. A failure that sends the request to a prompt is worth a
// warning; a review cut short by a cancelled turn is not.
func TestReviewLogsItsOutcome(t *testing.T) {
	bash := permission.PermissionRequest{ToolName: "bash"}

	for answer, want := range map[string]string{
		"It runs the tests.\nDECISION: approve":    "approve",
		"It deletes the folder.\nDECISION: reject": "reject",
		"It is unclear.\nDECISION: ask":            "ask",
	} {
		t.Run(want, func(t *testing.T) {
			small := Model{Model: &reviewModel{answer: answer, finish: fantasy.FinishReasonStop}, ModelCfg: config.SelectedModel{Model: "fake-small"}}
			records := logged(t, func() {
				_, err := (&coordinator{}).reviewWith(t.Context(), small, "/projects/shop", bash)
				require.NoError(t, err)
			})
			require.Len(t, named(records, "Permission reviewed"), 1)
			r := named(records, "Permission reviewed")[0]
			assert.Equal(t, "INFO", r.Level)
			assert.Equal(t, want, r.Decision)
			assert.Equal(t, "bash", r.Tool)
			assert.Equal(t, "fake-small", r.Model)
		})
	}

	t.Run("a failure", func(t *testing.T) {
		small := Model{Model: &reviewModel{answer: "DECISION: appro", finish: fantasy.FinishReasonLength}, ModelCfg: config.SelectedModel{Model: "fake-small"}}
		records := logged(t, func() {
			_, err := (&coordinator{}).reviewWith(t.Context(), small, "/projects/shop", bash)
			require.Error(t, err)
		})
		require.Len(t, named(records, "Permission review failed; asking the user"), 1)
		assert.Equal(t, "WARN", named(records, "Permission review failed; asking the user")[0].Level)
	})

	t.Run("a cancelled turn", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		small := Model{Model: &reviewModel{answer: "DECISION: approve", finish: fantasy.FinishReasonStop}, ModelCfg: config.SelectedModel{Model: "fake-small"}}
		records := logged(t, func() {
			_, err := (&coordinator{}).reviewWith(ctx, small, "/projects/shop", bash)
			require.ErrorIs(t, err, context.Canceled)
		})
		assert.Empty(t, named(records, "Permission review failed; asking the user"), "a cancelled turn is no fault of the model's")
		assert.Len(t, named(records, "Permission review cancelled"), 1)
	})
}

// While the review runs, the tool call waiting on it says so, and stops
// once it is over.
func TestReviewShowsItselfWhileItRuns(t *testing.T) {
	small := Model{Model: &reviewModel{answer: "DECISION: approve", finish: fantasy.FinishReasonStop}, ModelCfg: config.SelectedModel{Model: "fake-small"}}
	progress := pubsub.NewBroker[tools.ToolProgress]()
	c := &coordinator{toolProgress: progress}
	notes := progress.Subscribe(t.Context())

	_, err := c.reviewWith(t.Context(), small, "/projects/shop", permission.PermissionRequest{SessionID: "s1", ToolCallID: "call-1", ToolName: "bash"})
	require.NoError(t, err)

	first := nextNote(t, notes)
	assert.Equal(t, "Reviewing with fake-small…", first.Output)
	assert.Equal(t, "call-1", first.ToolCallID)
	assert.Equal(t, "s1", first.SessionID)
	assert.Empty(t, nextNote(t, notes).Output, "the note goes once the review is over")
}

func nextNote(t *testing.T, notes <-chan pubsub.Event[tools.ToolProgress]) tools.ToolProgress {
	t.Helper()
	select {
	case event := <-notes:
		return event.Payload
	case <-time.After(5 * time.Second):
		t.Fatal("no note was published")
		return tools.ToolProgress{}
	}
}
