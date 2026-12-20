package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"charm.land/catwalk/v3/pkg/catwalk"
	"charm.land/fantasy/v2"
	fantasyagent "charm.land/fantasy/v2/agent"
	"charm.land/fantasy/v2/fantasytest"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/shell"
	"github.com/stretchr/testify/require"
)

// secretsRun is what one run of the e2e scenario saw: every request the
// model received and the stored transcript.
type secretsRun struct {
	secrets []string
	calls   []fantasy.Request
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
	large := &fantasytest.Fake{Reply: func(_ context.Context, n int, _ *fantasy.Request) fantasytest.Turn {
		if n == 0 {
			return fantasytest.Turn{Parts: []fantasy.Part{
				fantasy.ToolCallPart(fantasy.ToolCall{ID: "call-view", Name: tools.ViewToolName, Input: viewInput}),
				fantasy.ToolCallPart(fantasy.ToolCall{ID: "call-bash", Name: tools.BashToolName, Input: bashInput}),
			}}
		}
		return textTurn("done")
	}}

	cfg := config.NewTestStore(&config.Config{
		Options:   &config.Options{RedactSecrets: new(redactSecrets)},
		Providers: csync.NewMap[string, config.ProviderConfig](),
	})
	model := Model{Model: large, CatwalkCfg: catwalk.Model{ContextWindow: 200000, DefaultMaxTokens: 10000}}
	small := Model{Model: textModel("title"), CatwalkCfg: catwalk.Model{ContextWindow: 200000, DefaultMaxTokens: 10000}}
	agent := NewSessionAgent(SessionAgentOptions{
		MCP:          mcp.NewManager(nil),
		Models:       fixedModels(model, small),
		SystemPrompt: "system",
		Sessions:     env.sessions,
		Messages:     env.messages,
		Cfg:          cfg,
		Tools: []fantasyagent.Tool{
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
	calls := large.Requests()
	require.Len(t, calls, 2, "the model should be called again with the tool results")
	return secretsRun{
		secrets: []string{githubToken, openaiKey, dbPassword, letterPassword, attachedKey},
		calls:   calls,
		stored:  stored,
	}
}

// requestText flattens everything a request carries to the model.
func requestText(t *testing.T, req *fantasy.Request) string {
	t.Helper()
	data, err := json.Marshal(req.Messages)
	require.NoError(t, err)
	return string(data)
}

func TestE2E_ToolResultsReachModelWithoutSecrets(t *testing.T) {
	run := runSecretsScenario(t, true)

	results := map[string]string{}
	for _, msg := range run.calls[1].Messages {
		for _, part := range msg.Parts {
			if part.Kind != fantasy.PartToolResult || part.ToolResult == nil {
				continue
			}
			results[part.ToolResult.CallID] = toolResultText(*part.ToolResult)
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
	require.Contains(t, noIDs(requestText(t, &run.calls[0])), "GOOGLE_KEY=[REDACTED:google-api-key]")

	// Nothing the model received, and nothing stored, holds a secret: not
	// the attachment, not the tool results, and not their metadata, which
	// the UI shows.
	stored, err := json.Marshal(run.stored)
	require.NoError(t, err)
	for _, secret := range run.secrets {
		for i := range run.calls {
			require.NotContains(t, requestText(t, &run.calls[i]), secret, "request %d leaked a secret", i)
		}
		require.NotContains(t, string(stored), secret, "the transcript kept a secret")
	}
}

func TestE2E_RedactSecretsOffPassesSecretsThrough(t *testing.T) {
	run := runSecretsScenario(t, false)

	prompt := requestText(t, &run.calls[1])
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

// lastToolResult returns the text of the last tool result in call.
func lastToolResult(req *fantasy.Request) string {
	var text string
	for _, msg := range req.Messages {
		for _, part := range msg.Parts {
			if part.Kind == fantasy.PartToolResult && part.ToolResult != nil {
				text = toolResultText(*part.ToolResult)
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

	large := &fantasytest.Fake{}
	large.Reply = func(_ context.Context, n int, req *fantasy.Request) fantasytest.Turn {
		var name, input string
		switch n {
		case 0:
			data, _ := json.Marshal(map[string]string{"file_path": envFile})
			name, input = tools.ViewToolName, string(data)
		case 1:
			var seen string
			for _, line := range strings.Split(lastToolResult(req), "\n") {
				if _, rest, ok := strings.Cut(line, "|"); ok && strings.HasPrefix(rest, "GITHUB_TOKEN=") {
					seen = rest
				}
			}
			data, _ := json.Marshal(map[string]string{"file_path": envFile, "old_string": seen, "new_string": "export " + seen})
			name, input = tools.EditToolName, string(data)
		default:
			return textTurn("done")
		}
		return fantasytest.Turn{Parts: []fantasy.Part{fantasy.ToolCallPart(fantasy.ToolCall{
			ID:    fmt.Sprintf("call-%d", n+1),
			Name:  name,
			Input: []byte(input),
		})}}
	}
	agent := testSessionAgent(env, large, textModel("title"), "system",
		tools.NewViewTool(nil, env.permissions, *env.filetracker, nil, env.workingDir, 0),
		tools.NewEditTool(nil, env.permissions, env.history, *env.filetracker, env.workingDir),
	)
	sess, err := env.sessions.Create(t.Context(), "session")
	require.NoError(t, err)
	_, err = agent.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, Prompt: "Export the token."})
	require.NoError(t, err)

	calls := large.Requests()
	require.Len(t, calls, 3)
	require.NotContains(t, requestText(t, &calls[1]), token, "the view result leaked the secret")
	edited := lastToolResult(&calls[2])
	require.NotContains(t, edited, "not found", "the edit could not find the line it saw")
	require.NotContains(t, requestText(t, &calls[2]), token, "the edit result leaked the secret")

	got, err := os.ReadFile(envFile)
	require.NoError(t, err)
	require.Equal(t, "export GITHUB_TOKEN="+token+"\nLOG_LEVEL=debug\n", string(got))
}
