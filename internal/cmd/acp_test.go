package cmd

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// TestACPStdoutCarriesOnlyJSONRPC runs `crush acp` in a process of its own,
// as an editor does, through a session whose agent writes a file after
// asking for permission. Everything on its stdout must be JSON-RPC.
func TestACPStdoutCarriesOnlyJSONRPC(t *testing.T) {
	if os.Getenv(childTestEnv) == "1" {
		rootCmd.SetArgs([]string{"acp", "--cwd", os.Getenv("CRUSH_TEST_PROJECT")})
		require.NoError(t, rootCmd.ExecuteContext(t.Context()))
		// The test binary reports on stdout once this returns, which a
		// real crush process does not: keep it off the protocol stream.
		require.NoError(t, os.Stdout.Close())
		return
	}
	t.Parallel()

	project := t.TempDir()
	file := filepath.Join(project, "notes.txt")
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Role string `json:"role"`
			} `json:"messages"`
			Tools []json.RawMessage `json:"tools"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		delta, finish := map[string]any{"content": "Done"}, "stop"
		if len(req.Tools) > 0 && req.Messages[len(req.Messages)-1].Role == "user" {
			args, _ := json.Marshal(map[string]string{"file_path": file, "content": "hello editor\n"})
			delta = map[string]any{"tool_calls": []any{map[string]any{
				"index": 0, "id": "call_1", "type": "function",
				"function": map[string]any{"name": "write", "arguments": string(args)},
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
	t.Cleanup(model.Close)
	cfg := fmt.Sprintf(`{
  "options": {"disable_default_providers": true, "disable_provider_auto_update": true, "disable_metrics": true},
  "providers": {"mock": {"type": "openai-compat", "base_url": %q, "api_key": "test",
    "models": [{"id": "mock", "name": "Mock", "context_window": 200000, "default_max_tokens": 4096}]}},
  "models": {"large": {"provider": "mock", "model": "mock"}, "small": {"provider": "mock", "model": "mock"}}
}`, model.URL)
	require.NoError(t, os.WriteFile(filepath.Join(project, "crush.json"), []byte(cfg), 0o644))
	plugin := filepath.Join(project, ".crush", "plugins", "test.lua")
	require.NoError(t, os.MkdirAll(filepath.Dir(plugin), 0o755))
	require.NoError(t, os.WriteFile(plugin, []byte(`
		local function note(what)
			local log = assert(io.open(crush.cwd .. "/log.txt", "a"))
			log:write(what, "\n")
			log:close()
		end
		note("loaded")
		print("stdout is not for this")
		crush.on("start", function() note("started") end)`), 0o644))

	exe, err := os.Executable()
	require.NoError(t, err)
	c := exec.CommandContext(t.Context(), exe, "-test.run=^"+t.Name()+"$")
	c.Env = append(os.Environ(), childTestEnv+"=1", "CRUSH_TEST_PROJECT="+project)
	stdin, err := c.StdinPipe()
	require.NoError(t, err)
	stdout, err := c.StdoutPipe()
	require.NoError(t, err)
	var stderr bytes.Buffer
	c.Stderr = &stderr
	require.NoError(t, c.Start())
	t.Cleanup(func() {
		_ = c.Wait()
		if t.Failed() {
			t.Logf("crush acp stderr:\n%s", stderr.String())
		}
	})

	lines := bufio.NewScanner(stdout)
	lines.Buffer(nil, 4<<20)
	send := func(msg string) {
		_, err := io.WriteString(stdin, msg+"\n")
		require.NoError(t, err)
	}
	// next reads the next message, failing unless it is JSON-RPC 2.0.
	type message struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Method  string          `json:"method"`
		Result  json.RawMessage `json:"result"`
		Error   json.RawMessage `json:"error"`
	}
	next := func() (message, bool) {
		var msg message
		if !lines.Scan() {
			require.NoError(t, lines.Err())
			return msg, false
		}
		require.NoError(t, json.Unmarshal(lines.Bytes(), &msg), "not JSON on stdout: %q", lines.Text())
		require.Equal(t, "2.0", msg.JSONRPC, "not JSON-RPC 2.0 on stdout: %q", lines.Text())
		return msg, true
	}
	// call sends a request and returns its result, allowing the tool calls
	// the agent asks about on the way.
	call := func(id int, method, params string) json.RawMessage {
		send(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":%q,"params":%s}`, id, method, params))
		for {
			msg, ok := next()
			require.True(t, ok, "stdout ended before the response to %s", method)
			switch {
			case msg.Method == "session/request_permission":
				send(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":{"outcome":{"outcome":"selected","optionId":"allow_once"}}}`, msg.ID))
			case msg.Method == "" && string(msg.ID) == strconv.Itoa(id):
				require.Empty(t, msg.Error, "%s failed", method)
				return msg.Result
			}
		}
	}

	call(1, "initialize", `{"protocolVersion":1,"clientCapabilities":{}}`)
	cwd, err := json.Marshal(project)
	require.NoError(t, err)
	var session struct {
		SessionID string `json:"sessionId"`
	}
	require.NoError(t, json.Unmarshal(call(2, "session/new", fmt.Sprintf(`{"cwd":%s,"mcpServers":[]}`, cwd)), &session))
	var prompt struct {
		StopReason string `json:"stopReason"`
	}
	result := call(3, "session/prompt", fmt.Sprintf(`{"sessionId":%q,"prompt":[{"type":"text","text":"Write the notes"}]}`, session.SessionID))
	require.NoError(t, json.Unmarshal(result, &prompt))
	require.Equal(t, "end_turn", prompt.StopReason)
	written, err := os.ReadFile(file)
	require.NoError(t, err)
	require.Equal(t, "hello editor\n", string(written))

	// Closing stdin ends the agent; what it writes until then counts too.
	require.NoError(t, stdin.Close())
	for {
		if _, ok := next(); !ok {
			break
		}
	}
	require.NoError(t, c.Wait())
	log, err := os.ReadFile(filepath.Join(project, "log.txt"))
	require.NoError(t, err)
	require.Equal(t, "loaded\nstarted\n", string(log), "the plugin must run in the project alone")
}

