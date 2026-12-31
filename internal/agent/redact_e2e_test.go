package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"

	"charm.land/catwalk/v3/pkg/catwalk"
	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/shell"
	"github.com/stretchr/testify/require"
)

// secretsProbeModel asks for the view and bash tools on its first step and
// records every request it receives, so the test can see exactly what the
// tool results looked like on the way to the model.
type secretsProbeModel struct {
	finishStreamModel
	viewInput, bashInput string

	mu    sync.Mutex
	calls []fantasy.Call
}

func (m *secretsProbeModel) Stream(ctx context.Context, call fantasy.Call) (fantasy.StreamResponse, error) {
	m.mu.Lock()
	m.calls = append(m.calls, call)
	first := len(m.calls) == 1
	m.mu.Unlock()
	if !first {
		return m.finishStreamModel.Stream(ctx, call)
	}
	return func(yield func(fantasy.StreamPart) bool) {
		for _, tc := range []struct{ id, name, input string }{
			{"call-view", tools.ViewToolName, m.viewInput},
			{"call-bash", tools.BashToolName, m.bashInput},
		} {
			if !yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeToolCall, ID: tc.id, ToolCallName: tc.name, ToolCallInput: tc.input}) {
				return
			}
		}
		yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonToolCalls})
	}, nil
}

// secretsRun is what one run of the e2e scenario saw: every request the
// model received and the stored transcript.
type secretsRun struct {
	secrets []string
	calls   []fantasy.Call
	stored  []message.Message
}

// runSecretsScenario has the model view and cat a .env full of fake
// secrets, with a text attachment holding one more, under a config that
// has redaction on or off.
func runSecretsScenario(t *testing.T, redactSecrets bool) secretsRun {
	t.Helper()
	env := testEnv(t)

	githubToken := fake("ghp_", 36)
	openaiKey := fake("sk-proj-", 48)
	dbPassword := fake("Pw", 16)
	letterPassword := "correcthorsebatterystaple"
	envFile := filepath.Join(env.workingDir, ".env")
	require.NoError(t, os.WriteFile(envFile, []byte(
		"GITHUB_TOKEN="+githubToken+"\n"+
			"OPENAI_API_KEY="+openaiKey+"\n"+
			"DATABASE_URL=postgres://app:"+dbPassword+"@localhost/app\n"+
			"ADMIN_PASSWORD="+letterPassword+"\n"+
			"LOG_LEVEL=debug\n",
	), 0o600))
	attachedKey := fake("AIza", 35)

	viewInput, err := json.Marshal(map[string]string{"file_path": envFile})
	require.NoError(t, err)
	bashInput, err := json.Marshal(map[string]string{"command": "cat .env", "description": "Print env"})
	require.NoError(t, err)
	large := &secretsProbeModel{finishStreamModel: finishStreamModel{text: "done"}, viewInput: string(viewInput), bashInput: string(bashInput)}

	cfg := config.NewTestStore(&config.Config{
		Options:   &config.Options{RedactSecrets: new(redactSecrets)},
		Providers: csync.NewMap[string, config.ProviderConfig](),
	})
	model := Model{Model: large, CatwalkCfg: catwalk.Model{ContextWindow: 200000, DefaultMaxTokens: 10000}}
	small := Model{Model: &finishStreamModel{text: "title"}, CatwalkCfg: catwalk.Model{ContextWindow: 200000, DefaultMaxTokens: 10000}}
	agent := NewSessionAgent(SessionAgentOptions{
		MCP:          mcp.NewManager(nil),
		Models:       fixedModels(model, small),
		SystemPrompt: "system",
		Sessions:     env.sessions,
		Messages:     env.messages,
		Cfg:          cfg,
		Tools: []fantasy.AgentTool{
			tools.NewViewTool(nil, env.permissions, *env.filetracker, nil, env.workingDir, 0),
			tools.NewBashTool(env.permissions, env.workingDir, t.TempDir(), &config.Attribution{}, "fake-model", 1, shell.CoreutilsMode(""), nil, tools.BackgroundJobs{}, nil, os.Environ, nil, false),
		},
	})

	sess, err := env.sessions.Create(t.Context(), "session")
	require.NoError(t, err)
	_, err = agent.Run(t.Context(), SessionAgentCall{
		SessionID:   sess.ID,
		Prompt:      "Read .env.",
		Attachments: []message.Attachment{{FilePath: "keys.txt", MimeType: "text/plain", Content: []byte("GOOGLE_KEY=" + attachedKey)}},
	})
	require.NoError(t, err)

	stored, err := env.messages.List(t.Context(), sess.ID)
	require.NoError(t, err)
	large.mu.Lock()
	defer large.mu.Unlock()
	require.Len(t, large.calls, 2, "the model should be called again with the tool results")
	return secretsRun{
		secrets: []string{githubToken, openaiKey, dbPassword, letterPassword, attachedKey},
		calls:   large.calls,
		stored:  stored,
	}
}

// requestText flattens everything a request carries to the model.
func requestText(t *testing.T, call fantasy.Call) string {
	t.Helper()
	data, err := json.Marshal(call.Prompt)
	require.NoError(t, err)
	return string(data)
}

