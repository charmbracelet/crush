package workspace_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/hostid"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/workspace"
	"github.com/stretchr/testify/require"
)

const printWindow = `echo "window=$CRUSH_TEST_WINDOW"`

// newPrintWindowModel serves a model that answers every prompt by running
// printWindow, and returns its address and what the commands printed.
func newPrintWindowModel(t *testing.T) (string, <-chan string) {
	t.Helper()
	printed := make(chan string, 8)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Role    string `json:"role"`
				Content any    `json:"content"`
			} `json:"messages"`
			Tools []json.RawMessage `json:"tools"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		last := req.Messages[len(req.Messages)-1]
		delta, finish := map[string]any{"content": "Done"}, "stop"
		switch {
		case last.Role == "tool":
			printed <- fmt.Sprint(last.Content)
		case len(req.Tools) > 0:
			args, _ := json.Marshal(map[string]string{"command": printWindow, "description": "Print the window"})
			delta = map[string]any{"tool_calls": []any{map[string]any{
				"index": 0, "id": "call_1", "type": "function",
				"function": map[string]any{"name": "bash", "arguments": string(args)},
			}}}
			finish = "tool_calls"
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, choice := range []map[string]any{
			{"index": 0, "delta": delta},
			{"index": 0, "delta": map[string]any{}, "finish_reason": finish},
		} {
			data, _ := json.Marshal(map[string]any{"choices": []any{choice}})
			fmt.Fprintf(w, "data: %s\n\n", data)
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(srv.Close)
	return srv.URL, printed
}

// TestClientWorkspace_CommandsUseTheirWindowsEnvironment covers two
// terminals taking turns in one session on a server a third one started.
// What the agent runs for a prompt, and what the user runs with "!", must
// see the variables of the terminal it was typed in.
func TestClientWorkspace_CommandsUseTheirWindowsEnvironment(t *testing.T) {
	if hostid.Get() == "" {
		t.Skip("this machine has no ID, so clients keep their environment to themselves")
	}
	xdgIsolate(t)
	t.Setenv("CRUSH_DISABLE_PROVIDER_AUTO_UPDATE", "1")
	t.Setenv("CRUSH_TEST_WINDOW", "server")

	model, printed := newPrintWindowModel(t)
	cwd := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(cwd, "crush.json"), fmt.Appendf(nil, `{
		"options": {"disable_default_providers": true, "disable_metrics": true},
		"permissions": {"allowed_tools": ["bash"]},
		"providers": {"mock": {"type": "openai-compat", "base_url": %q, "api_key": "test",
			"models": [{"id": "mock", "name": "Mock", "context_window": 200000, "default_max_tokens": 4096}]}},
		"models": {"large": {"provider": "mock", "model": "mock"}, "small": {"provider": "mock", "model": "mock"}}
	}`, model), 0o644))

	rt := newRuntimeServer(t)
	open := func(window string) *workspace.ClientWorkspace {
		c := rt.newClient(t, cwd)
		ws, err := c.CreateWorkspace(t.Context(), proto.Workspace{
			Path:    cwd,
			Env:     append(os.Environ(), "CRUSH_TEST_WINDOW="+window),
			FullEnv: true,
		})
		require.NoError(t, err)
		return workspace.NewClientWorkspace(c, *ws)
	}
	first, second := open("first"), open("second")
	require.NoError(t, first.InitCoderAgent(t.Context()))
	sess, err := first.CreateSession(t.Context(), "shared")
	require.NoError(t, err)

	for _, turn := range []struct {
		window *workspace.ClientWorkspace
		want   string
	}{
		{first, "window=first"},
		{second, "window=second"},
		{first, "window=first"},
	} {
		require.NoError(t, turn.window.AgentRun(t.Context(), sess.ID, "Which window is this?"))
		select {
		case got := <-printed:
			require.Contains(t, got, turn.want)
		case <-time.After(30 * time.Second):
			require.FailNow(t, "the agent never ran the command")
		}
		require.Eventually(t, func() bool { return !turn.window.AgentIsBusy() }, 30*time.Second, 10*time.Millisecond)

		resp, err := turn.window.AgentRunShellCommand(t.Context(), sess.ID, printWindow, 80, nil, false)
		require.NoError(t, err)
		require.Equal(t, turn.want+"\n", resp.Output)
	}
}