// TestACPKnowsProvidersOfPlugins covers a user whose only model comes from a
// plugin: an editor must neither ask them to sign in nor take the model for
// blind.
func TestACPKnowsProvidersOfPlugins(t *testing.T) {
	if os.Getenv(childTestEnv) == "1" {
		rootCmd.SetArgs([]string{"acp", "--cwd", os.Getenv("CRUSH_TEST_PROJECT")})
		require.NoError(t, rootCmd.ExecuteContext(t.Context()))
		return
	}
	t.Parallel()

	project := t.TempDir()
	cfg := `{"options": {"disable_default_providers": true, "disable_provider_auto_update": true, "disable_metrics": true}}`
	require.NoError(t, os.WriteFile(filepath.Join(project, "crush.json"), []byte(cfg), 0o644))
	plugin := filepath.Join(project, ".crush", "plugins", "test.lua")
	require.NoError(t, os.MkdirAll(filepath.Dir(plugin), 0o755))
	require.NoError(t, os.WriteFile(plugin, []byte(`
		crush.provider("echo", { models = { { id = "echo-1", images = true } }, run = function() return "Hi" end })`), 0o644))
	exe, err := os.Executable()
	require.NoError(t, err)
	c := exec.CommandContext(t.Context(), exe, "-test.run=^"+t.Name()+"$")
	c.Env = append(os.Environ(), childTestEnv+"=1", "CRUSH_TEST_PROJECT="+project)
	stdin, err := c.StdinPipe()
	require.NoError(t, err)
	stdout, err := c.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, c.Start())
	t.Cleanup(func() { _ = c.Wait() })

	_, err = io.WriteString(stdin, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":1,"clientCapabilities":{}}}`+"\n")
	require.NoError(t, err)
	var response struct {
		Result struct {
			AuthMethods       []any `json:"authMethods"`
			AgentCapabilities struct {
				PromptCapabilities struct {
					Image bool `json:"image"`
				} `json:"promptCapabilities"`
			} `json:"agentCapabilities"`
		} `json:"result"`
	}
	require.NoError(t, json.NewDecoder(stdout).Decode(&response))
	require.NoError(t, stdin.Close())
	require.Empty(t, response.Result.AuthMethods)
	require.True(t, response.Result.AgentCapabilities.PromptCapabilities.Image)
}

