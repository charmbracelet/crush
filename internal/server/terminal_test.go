package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/proto"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// TestOpenTerminal opens terminals of the user the way an app does, types
// into them, and reads what is left of them in the chat.
//
// Cannot run in parallel: it isolates HOME/XDG_* via t.Setenv, and one
// terminal runs at a time in the whole process.
func TestOpenTerminal(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses sh")
	}
	h := newRealCreateHarness(t)
	t.Setenv("CRUSH_DISABLE_PROVIDER_AUTO_UPDATE", "1")
	t.Setenv("SHELL", "/bin/sh")

	dir, clientID := t.TempDir(), uuid.NewString()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "crush.json"),
		[]byte(`{"env": {"PROJECT_SETTING": "project"}}`), 0o600))
	ws := h.postWorkspace(t, proto.Workspace{
		Path: dir, DataDir: t.TempDir(), ClientID: clientID, Env: []string{"CLIENT_SETTING=client"},
	})

	call := func(method, path, body string, out any) (status int) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method,
			h.httpSrv.URL+"/v1/workspaces/"+ws.ID+path, strings.NewReader(body))
		require.NoError(t, err)
		resp, err := h.httpSrv.Client().Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		if out != nil {
			require.NoError(t, json.NewDecoder(resp.Body).Decode(out))
		}
		return resp.StatusCode
	}
	defer call(http.MethodDelete, "?client_id="+clientID, "", nil)

	var chat proto.Session
	require.Equal(t, http.StatusOK, call(http.MethodPost, "/sessions", `{"title":"chat"}`, &chat))
	open := func(options string) map[string]any {
		t.Helper()
		var opened map[string]any
		require.Equal(t, http.StatusOK, call(http.MethodPost, "/terminals", `{"session_id":"`+chat.ID+`"`+options+`}`, &opened))
		return opened
	}
	screen := func(terminal map[string]any) (shown proto.TerminalScreen) {
		t.Helper()
		require.Equal(t, http.StatusOK, call(http.MethodGet, "/terminals/"+terminal["id"].(string)+"/screen", "", &shown))
		return shown
	}
	// answer types text once the terminal shows prompt.
	answer := func(terminal map[string]any, prompt, text string) {
		t.Helper()
		require.Eventually(t, func() bool {
			return strings.Contains(fmt.Sprint(screen(terminal).Lines), prompt)
		}, 10*time.Second, 20*time.Millisecond, "the terminal never showed %q", prompt)
		require.Equal(t, http.StatusOK, call(http.MethodPost, "/terminals/"+terminal["id"].(string)+"/input",
			`{"text":"`+text+`","keys":["enter"]}`, nil))
	}
	// kept waits until the chat holds n messages, and returns the last one's
	// shell command.
	kept := func(n int) proto.ShellCommand {
		t.Helper()
		var messages []proto.Message
		require.Eventually(t, func() bool {
			return call(http.MethodGet, "/sessions/"+chat.ID+"/messages", "", &messages) == http.StatusOK && len(messages) >= n
		}, 10*time.Second, 20*time.Millisecond, "the chat does not show what happened in the terminal")
		require.Len(t, messages, n)
		require.Equal(t, proto.User, messages[n-1].Role)
		require.IsType(t, proto.ShellCommand{}, messages[n-1].Parts[0])
		return messages[n-1].Parts[0].(proto.ShellCommand)
	}

	// The user answers a command that asks for something.
	const command = `echo ${PWD##*/} $PROJECT_SETTING $CLIENT_SETTING; printf 'name? '; read name; echo hi $name; exit 3`
	opened := open(`,"command":"` + command + `","cols":100,"rows":30`)
	require.NotEmpty(t, opened["id"])
	require.Equal(t, map[string]any{
		"id": opened["id"], "session_id": chat.ID, "tool_call_id": "", "command": command, "working_dir": ws.Path,
		"user_opened": true, "private": false, "user_controlled": true, "exited": false, "exit_code": 0.0,
	}, opened)
	var listed []map[string]any
	require.Equal(t, http.StatusOK, call(http.MethodGet, "/terminals", "", &listed))
	require.Equal(t, []map[string]any{opened}, listed)
	shown := screen(opened)
	require.Equal(t, []int{100, 30}, []int{shown.Cols, shown.Rows})

	var refused proto.Error
	require.Equal(t, http.StatusConflict, call(http.MethodPost, "/terminals", `{"session_id":"`+chat.ID+`"}`, &refused))
	require.Contains(t, refused.Message, "already running")

	answer(opened, "name?", "ada")
	require.Equal(t, proto.ShellCommand{
		Command: command, Output: filepath.Base(dir) + " project client\nname? ada\nhi ada", ExitCode: 3,
	}, kept(1))

	// Its history stays, and is only the screen, as nothing left it.
	var history proto.TerminalHistory
	require.Equal(t, http.StatusOK, call(http.MethodGet, "/terminals/"+opened["id"].(string)+"/history", "", &history))
	require.Equal(t, proto.TerminalHistory{Cols: 100, Lines: screen(opened).Lines}, history)
	// A key pressed too late is not the server's mistake.
	require.Equal(t, http.StatusConflict, call(http.MethodPost, "/terminals/"+opened["id"].(string)+"/input", `{"text":"x"}`, &refused))
	require.Contains(t, refused.Message, "session is closed")

	// A private terminal leaves nothing in the chat.
	private := open(`,"command":"printf 'secret? '; read line","private":true`)
	require.Equal(t, true, private["private"])
	answer(private, "secret?", "yes")
	require.Eventually(t, func() bool {
		return call(http.MethodGet, "/terminals", "", &listed) == http.StatusOK && listed[1]["exited"] == true
	}, 10*time.Second, 20*time.Millisecond)

	// Without a command it is the user's shell.
	shell := open("")
	require.Empty(t, shell["command"])
	answer(shell, "", "echo from $0; exit")
	record := kept(2)
	require.Equal(t, "interactive shell", record.Command)
	require.Contains(t, record.Output, "from /bin/sh")
}
