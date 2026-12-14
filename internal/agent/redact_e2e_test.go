package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/config"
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

func TestE2E_ToolResultsReachModelWithoutSecrets(t *testing.T) {
	env := testEnv(t)

	githubToken := fake("ghp_", 36)
	openaiKey := fake("sk-proj-", 48)
	dbPassword := fake("Pw", 16)
	envFile := filepath.Join(env.workingDir, ".env")
	require.NoError(t, os.WriteFile(envFile, []byte(
		"GITHUB_TOKEN="+githubToken+"\n"+
			"OPENAI_API_KEY="+openaiKey+"\n"+
			"DATABASE_URL=postgres://app:"+dbPassword+"@localhost/app\n"+
			"LOG_LEVEL=debug\n",
	), 0o600))
	secrets := []string{githubToken, openaiKey, dbPassword}

	viewInput, err := json.Marshal(map[string]string{"file_path": envFile})
	require.NoError(t, err)
	bashInput, err := json.Marshal(map[string]string{"command": "cat .env && echo " + githubToken, "description": "Print env"})
	require.NoError(t, err)
	large := &secretsProbeModel{finishStreamModel: finishStreamModel{text: "done"}, viewInput: string(viewInput), bashInput: string(bashInput)}

	agent := testSessionAgent(env, large, &finishStreamModel{text: "title"}, "system",
		tools.NewViewTool(nil, env.permissions, *env.filetracker, nil, env.workingDir),
		tools.NewBashTool(env.permissions, env.workingDir, t.TempDir(), &config.Attribution{}, "fake-model", 1, shell.CoreutilsMode(""), nil, tools.BackgroundJobs{}, nil),
	)

	sess, err := env.sessions.Create(t.Context(), "session")
	require.NoError(t, err)
	_, err = agent.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, Prompt: "Read .env."})
	require.NoError(t, err)

	large.mu.Lock()
	defer large.mu.Unlock()
	require.Len(t, large.calls, 2, "the model should be called again with the tool results")

	results := map[string]string{}
	for _, msg := range large.calls[1].Prompt {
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
		for _, secret := range secrets {
			require.NotContains(t, text, secret, "%s leaked a secret to the model", id)
		}
		require.Contains(t, text, "[REDACTED:github-token]", id)
		require.Contains(t, text, "[REDACTED:api-key]", id)
		require.Contains(t, text, "postgres://app:[REDACTED:url-password]@localhost/app", id)
		require.Contains(t, text, "LOG_LEVEL=debug", id)
		require.Contains(t, text, "Crush hid", id)
	}

	// The stored transcript, which later turns replay to the model, holds
	// no secrets either.
	msgs, err := env.messages.List(t.Context(), sess.ID)
	require.NoError(t, err)
	for _, msg := range msgs {
		for _, tr := range msg.ToolResults() {
			for _, secret := range secrets {
				require.False(t, strings.Contains(tr.Content, secret), "stored %s result leaked a secret", tr.Name)
			}
		}
	}
}

func fake(prefix string, n int) string {
	return prefix + strings.Repeat("a1B2", n/4+1)[:n]
}
