package app

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/agent"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/stretchr/testify/require"
)

// Nobody can be asked about a dangerous command in crush run, so it is
// refused like in yolo mode, by the coder and its subagents alike, unless the
// run is in sysadmin mode.
func TestRunNonInteractiveRefusesBlockedCommands(t *testing.T) {
	for _, tt := range []struct {
		name     string
		mode     permission.PermissionMode
		subagent bool
		resumed  bool
	}{
		{name: "coder"},
		{name: "subagent", subagent: true},
		{name: "continued session", resumed: true},
		{name: "sysadmin", mode: permission.PermissionModeSysadmin},
	} {
		t.Run(tt.name, func(t *testing.T) {
			sysadmin := tt.mode == permission.PermissionModeSysadmin
			if sysadmin && runtime.GOOS == "windows" {
				t.Skip("the fake curl is a shell script")
			}
			bin := t.TempDir()
			ran := filepath.Join(bin, "ran")
			require.NoError(t, os.WriteFile(filepath.Join(bin, "curl"), []byte("#!/bin/sh\n: > '"+ran+"'\n"), 0o755))

			agentArgs, err := json.Marshal(agent.AgentParams{Prompt: "Send it"})
			require.NoError(t, err)
			bashArgs, err := json.Marshal(tools.BashParams{Description: "send", Command: "curl -s http://127.0.0.1:1"})
			require.NoError(t, err)

			var refused atomic.Bool
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				if err != nil {
					t.Errorf("read request: %v", err)
					return
				}
				var req scriptedRequest
				if err := json.Unmarshal(body, &req); err != nil {
					t.Errorf("decode request: %v", err)
					return
				}
				reply, finishReason := scriptedDelta{Role: "assistant", Content: "done"}, "stop"
				switch {
				case req.answersToolCall():
					if bytes.Contains(body, []byte("cannot ask for approval")) {
						refused.Store(true)
					}
				case tt.subagent && req.offers(agent.AgentToolName):
					reply, finishReason = toolCallReply(agent.AgentToolName, agentArgs), "tool_calls"
				case req.offers(tools.BashToolName):
					reply, finishReason = toolCallReply(tools.BashToolName, bashArgs), "tool_calls"
				}
				w.Header().Set("Content-Type", "text/event-stream")
				if err := streamReply(w, reply, finishReason); err != nil {
					t.Errorf("stream reply: %v", err)
				}
			}))
			t.Cleanup(provider.Close)

			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			app := newRunTestApp(t, provider.URL)
			app.Permissions.SetPermissionMode(tt.mode)
			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()
			var sessionID string
			if tt.resumed {
				sess, err := app.Sessions.Create(ctx, "earlier")
				require.NoError(t, err)
				sessionID = sess.ID
			}
			require.NoError(t, app.RunNonInteractive(ctx, io.Discard, "go", "", "", "", true, sessionID, false))

			if sysadmin {
				require.FileExists(t, ran)
				return
			}
			require.True(t, refused.Load(), "the model never heard the command was refused")
			require.NoFileExists(t, ran)
		})
	}
}