func TestE2E_ToolResultsReachModelWithoutSecrets(t *testing.T) {
	run := runSecretsScenario(t, true)

	results := map[string]string{}
	for _, msg := range run.calls[1].Prompt {
		for _, part := range msg.Content {
			tr, ok := part.(fantasy.ToolResultPart)
			if !ok {
				continue
			}
			text, ok := tr.Output.(fantasy.ToolResultOutputContentText)
			require.True(t, ok, "tool %s returned %T", tr.ToolCallID, tr.Output)
			results[tr.ToolCallID] = text.Text
		}
	}
	require.Len(t, results, 2)
	for id, text := range results {
		require.Contains(t, noIDs(text), "GITHUB_TOKEN=[REDACTED:github-token]", id)
		require.Contains(t, noIDs(text), "OPENAI_API_KEY=[REDACTED:api-key]", id)
		require.Contains(t, noIDs(text), "postgres://app:[REDACTED:url-password]@localhost/app", id)
		require.Contains(t, noIDs(text), "ADMIN_PASSWORD=[REDACTED:secret]", id)
		require.Contains(t, noIDs(text), "LOG_LEVEL=debug", id)
		require.Contains(t, noIDs(text), "Crush hid", id)
	}
	require.Contains(t, noIDs(requestText(t, run.calls[0])), "GOOGLE_KEY=[REDACTED:google-api-key]")

	// Nothing the model received, and nothing stored, holds a secret: not
	// the attachment, not the tool results, and not their metadata, which
	// the UI shows.
	stored, err := json.Marshal(run.stored)
	require.NoError(t, err)
	for _, secret := range run.secrets {
		for i, call := range run.calls {
			require.NotContains(t, requestText(t, call), secret, "request %d leaked a secret", i)
		}
		require.NotContains(t, string(stored), secret, "the transcript kept a secret")
	}
}

func TestE2E_RedactSecretsOffPassesSecretsThrough(t *testing.T) {
	run := runSecretsScenario(t, false)

	prompt := requestText(t, run.calls[1])
	for _, secret := range run.secrets {
		require.Contains(t, prompt, secret)
	}
	require.NotContains(t, prompt, "[REDACTED:")
	require.NotContains(t, prompt, "Crush hid")
}

var placeholderID = regexp.MustCompile(`#[0-9a-f]{6}\]`)

// noIDs drops the placeholder IDs from s, which vary between runs.
func noIDs(s string) string {
	return placeholderID.ReplaceAllString(s, "]")
}

func fake(prefix string, n int) string {
	return prefix + strings.Repeat("a1B2", n/4+1)[:n]
}

// editThroughPlaceholderModel views a file, then edits the line holding its
// secret by copying that line, placeholder and all, from the view result,
// as a model would.
type editThroughPlaceholderModel struct {
	finishStreamModel
	path string

	mu    sync.Mutex
	calls []fantasy.Call
}

func (m *editThroughPlaceholderModel) Stream(ctx context.Context, call fantasy.Call) (fantasy.StreamResponse, error) {
	m.mu.Lock()
	m.calls = append(m.calls, call)
	step := len(m.calls)
	m.mu.Unlock()

	var name, input string
	switch step {
	case 1:
		data, _ := json.Marshal(map[string]string{"file_path": m.path})
		name, input = tools.ViewToolName, string(data)
	case 2:
		var seen string
		for _, line := range strings.Split(lastToolResult(call), "\n") {
			if _, rest, ok := strings.Cut(line, "|"); ok && strings.HasPrefix(rest, "GITHUB_TOKEN=") {
				seen = rest
			}
		}
		data, _ := json.Marshal(map[string]string{"file_path": m.path, "old_string": seen, "new_string": "export " + seen})
		name, input = tools.EditToolName, string(data)
	default:
		return m.finishStreamModel.Stream(ctx, call)
	}
	return func(yield func(fantasy.StreamPart) bool) {
		if yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeToolCall, ID: fmt.Sprintf("call-%d", step), ToolCallName: name, ToolCallInput: input}) {
			yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonToolCalls})
		}
	}, nil
}

// lastToolResult returns the text of the last tool result in call.
func lastToolResult(call fantasy.Call) string {
	var text string
	for _, msg := range call.Prompt {
		for _, part := range msg.Content {
			if tr, ok := part.(fantasy.ToolResultPart); ok {
				if out, ok := tr.Output.(fantasy.ToolResultOutputContentText); ok {
					text = out.Text
				} else if out, ok := tr.Output.(fantasy.ToolResultOutputContentError); ok {
					text = out.Error.Error()
				}
			}
		}
	}
	return text
}

func TestE2E_EditThroughAHiddenSecretKeepsIt(t *testing.T) {
	env := testEnv(t)
	token := fake("ghp_", 36)
	envFile := filepath.Join(env.workingDir, ".env")
	require.NoError(t, os.WriteFile(envFile, []byte("GITHUB_TOKEN="+token+"\nLOG_LEVEL=debug\n"), 0o600))

	large := &editThroughPlaceholderModel{finishStreamModel: finishStreamModel{text: "done"}, path: envFile}
	agent := testSessionAgent(env, large, &finishStreamModel{text: "title"}, "system",
		tools.NewViewTool(nil, env.permissions, *env.filetracker, nil, env.workingDir, 0),
		tools.NewEditTool(nil, env.permissions, env.history, *env.filetracker, env.workingDir),
	)
	sess, err := env.sessions.Create(t.Context(), "session")
	require.NoError(t, err)
	_, err = agent.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, Prompt: "Export the token."})
	require.NoError(t, err)

	large.mu.Lock()
	defer large.mu.Unlock()
	require.Len(t, large.calls, 3)
	require.NotContains(t, requestText(t, large.calls[1]), token, "the view result leaked the secret")
	edited := lastToolResult(large.calls[2])
	require.NotContains(t, edited, "not found", "the edit could not find the line it saw")
	require.NotContains(t, requestText(t, large.calls[2]), token, "the edit result leaked the secret")

	got, err := os.ReadFile(envFile)
	require.NoError(t, err)
	require.Equal(t, "export GITHUB_TOKEN="+token+"\nLOG_LEVEL=debug\n", string(got))
}