// TestACPOutlivesAnEditorThatStopsReading covers an editor that closes its
// end of the agent's stdout before its stdin, as one that quits does. The
// agent must still shut down cleanly, stopping what it started, rather than
// die of SIGPIPE when it next writes.
func TestACPOutlivesAnEditorThatStopsReading(t *testing.T) {
	if os.Getenv(childTestEnv) == "1" {
		rootCmd.SetArgs([]string{"acp", "--cwd", os.Getenv("CRUSH_TEST_PROJECT")})
		require.NoError(t, rootCmd.ExecuteContext(t.Context()))
		require.NoError(t, os.Stdout.Close())
		return
	}
	t.Parallel()

	project := t.TempDir()
	cfg := `{"options": {"disable_provider_auto_update": true, "disable_metrics": true}}`
	require.NoError(t, os.WriteFile(filepath.Join(project, "crush.json"), []byte(cfg), 0o644))
	exe, err := os.Executable()
	require.NoError(t, err)
	c := exec.CommandContext(t.Context(), exe, "-test.run=^"+t.Name()+"$")
	c.Env = append(os.Environ(), childTestEnv+"=1", "CRUSH_TEST_PROJECT="+project)
	stdin, err := c.StdinPipe()
	require.NoError(t, err)
	stdout, err := c.StdoutPipe()
	require.NoError(t, err)
	var stderr bytes.Buffer
	c.Stderr = &stderr
	require.NoError(t, c.Start())
	exited := make(chan error, 1)
	go func() { exited <- c.Wait() }()
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("crush acp stderr:\n%s", stderr.String())
		}
	})

	_, err = io.WriteString(stdin, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":1,"clientCapabilities":{}}}`+"\n")
	require.NoError(t, err)
	lines := bufio.NewScanner(stdout)
	lines.Buffer(nil, 4<<20)
	require.True(t, lines.Scan(), "no response to initialize")

	require.NoError(t, stdout.Close())
	_, err = io.WriteString(stdin, `{"jsonrpc":"2.0","id":2,"method":"_crush/ping","params":{}}`+"\n")
	require.NoError(t, err)
	select {
	case err := <-exited:
		require.NoError(t, err, "crush acp died answering an editor that stopped reading")
		return
	case <-time.After(time.Second):
	}
	require.NoError(t, stdin.Close())
	select {
	case err := <-exited:
		require.NoError(t, err, "crush acp did not shut down cleanly")
	case <-time.After(30 * time.Second):
		t.Fatal("crush acp did not exit once its stdin closed")
	}
}

// An editor's terminal sign-in runs `crush acp login <platform>`, which
// signs in as crush login does.
func TestACPLoginRunsCrushLogin(t *testing.T) {
	t.Parallel()
	cmd, args, err := rootCmd.Find([]string{"acp", "--yolo", "login", "hyper"})
	require.NoError(t, err)
	require.Equal(t, acpLoginCmd, cmd)
	require.NoError(t, cmd.ParseFlags(args))
	require.Equal(t, []string{"hyper"}, cmd.Flags().Args())
	require.NotNil(t, cmd.Flags().Lookup("force"))
}
