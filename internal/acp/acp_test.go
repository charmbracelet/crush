package acp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"

	crushagent "github.com/charmbracelet/crush/internal/agent"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/mcpname"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/pubsub"
	sess "github.com/charmbracelet/crush/internal/session"
)

func TestPromptEndTurn(t *testing.T) {
	t.Parallel()
	cwd := t.TempDir()
	p := script(t, cwd, func(request) reply {
		return reply{thinking: "Pondering", text: "Hello from Crush"}
	})
	h := connect(t, cwd, "")

	init := h.init(acp.ClientCapabilities{})
	require.EqualValues(t, 1, init.ProtocolVersion)
	caps := init.AgentCapabilities
	require.True(t, caps.LoadSession)
	require.True(t, caps.PromptCapabilities.Image, "the model reads images")
	require.True(t, caps.PromptCapabilities.EmbeddedContext)
	require.True(t, caps.PromptCapabilities.Audio, "the model hears audio")
	require.True(t, caps.McpCapabilities.Http)
	require.True(t, caps.McpCapabilities.Sse)
	require.NotNil(t, caps.SessionCapabilities.List)
	require.Equal(t, "crush", init.AgentInfo.Name)
	require.Equal(t, "Crush", *init.AgentInfo.Title)
	require.Empty(t, init.AuthMethods, "a provider is configured")

	sess := h.newSession()
	require.Equal(t, acp.SessionModeId("normal"), sess.Modes.CurrentModeId)
	require.Len(t, sess.Modes.AvailableModes, 4)
	require.Equal(t, "mock/mock-model", current(sess.ConfigOptions, configModel))
	require.Equal(t, "low", current(sess.ConfigOptions, configReasoning))

	stop, err := h.prompt(sess.SessionId, acp.TextBlock("Hi"))
	require.NoError(t, err)
	require.Equal(t, acp.StopReasonEndTurn, stop)
	require.Equal(t, "Hi", p.sent()[0].prompt())

	updates := h.client.updates(sess.SessionId)
	require.Equal(t, "Pondering", chunks(updates, "agent_thought_chunk"))
	require.Equal(t, "Hello from Crush", chunks(updates, "agent_message_chunk"))
	require.Empty(t, chunks(updates, "user_message_chunk"), "the client shows the prompt it sent itself")
	eventually(t, func() bool {
		return has(h.client.updates(sess.SessionId), "available_commands_update")
	}, "the client was never told the slash commands")
	eventually(t, func() bool {
		for _, u := range h.client.updates(sess.SessionId) {
			if u.SessionInfoUpdate != nil {
				if title, ok := u.SessionInfoUpdate.Title.Value(); ok && title == scriptedTitle {
					return true
				}
			}
		}
		return false
	}, "the client was never told the session's title")
}

// editTurn views file, then replaces each pair of edits in it in turn, then
// says it is done.
func editTurn(file string, edits ...[2]string) func(request) reply {
	return func(r request) reply {
		n := len(r.steps())
		switch {
		case n == 0:
			return use(tools.ViewToolName, map[string]any{"file_path": file})
		case n <= len(edits):
			e := edits[n-1]
			return use(tools.EditToolName, map[string]any{"file_path": file, "old_string": e[0], "new_string": e[1]})
		}
		return say("Done")
	}
}

func TestEditAskingPermission(t *testing.T) {
	t.Parallel()
	cwd := t.TempDir()
	file := filepath.Join(cwd, "notes.txt")
	writeFile(t, file, "hello world\n")
	script(t, cwd, editTurn(file, [2]string{"world", "ACP"}))
	h := connect(t, cwd, "")
	h.init(acp.ClientCapabilities{})
	id := h.newSession().SessionId

	stop, err := h.prompt(id, acp.TextBlock("Greet ACP"))
	require.NoError(t, err)
	require.Equal(t, acp.StopReasonEndTurn, stop)
	require.Equal(t, "hello ACP\n", readFile(t, file))

	updates := h.client.updates(id)
	read := toolCalls(updates, acp.ToolKindRead)
	require.Len(t, read, 1)
	viewed := callOf(updates, read[0].ToolCallId)
	require.Equal(t, "Read notes.txt", viewed.title)
	require.Equal(t, acp.ToolCallStatusCompleted, viewed.status)

	edits := toolCalls(updates, acp.ToolKindEdit)
	require.Len(t, edits, 1)
	edit := edits[0]
	require.Equal(t, acp.ToolCallStatusPending, edit.Status)

	// Reading inside the project asks nothing; the edit asks once, about
	// the call the client was already told of.
	perms := h.client.permissionRequests()
	require.Len(t, perms, 1)
	require.Equal(t, id, perms[0].SessionId)
	require.Equal(t, edit.ToolCallId, perms[0].ToolCall.ToolCallId)
	var options []acp.PermissionOptionId
	for _, o := range perms[0].Options {
		options = append(options, o.OptionId)
	}
	require.Equal(t, []acp.PermissionOptionId{allowOnce, allowAlways, rejectOnce, rejectAlways}, options)
	preview, ok := perms[0].ToolCall.Content.Value()
	require.True(t, ok, "the request shows the change")
	require.Len(t, preview, 1)
	require.Equal(t, "hello ACP\n", preview[0].Diff.NewText)
	h.client.mu.Lock()
	seen := h.client.seen[0]
	h.client.mu.Unlock()
	announced := slices.ContainsFunc(h.client.notifications()[:seen], func(n acp.SessionNotification) bool {
		return n.Update.ToolCall != nil && n.Update.ToolCall.ToolCallId == edit.ToolCallId
	})
	require.True(t, announced, "permission was asked for a tool call the client had not seen")

	edited := callOf(updates, edit.ToolCallId)
	require.Equal(t, "Edit notes.txt", edited.title)
	require.Equal(t, []acp.ToolCallLocation{{Path: file}}, edited.locations)
	require.Equal(t, acp.ToolCallStatusCompleted, edited.status)
	require.Len(t, edited.content, 1)
	diff := edited.content[0].Diff
	require.NotNil(t, diff)
	require.Equal(t, file, diff.Path)
	require.Equal(t, "hello world\n", *diff.OldText)
	require.Equal(t, "hello ACP\n", diff.NewText)
}

// A write shows what it changed, from the diff Crush keeps of it rather
// than the whole file before and after.
func TestWriteShowsItsChange(t *testing.T) {
	t.Parallel()
	cwd := t.TempDir()
	file := filepath.Join(cwd, "notes.txt")
	writeFile(t, file, "one\ntwo\nthree\n")
	script(t, cwd, func(r request) reply {
		switch len(r.steps()) {
		case 0:
			return use(tools.ViewToolName, map[string]any{"file_path": file})
		case 1:
			return use(tools.WriteToolName, map[string]any{"file_path": file, "content": "one\n2\nthree\n"})
		}
		return say("Done")
	})
	h := connect(t, cwd, "")
	h.init(acp.ClientCapabilities{})
	id := h.newSession().SessionId

	stop, err := h.prompt(id, acp.TextBlock("Number two"))
	require.NoError(t, err)
	require.Equal(t, acp.StopReasonEndTurn, stop)
	require.Equal(t, "one\n2\nthree\n", readFile(t, file))
	writes := toolCalls(h.client.updates(id), acp.ToolKindEdit)
	require.Len(t, writes, 1)
	written := callOf(h.client.updates(id), writes[0].ToolCallId)
	require.Equal(t, acp.ToolCallStatusCompleted, written.status)
	require.Len(t, written.content, 1)
	diff := written.content[0].Diff
	require.NotNil(t, diff)
	require.Equal(t, file, diff.Path)
	require.Equal(t, "one\ntwo\nthree\n", *diff.OldText)
	require.Equal(t, "one\n2\nthree\n", diff.NewText)
}

func TestPermissionAnswers(t *testing.T) {
	t.Parallel()

	t.Run("reject once denies the tool and ends the turn", func(t *testing.T) {
		t.Parallel()
		cwd := t.TempDir()
		file := filepath.Join(cwd, "notes.txt")
		writeFile(t, file, "hello world\n")
		p := script(t, cwd, editTurn(file, [2]string{"world", "ACP"}))
		h := connect(t, cwd, "")
		h.client.setAllow(func(context.Context, acp.RequestPermissionRequest) acp.RequestPermissionResponse {
			return pick(rejectOnce)
		})
		h.init(acp.ClientCapabilities{})
		id := h.newSession().SessionId

		stop, err := h.prompt(id, acp.TextBlock("Greet ACP"))
		require.NoError(t, err)
		require.Equal(t, acp.StopReasonEndTurn, stop)
		require.Equal(t, "hello world\n", readFile(t, file))
		require.Len(t, h.client.permissionRequests(), 1)
		edits := toolCalls(h.client.updates(id), acp.ToolKindEdit)
		require.Len(t, edits, 1)
		require.Equal(t, acp.ToolCallStatusFailed, callOf(h.client.updates(id), edits[0].ToolCallId).status)
		require.Len(t, p.sent(), 2, "the model is not asked again after a denial, as in the TUI")
	})

	t.Run("allow always does not ask again", func(t *testing.T) {
		t.Parallel()
		cwd := t.TempDir()
		file := filepath.Join(cwd, "notes.txt")
		writeFile(t, file, "hello world\n")
		script(t, cwd, editTurn(file, [2]string{"world", "ACP"}, [2]string{"ACP", "there"}))
		h := connect(t, cwd, "")
		h.client.setAllow(func(context.Context, acp.RequestPermissionRequest) acp.RequestPermissionResponse {
			return pick(allowAlways)
		})
		h.init(acp.ClientCapabilities{})
		id := h.newSession().SessionId

		stop, err := h.prompt(id, acp.TextBlock("Greet twice"))
		require.NoError(t, err)
		require.Equal(t, acp.StopReasonEndTurn, stop)
		require.Equal(t, "hello there\n", readFile(t, file))
		require.Len(t, h.client.permissionRequests(), 1)
		edits := toolCalls(h.client.updates(id), acp.ToolKindEdit)
		require.Len(t, edits, 2)
		for _, edit := range edits {
			require.Equal(t, acp.ToolCallStatusCompleted, callOf(h.client.updates(id), edit.ToolCallId).status)
		}
	})

	t.Run("reject always denies the same request without asking", func(t *testing.T) {
		t.Parallel()
		cwd := t.TempDir()
		file := filepath.Join(cwd, "notes.txt")
		writeFile(t, file, "hello world\n")
		script(t, cwd, editTurn(file, [2]string{"world", "ACP"}))
		h := connect(t, cwd, "")
		h.client.setAllow(func(context.Context, acp.RequestPermissionRequest) acp.RequestPermissionResponse {
			return pick(rejectAlways)
		})
		h.init(acp.ClientCapabilities{})
		id := h.newSession().SessionId

		for range 2 {
			stop, err := h.prompt(id, acp.TextBlock("Greet ACP"))
			require.NoError(t, err)
			require.Equal(t, acp.StopReasonEndTurn, stop)
		}
		require.Equal(t, "hello world\n", readFile(t, file))
		require.Len(t, h.client.permissionRequests(), 1)
	})
}

// waitingProject is a project whose permission requests nobody has answered.
type waitingProject struct{ pathProject }

func (waitingProject) PermissionPending(string) bool { return true }

// A tool call can ask more than once, as a plugin's does that asks and then
// calls bash. What settles one request leaves the others with the client.
func TestPermissionsOfOneToolCall(t *testing.T) {
	t.Parallel()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	t.Cleanup(func() {
		_ = inW.Close()
		_ = outW.Close()
	})
	c := &client{allow: func(ctx context.Context, _ acp.RequestPermissionRequest) acp.RequestPermissionResponse {
		<-ctx.Done()
		return cancelled
	}}
	acp.NewClientSideConnection(c, inW, outR)
	a := &agent{ctx: t.Context(), sessions: make(map[string]*session), pending: make(map[string]context.CancelFunc)}
	a.conn = acp.NewAgentSideConnection(a, outW, inR)
	w := &workspace{p: waitingProject{}}
	s := &session{id: "s", a: a, w: w}
	s.reset(sess.Session{ID: "s"}, "", false)
	a.sessions[s.id] = s

	ask := func(id string) <-chan struct{} {
		t.Helper()
		before, over := len(c.permissionRequests()), make(chan struct{})
		go func() {
			defer close(over)
			a.askPermission(w, permission.PermissionRequest{ID: id, SessionID: s.id, ToolCallID: "call", ToolName: tools.BashToolName})
		}()
		eventually(t, func() bool { return len(c.permissionRequests()) > before }, "the client was not asked")
		return over
	}
	settle := func(requestID string) {
		a.handle(w, pubsub.Event[permission.PermissionNotification]{
			Payload: permission.PermissionNotification{RequestID: requestID, ToolCallID: "call", Granted: true},
		})
	}
	first, second := ask("first"), ask("second")
	settle("first")
	<-first
	select {
	case <-second:
		t.Fatal("the second request is over, and nobody has answered it")
	case <-time.After(20 * time.Millisecond):
	}
	settle("second")
	<-second

	third := ask("third")
	settle("") // as from a server of an earlier version
	<-third
}

func TestModesThatNeverAsk(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"yolo", "sysadmin"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			cwd := t.TempDir()
			file := filepath.Join(cwd, "notes.txt")
			writeFile(t, file, "hello world\n")
			script(t, cwd, editTurn(file, [2]string{"world", "ACP"}))
			h := connect(t, cwd, "")
			h.init(acp.ClientCapabilities{})
			id := h.newSession().SessionId
			require.NoError(t, h.setMode(id, mode))

			stop, err := h.prompt(id, acp.TextBlock("Greet ACP"))
			require.NoError(t, err)
			require.Equal(t, acp.StopReasonEndTurn, stop)
			require.Equal(t, "hello ACP\n", readFile(t, file))
			require.Empty(t, h.client.permissionRequests())
			edits := toolCalls(h.client.updates(id), acp.ToolKindEdit)
			require.Len(t, edits, 1)
			content := callOf(h.client.updates(id), edits[0].ToolCallId).content
			require.Len(t, content, 1)
			require.NotNil(t, content[0].Diff)
		})
	}
}

func TestCancel(t *testing.T) {
	t.Parallel()

	t.Run("while streaming", func(t *testing.T) {
		t.Parallel()
		cwd := t.TempDir()
		script(t, cwd, func(request) reply {
			return reply{text: "Working on it", hold: make(chan struct{})}
		})
		h := connect(t, cwd, "")
		h.init(acp.ClientCapabilities{})
		id := h.newSession().SessionId

		done := promptAsync(h, id, "Take your time")
		eventually(t, func() bool {
			return chunks(h.client.updates(id), "agent_message_chunk") == "Working on it"
		}, "the reply never streamed")
		require.NoError(t, h.conn.Cancel(h.ctx(), acp.CancelNotification{SessionId: id}))
		requireStop(t, done, acp.StopReasonCancelled)
	})

	t.Run("while a permission is pending", func(t *testing.T) {
		t.Parallel()
		cwd := t.TempDir()
		file := filepath.Join(cwd, "notes.txt")
		writeFile(t, file, "hello world\n")
		script(t, cwd, editTurn(file, [2]string{"world", "ACP"}))
		h := connect(t, cwd, "")
		asked := make(chan struct{})
		h.client.setAllow(func(ctx context.Context, _ acp.RequestPermissionRequest) acp.RequestPermissionResponse {
			close(asked)
			// The agent withdraws the request once the turn is cancelled.
			<-ctx.Done()
			return cancelled
		})
		h.init(acp.ClientCapabilities{})
		id := h.newSession().SessionId

		done := promptAsync(h, id, "Greet ACP")
		select {
		case <-asked:
		case <-time.After(timeout):
			t.Fatal("the agent never asked for permission")
		}
		require.NoError(t, h.conn.Cancel(h.ctx(), acp.CancelNotification{SessionId: id}))
		requireStop(t, done, acp.StopReasonCancelled)
		require.Equal(t, "hello world\n", readFile(t, file))
	})
}

type promptResult struct {
	stop acp.StopReason
	err  error
}

func promptAsync(h *harness, id acp.SessionId, text string) <-chan promptResult {
	done := make(chan promptResult, 1)
	go func() {
		stop, err := h.prompt(id, acp.TextBlock(text))
		done <- promptResult{stop, err}
	}()
	return done
}

func requireStop(t *testing.T, done <-chan promptResult, want acp.StopReason) {
	t.Helper()
	select {
	case res := <-done:
		require.NoError(t, res.err)
		require.Equal(t, want, res.stop)
	case <-time.After(timeout):
		t.Fatal("the prompt never ended")
	}
}

// A prompt sent while the session is busy waits behind the running turn, as
// one typed in the TUI does, and answers for its own turn.
func TestPromptWhileBusy(t *testing.T) {
	t.Parallel()
	// busy starts a turn whose reply streams and then waits for hold, and
	// sends a second prompt behind it.
	busy := func(t *testing.T) (h *harness, p *provider, id acp.SessionId, first, second <-chan promptResult, hold chan struct{}) {
		t.Helper()
		hold = make(chan struct{})
		cwd := t.TempDir()
		p = script(t, cwd, func(r request) reply {
			if r.prompt() == "First" {
				return reply{text: "One", hold: hold}
			}
			return say("Two")
		})
		h = connect(t, cwd, "")
		h.init(acp.ClientCapabilities{})
		id = h.newSession().SessionId
		first = promptAsync(h, id, "First")
		eventually(t, func() bool {
			return chunks(h.client.updates(id), "agent_message_chunk") == "One"
		}, "the first reply never streamed")
		second = promptAsync(h, id, "Second")
		// Nothing tells a client its prompt is queued, so give it time to
		// reach Crush while the first turn still runs.
		time.Sleep(200 * time.Millisecond)
		return h, p, id, first, second, hold
	}

	t.Run("it runs once the running turn ends", func(t *testing.T) {
		t.Parallel()
		h, p, id, first, second, hold := busy(t)
		close(hold)
		requireStop(t, first, acp.StopReasonEndTurn)
		requireStop(t, second, acp.StopReasonEndTurn)
		sent := p.sent()
		require.Len(t, sent, 2)
		require.Equal(t, "First", sent[0].prompt())
		require.Equal(t, "Second", sent[1].prompt())
		require.Contains(t, sent[1].body, "One", "the second turn did not follow the first")
		require.Equal(t, "OneTwo", chunks(h.client.updates(id), "agent_message_chunk"))
	})

	t.Run("a cancel drops it with the running turn", func(t *testing.T) {
		t.Parallel()
		h, p, id, first, second, _ := busy(t)
		require.NoError(t, h.conn.Cancel(h.ctx(), acp.CancelNotification{SessionId: id}))
		requireStop(t, first, acp.StopReasonCancelled)
		requireStop(t, second, acp.StopReasonCancelled)
		require.Len(t, p.sent(), 1, "the queued prompt ran after the cancel")
	})
}

func TestStopReasons(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		reply reply
		stop  acp.StopReason
	}{
		{"model finished", reply{text: "Done", finish: "stop"}, acp.StopReasonEndTurn},
		{"output token limit", reply{text: "Cut sh", finish: "length"}, acp.StopReasonMaxTokens},
		{"content filter", reply{text: "I can't", finish: "content_filter"}, acp.StopReasonRefusal},
		// Crush stops a model that keeps making the same tool calls.
		{"repeated tool calls", use(tools.LSToolName, map[string]any{"path": "."}), acp.StopReasonMaxTurnRequests},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cwd := t.TempDir()
			script(t, cwd, func(request) reply { return tt.reply })
			h := connect(t, cwd, "")
			h.init(acp.ClientCapabilities{})
			stop, err := h.prompt(h.newSession().SessionId, acp.TextBlock("Go"))
			require.NoError(t, err)
			require.Equal(t, tt.stop, stop)
		})
	}

	t.Run("provider error", func(t *testing.T) {
		t.Parallel()
		cwd := t.TempDir()
		script(t, cwd, func(request) reply {
			return reply{text: "Half", finish: "insufficient_system_resource"}
		})
		h := connect(t, cwd, "")
		h.init(acp.ClientCapabilities{})
		_, err := h.prompt(h.newSession().SessionId, acp.TextBlock("Go"))
		require.Equal(t, -32603, code(t, err))
		require.ErrorContains(t, err, "Provider stopped the response", "the client is told why")
	})
}

// withPlugins runs a test in a project with the given plugins, once with Crush
// in the agent's process and once over a server. The model repeats prompts in
// brackets.
func withPlugins(t *testing.T, plugins map[string]string, test func(t *testing.T, h *harness)) {
	for name, open := range map[string]func(t *testing.T, cwd string) *harness{
		"in this process": func(t *testing.T, cwd string) *harness { return connect(t, cwd, "") },
		"over a server":   func(t *testing.T, cwd string) *harness { return connectServer(t, cwd, newCrushServer(t)) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cwd := t.TempDir()
			script(t, cwd, func(r request) reply { return say("[" + r.prompt() + "]") })
			dir := filepath.Join(cwd, ".crush", "plugins")
			require.NoError(t, os.MkdirAll(dir, 0o755))
			for name, source := range plugins {
				writeFile(t, filepath.Join(dir, name+".lua"), source)
			}
			test(t, open(t, cwd))
		})
	}
}

// What a plugin does with a prompt is between it and the user, and no error of
// the agent. The prompts it sends itself go to the thread they are about.
func TestPluginsAndPrompts(t *testing.T) {
	t.Parallel()
	withPlugins(t, map[string]string{
		"test": `
		crush.on("prompt", function(ev)
			if ev.prompt == "handled" then ev:deny() end
			if ev.prompt == "secret" then ev:deny("That has a secret in it.") end
		end)
		crush.on("turn_end", function(ev)
			if ev.text == "[test]" then assert(crush.agent.send("fix")) end
			if ev.text == "[later]" then later = true end
		end)
		crush.every(0.02, function()
			-- No event says which thread this is about.
			if later then later = false assert(crush.agent.send("now")) end
		end)`,
	}, func(t *testing.T, h *harness) {
		h.init(acp.ClientCapabilities{})
		first, second := h.newSession().SessionId, h.newSession().SessionId
		says := func(id acp.SessionId, want string) {
			t.Helper()
			eventually(t, func() bool { return chunks(h.client.updates(id), "agent_message_chunk") == want },
				"the thread does not say "+want)
		}
		for _, prompt := range []string{"handled", "secret", "test"} {
			stop, err := h.prompt(first, acp.TextBlock(prompt))
			require.NoError(t, err)
			require.Equal(t, acp.StopReasonEndTurn, stop)
		}
		says(first, "That has a secret in it.[test][fix]")
		_, err := h.prompt(second, acp.TextBlock("later"))
		require.NoError(t, err)
		says(second, "[later][now]")
		says(first, "That has a secret in it.[test][fix]")
	})
}

// The plugins start before the editor opens a thread, and what they say until
// then must not be lost: that is when it turns out that one does not load.
func TestPluginNotices(t *testing.T) {
	t.Parallel()
	plugins := map[string]string{
		"broken": `error("no good")`,
		"test": `
			crush.notify("Loading.")
			crush.on("start", function() crush.notify("Ready.", "success") end)
			crush.on("turn_end", function() crush.notify("") crush.notify("Look at this.", "warn") end)`,
	}
	noticesOf := func(h *harness, id acp.SessionId) (notices []string) {
		for _, u := range h.client.updates(id) {
			if u.Notice != nil {
				notices = append(notices, string(u.Notice.Severity)+": "+u.Notice.Title)
			}
		}
		return notices
	}
	withPlugins(t, plugins, func(t *testing.T, h *harness) {
		h.init(acp.ClientCapabilities{Session: &acp.ClientSessionCapabilities{Notices: &acp.NoticeCapabilities{}}})
		first := h.newSession().SessionId
		eventually(t, func() bool { return len(noticesOf(h, first)) == 3 }, "the thread did not get the early notices")
		require.ElementsMatch(t, []string{
			"info: Loading.",
			"info: Ready.",
			"error: Plugin broken did not load, see crush plugin check: broken.lua:1: no good",
		}, noticesOf(h, first))

		second := h.newSession().SessionId
		_, err := h.prompt(second, acp.TextBlock("hi"))
		require.NoError(t, err)
		eventually(t, func() bool { return len(noticesOf(h, second)) == 1 }, "the thread did not get the notice")
		require.Equal(t, []string{"warning: Look at this."}, noticesOf(h, second))
	})
	withPlugins(t, plugins, func(t *testing.T, h *harness) {
		h.init(acp.ClientCapabilities{})
		id := h.newSession().SessionId
		for range 2 {
			_, err := h.prompt(id, acp.TextBlock("hi"))
			require.NoError(t, err)
		}
		require.Empty(t, noticesOf(h, id), "the editor never said that it shows notices")
	})
}

func TestLoadSessionReplaysHistory(t *testing.T) {
	t.Parallel()
	cwd := t.TempDir()
	file := filepath.Join(cwd, "notes.txt")
	writeFile(t, file, "hello world\n")
	todos := tools.TodosParams{Todos: []tools.TodoItem{
		{Content: "Fix the greeting", Status: "completed", ActiveForm: "Fixing the greeting"},
		{Content: "Tell the user", Status: "in_progress", ActiveForm: "Telling the user"},
	}}
	script(t, cwd, func(r request) reply {
		switch len(r.steps()) {
		case 0:
			return reply{thinking: "Reading first", text: "Let me look.", calls: []call{
				{tools.ViewToolName, map[string]any{"file_path": file}},
			}}
		case 1:
			return use(tools.EditToolName, map[string]any{"file_path": file, "old_string": "world", "new_string": "ACP"})
		case 2:
			return use(tools.TodosToolName, todos)
		}
		return say("All done.")
	})

	first := connect(t, cwd, proto.WorkspacePermissionModeYolo)
	first.init(acp.ClientCapabilities{})
	id := first.newSession().SessionId
	stop, err := first.prompt(id, acp.TextBlock("Fix the greeting"))
	require.NoError(t, err)
	require.Equal(t, acp.StopReasonEndTurn, stop)
	require.True(t, has(first.client.updates(id), "plan"), "the plan was not sent as it changed")
	first.close()

	second := connect(t, cwd, "")
	second.init(acp.ClientCapabilities{})
	loaded, err := second.conn.LoadSession(second.ctx(), acp.LoadSessionRequest{
		SessionId:  id,
		Cwd:        cwd,
		McpServers: []acp.McpServer{},
	})
	require.NoError(t, err)
	require.Equal(t, acp.SessionModeId("normal"), loaded.Modes.CurrentModeId)
	require.Equal(t, "mock/mock-model", current(loaded.ConfigOptions, configModel))

	// Everything came before the response, in the order it happened, with
	// the plan and what the thread used of the context window last.
	updates := second.client.updates(id)
	var history []string
	for _, u := range updates {
		if k := kind(u); k != "available_commands_update" {
			history = append(history, k)
		}
	}
	require.Equal(t, []string{
		"user_message_chunk",
		"agent_thought_chunk", "agent_message_chunk",
		"tool_call", "tool_call_update",
		"tool_call", "tool_call_update",
		"agent_message_chunk",
		"plan",
		"usage_update",
	}, history)
	require.Equal(t, "Fix the greeting", chunks(updates, "user_message_chunk"))
	require.Equal(t, "Reading first", chunks(updates, "agent_thought_chunk"))
	require.Equal(t, "Let me look.All done.", chunks(updates, "agent_message_chunk"))

	edits := toolCalls(updates, acp.ToolKindEdit)
	require.Len(t, edits, 1)
	edited := callOf(updates, edits[0].ToolCallId)
	require.Equal(t, acp.ToolCallStatusCompleted, edited.status)
	require.Len(t, edited.content, 1)
	require.Equal(t, "hello ACP\n", edited.content[0].Diff.NewText)

	var plan *acp.SessionUpdatePlan
	for _, u := range updates {
		if u.Plan != nil {
			plan = u.Plan
		}
	}
	require.Equal(t, []acp.PlanEntry{
		{Content: "Fix the greeting", Priority: acp.PlanEntryPriorityMedium, Status: acp.PlanEntryStatusCompleted},
		{Content: "Tell the user", Priority: acp.PlanEntryPriorityMedium, Status: acp.PlanEntryStatusInProgress},
	}, plan.Entries)

	// The loaded session takes prompts again.
	stop, err = second.prompt(id, acp.TextBlock("Anything else?"))
	require.NoError(t, err)
	require.Equal(t, acp.StopReasonEndTurn, stop)
}

func TestListSessions(t *testing.T) {
	t.Parallel()
	cwd := t.TempDir()
	script(t, cwd, func(request) reply { return say("Hi") })
	h := connect(t, cwd, "")
	h.init(acp.ClientCapabilities{})

	created := make(map[acp.SessionId]bool)
	for range listPageSize + 1 {
		created[h.newSession().SessionId] = true
	}

	first, err := h.conn.ListSessions(h.ctx(), acp.ListSessionsRequest{Cwd: &cwd})
	require.NoError(t, err)
	require.Len(t, first.Sessions, listPageSize)
	require.NotNil(t, first.NextCursor)
	// A session started between two pages moves the others down the list,
	// which must not make the next page repeat or skip any.
	added := h.newSession().SessionId
	second, err := h.conn.ListSessions(h.ctx(), acp.ListSessionsRequest{Cwd: &cwd, Cursor: first.NextCursor})
	require.NoError(t, err)
	require.Nil(t, second.NextCursor)

	listed := make(map[acp.SessionId]bool)
	for _, s := range append(first.Sessions, second.Sessions...) {
		require.False(t, listed[s.SessionId], "a session was listed twice")
		listed[s.SessionId] = true
		require.Equal(t, cwd, s.Cwd)
		require.Equal(t, "New Session", *s.Title)
		_, err := time.Parse(time.RFC3339, *s.UpdatedAt)
		require.NoError(t, err)
	}
	delete(listed, added)
	require.Equal(t, created, listed)

	// Without a directory, the one the agent started in is listed.
	all, err := h.conn.ListSessions(h.ctx(), acp.ListSessionsRequest{})
	require.NoError(t, err)
	require.Len(t, all.Sessions, listPageSize)

	_, err = h.conn.ListSessions(h.ctx(), acp.ListSessionsRequest{Cwd: &cwd, Cursor: new("not a cursor")})
	require.Equal(t, -32602, code(t, err))
	_, err = h.conn.ListSessions(h.ctx(), acp.ListSessionsRequest{Cwd: new("relative/dir")})
	require.Equal(t, -32602, code(t, err))

	empty := t.TempDir()
	none, err := h.conn.ListSessions(h.ctx(), acp.ListSessionsRequest{Cwd: &empty})
	require.NoError(t, err)
	require.NotNil(t, none.Sessions)
	require.Empty(t, none.Sessions)
}

// Auto mode, which asks only when a classifier is unsure, is one of the
// modes a client can pick, so a project in it reports a mode the client
// knows.
func TestAutoMode(t *testing.T) {
	t.Parallel()
	cwd := t.TempDir()
	script(t, cwd, func(request) reply { return say("Hi") })
	h := connect(t, cwd, "")
	h.init(acp.ClientCapabilities{})
	require.NoError(t, h.setMode(h.newSession().SessionId, "auto"))

	modes := h.newSession().Modes
	require.Equal(t, acp.SessionModeId("auto"), modes.CurrentModeId)
	require.True(t, slices.ContainsFunc(modes.AvailableModes, func(m acp.SessionMode) bool {
		return m.Id == modes.CurrentModeId
	}), "the current mode is not one the client can pick")
}

func TestSetModeAndConfigOptions(t *testing.T) {
	t.Parallel()
	cwd := t.TempDir()
	script(t, cwd, func(r request) reply { return say("Using " + r.Model) })
	h := connect(t, cwd, "")
	h.init(acp.ClientCapabilities{})
	a := h.newSession().SessionId
	b := h.newSession().SessionId

	modes := func(id acp.SessionId) []acp.SessionModeId {
		var list []acp.SessionModeId
		for _, u := range h.client.updates(id) {
			if u.CurrentModeUpdate != nil {
				list = append(list, u.CurrentModeUpdate.CurrentModeId)
			}
		}
		return list
	}
	require.NoError(t, h.setMode(a, "yolo"))
	// The mode is the project's: the other session hears of it.
	eventually(t, func() bool { return len(modes(b)) == 1 }, "the other session was not told of the new mode")
	require.Equal(t, []acp.SessionModeId{"yolo"}, modes(b))
	require.Empty(t, modes(a), "the session that set the mode knows it")
	require.Equal(t, acp.SessionModeId("yolo"), h.newSession().Modes.CurrentModeId)
	require.Equal(t, -32602, code(t, h.setMode(a, "plan")))

	set := func(id, value string) ([]acp.SessionConfigOption, error) {
		resp, err := h.conn.SetSessionConfigOption(h.ctx(), acp.SetSessionConfigOptionRequest{
			ValueId: &acp.SetSessionConfigOptionValueId{
				SessionId: a,
				ConfigId:  acp.SessionConfigId(id),
				Value:     acp.SessionConfigValueId(value),
			},
		})
		return resp.ConfigOptions, err
	}
	options, err := set(configModel, "mock/mock-small")
	require.NoError(t, err)
	require.Equal(t, "mock/mock-small", current(options, configModel))
	require.Empty(t, current(options, configReasoning), "the small model has no effort levels")

	_, err = h.prompt(a, acp.TextBlock("Which model?"))
	require.NoError(t, err)
	require.Equal(t, "Using mock-small", chunks(h.client.updates(a), "agent_message_chunk"))

	options, err = set(configModel, "mock/mock-model")
	require.NoError(t, err)
	require.Equal(t, "low", current(options, configReasoning))
	options, err = set(configReasoning, "high")
	require.NoError(t, err)
	require.Equal(t, "high", current(options, configReasoning))
	require.Equal(t, "mock/mock-model", current(options, configModel))

	for _, bad := range [][2]string{
		{configReasoning, "extreme"},
		{configModel, "mock/nope"},
		{"temperature", "hot"},
	} {
		_, err := set(bad[0], bad[1])
		require.Equal(t, -32602, code(t, err), "%s=%s", bad[0], bad[1])
	}
}

func TestPromptContent(t *testing.T) {
	t.Parallel()
	cwd := t.TempDir()
	writeFile(t, filepath.Join(cwd, "ref.txt"), "linked-file-content")
	p := script(t, cwd, func(request) reply { return say("Seen") })
	h := connect(t, cwd, "")
	h.init(acp.ClientCapabilities{})
	id := h.newSession().SessionId

	var img bytes.Buffer
	require.NoError(t, png.Encode(&img, image.NewRGBA(image.Rect(0, 0, 1, 1))))
	data := base64.StdEncoding.EncodeToString(img.Bytes())
	audio := base64.StdEncoding.EncodeToString([]byte("RIFF-not-really-a-wav"))
	stop, err := h.prompt(id,
		acp.TextBlock("Compare "),
		acp.ResourceLinkBlock("ref.txt", fileURI(cwd, "ref.txt")),
		acp.TextBlock(" with "),
		acp.ResourceBlock(acp.EmbeddedResourceResource{TextResourceContents: &acp.TextResourceContents{
			Uri:  "file:///elsewhere/snippet.go",
			Text: "embedded-snippet-content",
		}}),
		acp.ImageBlock(data, "image/png"),
		acp.AudioBlock(audio, "audio/wav"),
	)
	require.NoError(t, err)
	require.Equal(t, acp.StopReasonEndTurn, stop)

	sent := p.sent()
	require.Len(t, sent, 1)
	prompt := sent[0].prompt()
	require.Contains(t, prompt, "Compare @ref.txt with @"+filepath.FromSlash("/elsewhere/snippet.go"))
	require.Contains(t, prompt, "linked-file-content", "the linked file is attached")
	require.Contains(t, prompt, "embedded-snippet-content", "the embedded resource is attached")
	require.Contains(t, sent[0].body, data, "the image is attached")
	require.Contains(t, sent[0].body, audio, "the audio is attached")
}

func TestSlashCommand(t *testing.T) {
	t.Parallel()
	cwd := t.TempDir()
	writeFile(t, filepath.Join(cwd, ".crush", "commands", "greet.md"), "Say hello to $NAME in one word.")
	p := script(t, cwd, func(request) reply { return say("Hello") })
	h := connect(t, cwd, "")
	h.init(acp.ClientCapabilities{})
	id := h.newSession().SessionId

	var greet acp.AvailableCommand
	eventually(t, func() bool {
		for _, u := range h.client.updates(id) {
			if u.AvailableCommandsUpdate == nil {
				continue
			}
			for _, c := range u.AvailableCommandsUpdate.AvailableCommands {
				if c.Name == "project:greet" {
					greet = c
					return true
				}
			}
		}
		return false
	}, "the command was never offered")
	require.Equal(t, "Say hello to $NAME in one word.", greet.Description)
	require.Equal(t, "NAME", greet.Input.Unstructured.Hint)

	stop, err := h.prompt(id, acp.TextBlock("/project:greet World"))
	require.NoError(t, err)
	require.Equal(t, acp.StopReasonEndTurn, stop)
	prompt := p.sent()[0].prompt()
	require.Contains(t, prompt, "Say hello to World in one word.")
	require.NotContains(t, prompt, "/project:greet")

	// A prompt naming no command is sent as it is.
	_, err = h.prompt(id, acp.TextBlock("/nope keep this"))
	require.NoError(t, err)
	require.Contains(t, p.sent()[1].prompt(), "/nope keep this")
}

func TestQuestions(t *testing.T) {
	t.Parallel()
	question := tools.QuestionParams{Questions: []tools.QuestionItem{{
		Type:        "single_choice",
		Question:    "Which color?",
		Description: "Pick one.",
		Choices:     []tools.QuestionChoice{{ID: "red", Label: "Red"}, {ID: "blue", Label: "Blue"}},
	}}}
	asking := acp.ClientCapabilities{Elicitation: &acp.ElicitationCapabilities{Form: &acp.ElicitationFormCapabilities{}}}

	t.Run("a client without forms is never asked", func(t *testing.T) {
		t.Parallel()
		cwd := t.TempDir()
		p := script(t, cwd, func(request) reply { return say("No questions") })
		h := connect(t, cwd, "")
		h.init(acp.ClientCapabilities{})
		stop, err := h.prompt(h.newSession().SessionId, acp.TextBlock("Ask me"))
		require.NoError(t, err)
		require.Equal(t, acp.StopReasonEndTurn, stop)
		require.False(t, p.sent()[0].offers(tools.QuestionToolName))
	})

	t.Run("a client with forms answers", func(t *testing.T) {
		t.Parallel()
		cwd := t.TempDir()
		p := script(t, cwd, func(r request) reply {
			if r.last() == "" {
				return use(tools.QuestionToolName, question)
			}
			return say("Noted")
		})
		h := connect(t, cwd, "")
		h.client.setAnswer(func(_ context.Context, req acp.CreateElicitationRequest) acp.CreateElicitationResponse {
			content := make(map[string]acp.ElicitationContentValue)
			for key := range req.Form.RequestedSchema.Properties {
				content[key] = acp.ElicitationContentValue{String: new(acp.ElicitationContentValueString("blue"))}
			}
			return acp.CreateElicitationResponse{Accept: &acp.CreateElicitationAccept{Content: content}}
		})
		h.init(asking)
		id := h.newSession().SessionId

		stop, err := h.prompt(id, acp.TextBlock("Ask me"))
		require.NoError(t, err)
		require.Equal(t, acp.StopReasonEndTurn, stop)
		require.True(t, p.sent()[0].offers(tools.QuestionToolName))

		asked := h.client.elicitations()
		require.Len(t, asked, 1)
		form := asked[0].Form
		require.NotNil(t, form)
		require.Equal(t, id, form.Session.SessionId)
		calls := toolCalls(h.client.updates(id), acp.ToolKindOther)
		require.Len(t, calls, 1)
		require.Equal(t, calls[0].ToolCallId, *form.Session.ToolCallId)
		require.Len(t, form.RequestedSchema.Properties, 1)
		for _, field := range form.RequestedSchema.Properties {
			require.NotNil(t, field.String)
			require.Equal(t, "Which color?", *field.String.Title)
			require.Equal(t, []acp.EnumOption{{Const: "red", Title: "Red"}, {Const: "blue", Title: "Blue"}}, field.String.OneOf)
		}
		require.Contains(t, p.sent()[1].body, "Blue", "the answer reached the model")
	})

	t.Run("a declined question ends the turn instead of blocking it", func(t *testing.T) {
		t.Parallel()
		cwd := t.TempDir()
		p := script(t, cwd, func(r request) reply {
			if r.last() == "" {
				return use(tools.QuestionToolName, question)
			}
			return say("Fine")
		})
		h := connect(t, cwd, "")
		h.client.setAnswer(func(context.Context, acp.CreateElicitationRequest) acp.CreateElicitationResponse {
			return acp.CreateElicitationResponse{Decline: &acp.CreateElicitationDecline{}}
		})
		h.init(asking)
		id := h.newSession().SessionId
		stop, err := h.prompt(id, acp.TextBlock("Ask me"))
		require.NoError(t, err)
		require.Equal(t, acp.StopReasonEndTurn, stop)
		require.Len(t, h.client.elicitations(), 1)
		// As when the question is dismissed in the TUI.
		require.Len(t, p.sent(), 1, "the model was asked again")
		calls := toolCalls(h.client.updates(id), acp.ToolKindOther)
		require.Len(t, calls, 1)
		require.Equal(t, acp.ToolCallStatusFailed, callOf(h.client.updates(id), calls[0].ToolCallId).status)
	})

	t.Run("a cancelled turn withdraws its form", func(t *testing.T) {
		t.Parallel()
		cwd := t.TempDir()
		p := script(t, cwd, func(request) reply { return use(tools.QuestionToolName, question) })
		h := connect(t, cwd, "")
		asked, withdrawn := make(chan struct{}), make(chan struct{})
		h.client.setAnswer(func(ctx context.Context, _ acp.CreateElicitationRequest) acp.CreateElicitationResponse {
			close(asked)
			<-ctx.Done()
			close(withdrawn)
			return acp.CreateElicitationResponse{Cancel: &acp.CreateElicitationCancel{}}
		})
		h.init(asking)
		id := h.newSession().SessionId
		done := promptAsync(h, id, "Ask me")
		select {
		case <-asked:
		case <-time.After(timeout):
			t.Fatal("the question was never asked")
		}
		require.NoError(t, h.conn.Cancel(h.ctx(), acp.CancelNotification{SessionId: id}))
		requireStop(t, done, acp.StopReasonCancelled)
		select {
		case <-withdrawn:
		case <-time.After(timeout):
			t.Fatal("the form of the cancelled turn was left open")
		}
		require.Len(t, p.sent(), 1, "the model was asked again")
	})
}

// A subagent's tool calls show in the thread that started it, as calls of
// their own, which its permission requests name; nothing reports the
// subagent's own session.
func TestSubagentToolCalls(t *testing.T) {
	t.Parallel()
	cwd := t.TempDir()
	outside := t.TempDir()
	writeFile(t, filepath.Join(outside, "marker.txt"), "")
	script(t, cwd, func(r request) reply {
		parent := r.offers(crushagent.AgentToolName)
		switch {
		case parent && r.last() == "":
			return use(crushagent.AgentToolName, map[string]any{"prompt": "List the files in " + outside})
		case parent:
			return say("The subagent is done")
		case r.last() == "":
			// Listing outside the project asks for permission.
			return use(tools.LSToolName, map[string]any{"path": outside})
		}
		return say("Listed")
	})
	h := connect(t, cwd, "")
	h.init(acp.ClientCapabilities{})
	id := h.newSession().SessionId

	stop, err := h.prompt(id, acp.TextBlock("Delegate"))
	require.NoError(t, err)
	require.Equal(t, acp.StopReasonEndTurn, stop)

	updates := h.client.updates(id)
	subagents := toolCalls(updates, acp.ToolKindThink)
	require.Len(t, subagents, 1)
	listed := toolCalls(updates, acp.ToolKindRead)
	require.Len(t, listed, 1, "the subagent's tool call was not shown")
	require.True(t, strings.HasPrefix(listed[0].Title, "Subagent: "), "the subagent's call is not marked: %q", listed[0].Title)
	perms := h.client.permissionRequests()
	require.Len(t, perms, 1)
	require.Equal(t, id, perms[0].SessionId)
	require.Equal(t, listed[0].ToolCallId, perms[0].ToolCall.ToolCallId)
	eventually(t, func() bool {
		return callOf(h.client.updates(id), listed[0].ToolCallId).status == acp.ToolCallStatusCompleted
	}, "the subagent's call never finished")
	require.Equal(t, acp.ToolCallStatusCompleted, callOf(updates, subagents[0].ToolCallId).status)
	for _, n := range h.client.notifications() {
		require.Equal(t, id, n.SessionId, "the subagent's session was reported")
	}
}

// The MCP servers a client sends belong to the sessions that sent them:
// the model gets their tools there and in no other session, sessions
// sending the same server share one copy, which stops once the last of
// them closes, and no config file gets them.
func TestSessionMCPServers(t *testing.T) {
	t.Parallel()
	cwd := t.TempDir()
	p := script(t, cwd, func(request) reply { return say("Hi") })
	probe := mcpProbe(t)
	h := connect(t, cwd, "")
	h.init(acp.ClientCapabilities{})
	first, name := h.newSessionWithMCP(probe.URL)
	second, _ := h.newSessionWithMCP(probe.URL)
	without := h.newSession().SessionId

	for _, id := range []acp.SessionId{first, second, without} {
		stop, err := h.prompt(id, acp.TextBlock("Hi"))
		require.NoError(t, err)
		require.Equal(t, acp.StopReasonEndTurn, stop)
	}
	echo := mcpname.Tool(name, "echo")
	sent := p.sent()
	require.Len(t, sent, 3)
	require.True(t, sent[0].offers(echo), "the session's MCP tools are missing")
	require.True(t, sent[1].offers(echo), "the session sharing the MCP server lacks its tools")
	require.False(t, sent[2].offers(echo), "another session got the MCP tools")
	require.Equal(t, []string{name}, mcpServersAt(probe.URL), "each session runs its own copy of the server")

	server := mcpStates()[name]
	_, err := h.conn.CloseSession(h.ctx(), acp.CloseSessionRequest{SessionId: first})
	require.NoError(t, err)
	require.NoError(t, server.Client.Ping(h.ctx(), nil), "the server stopped while a session still used it")
	_, err = h.conn.CloseSession(h.ctx(), acp.CloseSessionRequest{SessionId: second})
	require.NoError(t, err)
	require.Error(t, server.Client.Ping(h.ctx(), nil), "the server outlived the sessions that sent it")

	for _, path := range []string{
		filepath.Join(cwd, "crush.json"),
		filepath.Join(cwd, ".crush", "crush.json"),
		config.GlobalConfig(),
		config.GlobalConfigData(),
	} {
		if data, err := os.ReadFile(path); err == nil {
			require.NotContains(t, string(data), probe.URL, "the MCP server was written to %s", path)
		}
	}
}

// Closing a session cancels its turn, as session/cancel would, and leaves
// it unknown to requests until the client loads it again. Closing a
// session that is not open succeeds.
func TestCloseSession(t *testing.T) {
	t.Parallel()
	cwd := t.TempDir()
	script(t, cwd, func(request) reply {
		return reply{text: "Working on it", hold: make(chan struct{})}
	})
	h := connect(t, cwd, "")
	require.NotNil(t, h.init(acp.ClientCapabilities{}).AgentCapabilities.SessionCapabilities.Close)
	id := h.newSession().SessionId

	done := promptAsync(h, id, "Take your time")
	eventually(t, func() bool {
		return chunks(h.client.updates(id), "agent_message_chunk") == "Working on it"
	}, "the reply never streamed")
	_, err := h.conn.CloseSession(h.ctx(), acp.CloseSessionRequest{SessionId: id})
	require.NoError(t, err)
	requireStop(t, done, acp.StopReasonCancelled)

	_, err = h.conn.CloseSession(h.ctx(), acp.CloseSessionRequest{SessionId: id})
	require.NoError(t, err)
	_, err = h.prompt(id, acp.TextBlock("Still there?"))
	require.Equal(t, -32002, code(t, err))

	_, err = h.conn.LoadSession(h.ctx(), acp.LoadSessionRequest{SessionId: id, Cwd: cwd, McpServers: []acp.McpServer{}})
	require.NoError(t, err)
	require.NoError(t, h.setMode(id, "yolo"), "the session loaded again is not open")
}

func TestAuthRequired(t *testing.T) {
	t.Parallel()
	cwd := t.TempDir()
	// Only the built-in providers are left, and they need credentials.
	writeFile(t, filepath.Join(cwd, "crush.json"), `{"options": {"disable_provider_auto_update": true}}`)
	h := connect(t, cwd, "")
	init := h.init(acp.ClientCapabilities{})
	if len(init.AuthMethods) == 0 {
		t.Skip("the environment configures a provider, as with an API key variable")
	}
	require.Len(t, init.AuthMethods, 1)
	method := init.AuthMethods[0].Agent
	require.NotNil(t, method)
	require.Contains(t, *method.Description, "crush login")

	_, err := h.conn.NewSession(h.ctx(), acp.NewSessionRequest{Cwd: cwd, McpServers: []acp.McpServer{}})
	require.Equal(t, -32000, code(t, err))
	_, err = h.conn.Authenticate(h.ctx(), acp.AuthenticateRequest{MethodId: method.Id})
	require.Equal(t, -32000, code(t, err))
	_, err = h.conn.Authenticate(h.ctx(), acp.AuthenticateRequest{MethodId: "nope"})
	require.Equal(t, -32602, code(t, err))

	// Signing in outside ACP, then authenticating, lets sessions start.
	p := script(t, cwd, func(request) reply { return say("Signed in") })
	_, err = h.conn.Authenticate(h.ctx(), acp.AuthenticateRequest{MethodId: method.Id})
	require.NoError(t, err)
	stop, err := h.prompt(h.newSession().SessionId, acp.TextBlock("Hi"))
	require.NoError(t, err)
	require.Equal(t, acp.StopReasonEndTurn, stop)
	require.Len(t, p.sent(), 1)
}

// Requests naming a session that does not exist, or is not open, get the
// spec's error for it, which names the session.
func TestUnknownSessions(t *testing.T) {
	t.Parallel()
	cwd := t.TempDir()
	script(t, cwd, func(request) reply { return say("Hi") })
	h := connect(t, cwd, "")
	h.init(acp.ClientCapabilities{})
	const id = acp.SessionId("no-such-session")
	unknown := func(err error) {
		t.Helper()
		var re *acp.RequestError
		require.ErrorAs(t, err, &re)
		require.Equal(t, -32002, re.Code)
		require.JSONEq(t, `{"sessionId":"no-such-session"}`, string(re.Data))
	}

	_, err := h.prompt(id, acp.TextBlock("Hi"))
	unknown(err)
	unknown(h.setMode(id, "yolo"))
	_, err = h.conn.SetSessionConfigOption(h.ctx(), acp.SetSessionConfigOptionRequest{
		ValueId: &acp.SetSessionConfigOptionValueId{SessionId: id, ConfigId: configReasoning, Value: "high"},
	})
	unknown(err)
	_, err = h.conn.LoadSession(h.ctx(), acp.LoadSessionRequest{SessionId: id, Cwd: cwd, McpServers: []acp.McpServer{}})
	unknown(err)
}

func TestUnknownMethods(t *testing.T) {
	t.Parallel()
	cwd := t.TempDir()
	store, err := config.Init(t.Context(), cwd, "", false)
	require.NoError(t, err)
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	served := make(chan error, 1)
	go func() { served <- Serve(context.Background(), inR, outW, Options{Config: store}) }()

	lines := make(chan string)
	go func() {
		defer close(lines)
		scanner := bufio.NewScanner(outR)
		for scanner.Scan() {
			lines <- scanner.Text()
		}
		if err := scanner.Err(); err != nil {
			t.Errorf("read output: %v", err)
		}
	}()
	for _, msg := range []string{
		// Notifications nobody knows are ignored.
		`{"jsonrpc":"2.0","method":"_crush/ping","params":{}}`,
		`{"jsonrpc":"2.0","method":"session/frobnicated","params":{}}`,
		`{"jsonrpc":"2.0","id":1,"method":"_crush/nope","params":{}}`,
		`{"jsonrpc":"2.0","id":2,"method":"session/frobnicate","params":{}}`,
		`{"jsonrpc":"2.0","id":3,"method":"initialize","params":{"protocolVersion":1,"clientCapabilities":{}}}`,
	} {
		_, err := io.WriteString(inW, msg+"\n")
		require.NoError(t, err)
	}

	type response struct {
		ID     int             `json:"id"`
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Code int `json:"code"`
		} `json:"error"`
	}
	got := make(map[int]response)
	for range 3 {
		select {
		case line := <-lines:
			var r response
			require.NoError(t, json.Unmarshal([]byte(line), &r), line)
			got[r.ID] = r
		case <-time.After(timeout):
			t.Fatal("no response")
		}
	}
	require.Equal(t, -32601, got[1].Error.Code)
	require.Equal(t, -32601, got[2].Error.Code)
	require.Nil(t, got[3].Error)
	require.Contains(t, string(got[3].Result), `"protocolVersion":1`)

	require.NoError(t, inW.Close())
	select {
	case err := <-served:
		require.NoError(t, err)
	case <-time.After(timeout):
		t.Fatal("the agent did not shut down")
	}
	require.NoError(t, outW.Close())
	for line := range lines {
		t.Errorf("unexpected output: %s", line)
	}
}

// Closing the agent's input ends everything it started. It runs alone, as
// it counts the goroutines of the whole process.
func TestShutdownOnEOFLeavesNothingRunning(t *testing.T) {
	session := func() {
		cwd := t.TempDir()
		p := script(t, cwd, func(r request) reply {
			if r.last() == "" {
				return use(tools.BashToolName, map[string]any{
					"command":           "sleep 300",
					"description":       "Wait a while",
					"run_in_background": true,
				})
			}
			return say("Started")
		})
		probe := mcpProbe(t)
		h := connect(t, cwd, proto.WorkspacePermissionModeYolo)
		h.init(acp.ClientCapabilities{})
		id, name := h.newSessionWithMCP(probe.URL)
		server := mcpStates()[name]
		stop, err := h.prompt(id, acp.TextBlock("Wait"))
		require.NoError(t, err)
		require.Equal(t, acp.StopReasonEndTurn, stop)
		h.close()
		// This test runs alone, so Crush closes the MCP servers it shares
		// between workspaces.
		require.Error(t, server.Client.Ping(h.ctx(), nil), "the session's MCP server is still connected")
		p.CloseClientConnections()
		p.Close()
		probe.CloseClientConnections()
		probe.Close()
	}
	// The first run starts what lives as long as the process does.
	session()
	defer goleak.VerifyNone(t, goleak.IgnoreCurrent())
	session()
}

// A panic in a handler becomes an internal error for that request alone.
func TestRecoverTo(t *testing.T) {
	t.Parallel()
	handler := func() (err error) {
		defer recoverTo(&err)
		panic("boom")
	}
	err := handler()
	require.Equal(t, -32603, code(t, err))
	require.ErrorContains(t, err, "boom")
}

func TestMain(m *testing.M) {
	// Keep the tests off the network: the provider list is never fetched.
	_ = os.Setenv("CRUSH_DISABLE_PROVIDER_AUTO_UPDATE", "1")
	// Keep them off the user's own config too, which signing out writes.
	global, err := os.MkdirTemp("", "crush-acp-global")
	if err != nil {
		panic(err)
	}
	_ = os.Setenv("CRUSH_GLOBAL_CONFIG", global)
	_ = os.Setenv("CRUSH_GLOBAL_DATA", global)
	code := m.Run()
	_ = os.RemoveAll(global)
	os.Exit(code)
}

// An editor that can run Crush in a terminal is offered the sign-in of
// each platform there. Signing out from the editor removes what signing in
// stored, and the turns after it need a sign-in again. It runs alone, as
// it writes the global config every test reads.
func TestSignInAndOut(t *testing.T) {
	cwd := t.TempDir()
	p := script(t, cwd, func(request) reply { return say("Hi") })
	// The project's provider signs in, and has no key of its own.
	cfg := readFile(t, filepath.Join(cwd, "crush.json"))
	writeFile(t, filepath.Join(cwd, "crush.json"), strings.Replace(cfg, `"api_key": "test",`, `"auth": {"kind": "oauth", "issuer": "https://auth.example.com", "client_id": "crush"},`, 1))
	data := config.GlobalConfigData()
	writeFile(t, data, `{"providers": {"mock": {"api_key": "test", "oauth": {"access_token": "test", "refresh_token": "r", "expires_in": 3600, "expires_at": 4102444800}}}}`)
	t.Cleanup(func() { _ = os.Remove(data) })

	h := connect(t, cwd, "")
	init := h.init(acp.ClientCapabilities{Auth: acp.AuthCapabilities{Terminal: true}})
	require.NotNil(t, init.AgentCapabilities.Auth.Logout)
	var terminal []acp.AuthMethodTerminalInline
	for _, m := range init.AuthMethods {
		if m.Terminal != nil {
			terminal = append(terminal, *m.Terminal)
		}
	}
	require.Len(t, terminal, len(loginPlatforms))
	require.Equal(t, []string{"login", "hyper"}, terminal[0].Args)
	require.Empty(t, connect(t, cwd, "").init(acp.ClientCapabilities{}).AuthMethods, "a client without terminals was offered terminal sign-in")

	id := h.newSession().SessionId
	stop, err := h.prompt(id, acp.TextBlock("Hi"))
	require.NoError(t, err)
	require.Equal(t, acp.StopReasonEndTurn, stop)

	_, err = h.conn.Logout(h.ctx(), acp.LogoutRequest{})
	require.NoError(t, err)
	stored := readFile(t, data)
	require.NotContains(t, stored, "oauth")
	require.NotContains(t, stored, "api_key")
	_, err = h.prompt(id, acp.TextBlock("Still there?"))
	require.Equal(t, -32000, code(t, err), "a turn ran after signing out")
	require.Len(t, p.sent(), 1)
}

// Resuming a session opens it without replaying it, and the turns after
// carry on from what the client already shows. Deleting one removes it,
// cancelling its turn; deleting one that does not exist succeeds.
func TestResumeAndDeleteSessions(t *testing.T) {
	t.Parallel()
	cwd := t.TempDir()
	script(t, cwd, func(r request) reply {
		if strings.Contains(r.prompt(), "Take your time") {
			return reply{text: "Working on it", hold: make(chan struct{})}
		}
		return say("Hi")
	})
	h := connect(t, cwd, "")
	caps := h.init(acp.ClientCapabilities{}).AgentCapabilities.SessionCapabilities
	require.NotNil(t, caps.Resume)
	require.NotNil(t, caps.Delete)
	id := h.newSession().SessionId
	stop, err := h.prompt(id, acp.TextBlock("Hi"))
	require.NoError(t, err)
	require.Equal(t, acp.StopReasonEndTurn, stop)
	_, err = h.conn.CloseSession(h.ctx(), acp.CloseSessionRequest{SessionId: id})
	require.NoError(t, err)

	resumed, err := h.conn.ResumeSession(h.ctx(), acp.ResumeSessionRequest{SessionId: id, Cwd: cwd})
	require.NoError(t, err)
	require.NotNil(t, resumed.Modes)
	require.Equal(t, "Hi", chunks(h.client.updates(id), "agent_message_chunk"), "the resumed session was replayed")
	stop, err = h.prompt(id, acp.TextBlock("Again"))
	require.NoError(t, err)
	require.Equal(t, acp.StopReasonEndTurn, stop)
	require.Equal(t, "HiHi", chunks(h.client.updates(id), "agent_message_chunk"))
	_, err = h.conn.ResumeSession(h.ctx(), acp.ResumeSessionRequest{SessionId: "no-such-session", Cwd: cwd})
	require.Equal(t, -32002, code(t, err))

	done := promptAsync(h, id, "Take your time")
	eventually(t, func() bool {
		return strings.HasSuffix(chunks(h.client.updates(id), "agent_message_chunk"), "Working on it")
	}, "the reply never streamed")
	_, err = h.conn.DeleteSession(h.ctx(), acp.DeleteSessionRequest{SessionId: id})
	require.NoError(t, err)
	requireStop(t, done, acp.StopReasonCancelled)
	list, err := h.conn.ListSessions(h.ctx(), acp.ListSessionsRequest{Cwd: &cwd})
	require.NoError(t, err)
	require.Empty(t, list.Sessions)
	_, err = h.conn.LoadSession(h.ctx(), acp.LoadSessionRequest{SessionId: id, Cwd: cwd, McpServers: []acp.McpServer{}})
	require.Equal(t, -32002, code(t, err))
	_, err = h.conn.DeleteSession(h.ctx(), acp.DeleteSessionRequest{SessionId: "no-such-session"})
	require.NoError(t, err)
}

// Requests before initialize are refused, as the spec asks.
func TestRequestsBeforeInitialize(t *testing.T) {
	t.Parallel()
	cwd := t.TempDir()
	script(t, cwd, func(request) reply { return say("Hi") })
	h := connect(t, cwd, "")
	_, err := h.conn.NewSession(h.ctx(), acp.NewSessionRequest{Cwd: cwd, McpServers: []acp.McpServer{}})
	require.Equal(t, -32600, code(t, err))
	_, err = h.conn.ListSessions(h.ctx(), acp.ListSessionsRequest{})
	require.Equal(t, -32600, code(t, err))
	h.init(acp.ClientCapabilities{})
	h.newSession()
}

// The system prompt of the session is the agent's own, with what the
// client asked added to it, or replacing it.
func TestSystemPrompt(t *testing.T) {
	t.Parallel()
	cwd := t.TempDir()
	p := script(t, cwd, func(request) reply { return say("Hi") })
	h := connect(t, cwd, "")
	caps := h.init(acp.ClientCapabilities{}).AgentCapabilities.SessionCapabilities
	require.NotNil(t, caps.SystemPrompt)
	require.NotNil(t, caps.SystemPrompt.Mode.Override)
	system := func(mode acp.SystemPromptMode, blocks ...acp.ContentBlock) (string, error) {
		t.Helper()
		resp, err := h.conn.NewSession(h.ctx(), acp.NewSessionRequest{Cwd: cwd, McpServers: []acp.McpServer{}, SystemPrompt: &acp.SystemPrompt{Mode: mode, Content: blocks}})
		if err != nil {
			return "", err
		}
		stop, err := h.prompt(resp.SessionId, acp.TextBlock("Hi"))
		require.NoError(t, err)
		require.Equal(t, acp.StopReasonEndTurn, stop)
		sent := p.sent()
		var text string
		require.NoError(t, json.Unmarshal(sent[len(sent)-1].Messages[0].Content, &text))
		require.Equal(t, "system", sent[len(sent)-1].Messages[0].Role)
		return text, nil
	}

	appended, err := system(acp.SystemPromptModeAppend, acp.TextBlock("Always answer in French."))
	require.NoError(t, err)
	require.True(t, strings.HasSuffix(appended, "Always answer in French."))
	require.Greater(t, len(appended), len("Always answer in French."), "the agent's own prompt is gone")

	replaced, err := system(acp.SystemPromptModeOverride, acp.TextBlock("You are a pirate."))
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(replaced, "You are a pirate."), replaced[:min(200, len(replaced))])
	require.NotContains(t, replaced, appended[:100])

	_, err = system(acp.SystemPromptModeAppend)
	require.Equal(t, -32602, code(t, err))
	_, err = system(acp.SystemPromptModeAppend, acp.ImageBlock("aGk=", "image/png"))
	require.Equal(t, -32602, code(t, err))
	_, err = system("shout", acp.TextBlock("Hi"))
	require.Equal(t, -32602, code(t, err))
}

// The tools read the directories the client adds to a session without
// asking, as they read the working directory, while other directories
// still ask.
func TestAdditionalDirectories(t *testing.T) {
	t.Parallel()
	cwd, extra, other := t.TempDir(), t.TempDir(), t.TempDir()
	writeFile(t, filepath.Join(extra, "shared.txt"), "shared\n")
	writeFile(t, filepath.Join(other, "secret.txt"), "secret\n")
	script(t, cwd, func(r request) reply {
		switch len(r.steps()) {
		case 0:
			return use(tools.ViewToolName, map[string]any{"file_path": filepath.Join(extra, "shared.txt")})
		case 1:
			return use(tools.ViewToolName, map[string]any{"file_path": filepath.Join(other, "secret.txt")})
		}
		return say("Done")
	})
	h := connect(t, cwd, "")
	require.NotNil(t, h.init(acp.ClientCapabilities{}).AgentCapabilities.SessionCapabilities.AdditionalDirectories)
	_, err := h.conn.NewSession(h.ctx(), acp.NewSessionRequest{Cwd: cwd, McpServers: []acp.McpServer{}, AdditionalDirectories: []string{"relative"}})
	require.Equal(t, -32602, code(t, err))
	resp, err := h.conn.NewSession(h.ctx(), acp.NewSessionRequest{Cwd: cwd, McpServers: []acp.McpServer{}, AdditionalDirectories: []string{extra}})
	require.NoError(t, err)

	stop, err := h.prompt(resp.SessionId, acp.TextBlock("Read both"))
	require.NoError(t, err)
	require.Equal(t, acp.StopReasonEndTurn, stop)
	perms := h.client.permissionRequests()
	require.Len(t, perms, 1, "only the file outside the session's directories asks")
	asked := callOf(h.client.updates(resp.SessionId), perms[0].ToolCall.ToolCallId)
	require.Equal(t, []acp.ToolCallLocation{{Path: filepath.Join(other, "secret.txt")}}, asked.locations)

	list, err := h.conn.ListSessions(h.ctx(), acp.ListSessionsRequest{Cwd: &cwd})
	require.NoError(t, err)
	require.Len(t, list.Sessions, 1)
	require.Equal(t, []string{extra}, list.Sessions[0].AdditionalDirectories)
}

// A client that reads and writes files for the agent shows it the changes
// the user has not saved, and saves what it edits.
func TestFilesThroughTheClient(t *testing.T) {
	t.Parallel()
	// The project is reached through a link, as macOS's temporary
	// directory is: the client knows its buffer by the path it opened.
	cwd := filepath.Join(t.TempDir(), "project")
	require.NoError(t, os.Symlink(t.TempDir(), cwd))
	file := filepath.Join(cwd, "notes.txt")
	writeFile(t, file, "hello world\n")
	p := script(t, cwd, editTurn(file, [2]string{"unsaved", "saved"}))
	h := connect(t, cwd, "")
	h.client.buffers = map[string]string{file: "hello unsaved world\n"}
	h.init(acp.ClientCapabilities{Fs: acp.FileSystemCapabilities{ReadTextFile: true, WriteTextFile: true}})
	id := h.newSession().SessionId

	stop, err := h.prompt(id, acp.TextBlock("Save it"))
	require.NoError(t, err)
	require.Equal(t, acp.StopReasonEndTurn, stop)
	require.Contains(t, p.sent()[1].body, "hello unsaved world", "the agent did not see the unsaved change")
	require.Equal(t, "hello saved world\n", readFile(t, file))
	h.client.mu.Lock()
	defer h.client.mu.Unlock()
	require.Contains(t, h.client.reads, file)
	require.Equal(t, []string{file}, h.client.writes)
}

// A client with terminals runs the commands the user approved in one,
// shown in the tool call. Commands nobody approved, and commands whose
// words only the shell knows, run in Crush, which blocks what it must.
func TestCommandsInTheClientsTerminal(t *testing.T) {
	t.Parallel()
	run := func(t *testing.T, mode proto.WorkspacePermissionMode, command string) (*harness, *provider, acp.SessionId) {
		t.Helper()
		cwd := t.TempDir()
		p := script(t, cwd, func(r request) reply {
			if r.last() == "" {
				return use(tools.BashToolName, map[string]any{"command": command, "description": "Run it"})
			}
			return say("Done")
		})
		h := connect(t, cwd, mode)
		h.init(acp.ClientCapabilities{Terminal: true})
		id := h.newSession().SessionId
		stop, err := h.prompt(id, acp.TextBlock("Run it"))
		require.NoError(t, err)
		require.Equal(t, acp.StopReasonEndTurn, stop)
		return h, p, id
	}

	t.Run("an approved command runs in the terminal", func(t *testing.T) {
		t.Parallel()
		h, p, id := run(t, "", "echo hi-from-the-editor")
		h.client.mu.Lock()
		require.Equal(t, []string{shellArgs + " echo hi-from-the-editor"}, h.client.commands)
		require.Equal(t, []string{"term-1"}, h.client.released)
		h.client.mu.Unlock()
		require.Contains(t, p.sent()[1].body, "hi-from-the-editor")
		calls := toolCalls(h.client.updates(id), acp.ToolKindExecute)
		require.Len(t, calls, 1)
		ran := callOf(h.client.updates(id), calls[0].ToolCallId)
		require.Equal(t, acp.ToolCallStatusCompleted, ran.status)
		require.Len(t, ran.content, 1)
		require.NotNil(t, ran.content[0].Terminal)
		require.Equal(t, "term-1", string(ran.content[0].Terminal.TerminalId))
	})

	for name, tc := range map[string]struct {
		mode    proto.WorkspacePermissionMode
		command string
	}{
		"yolo runs in crush":                  {proto.WorkspacePermissionModeYolo, "echo hi"},
		"expansions run in crush":             {"", "echo $PWD"},
		"an unapproved command runs in crush": {proto.WorkspacePermissionModeYolo, "echo $PWD"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h, _, _ := run(t, tc.mode, tc.command)
			h.client.mu.Lock()
			defer h.client.mu.Unlock()
			require.Empty(t, h.client.commands)
		})
	}

	t.Run("a command never waits for input", func(t *testing.T) {
		t.Parallel()
		command := "env"
		if runtime.GOOS == "windows" {
			command = "set"
		}
		_, p, _ := run(t, "", command)
		require.Contains(t, p.sent()[1].body, "GIT_EDITOR=false")
		require.Contains(t, p.sent()[1].body, "CRUSH=1")
	})

	for name, starting := range map[string]bool{
		"a cancelled turn kills its command":          false,
		"a cancelled turn kills a command not up yet": true,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cwd := t.TempDir()
			script(t, cwd, func(r request) reply {
				if r.last() == "" {
					return use(tools.BashToolName, map[string]any{"command": "sleep 300", "description": "Wait"})
				}
				return say("Done")
			})
			h := connect(t, cwd, proto.WorkspacePermissionModeSysadmin)
			h.init(acp.ClientCapabilities{Terminal: true})
			hold := make(chan struct{})
			if starting {
				h.client.holdTerminal = hold
			}
			id := h.newSession().SessionId
			done := promptAsync(h, id, "Wait")
			eventually(t, func() bool {
				h.client.mu.Lock()
				defer h.client.mu.Unlock()
				return len(h.client.commands) == 1
			}, "the command never started")
			require.NoError(t, h.conn.Cancel(h.ctx(), acp.CancelNotification{SessionId: id}))
			requireStop(t, done, acp.StopReasonCancelled)
			close(hold)
			eventually(t, func() bool {
				h.client.mu.Lock()
				defer h.client.mu.Unlock()
				return slices.Equal(h.client.killed, []string{"term-1"}) && slices.Equal(h.client.released, []string{"term-1"})
			}, "the command outlived its turn")
		})
	}
}

// The client hears how much of the model's context window a thread fills,
// and what it cost, as soon as it opens and after each step.
func TestUsage(t *testing.T) {
	t.Parallel()
	cwd := t.TempDir()
	script(t, cwd, func(request) reply { return reply{text: "Hi", tokens: [2]int64{1000, 50}} })
	h := connect(t, cwd, "")
	h.init(acp.ClientCapabilities{})
	id := h.newSession().SessionId
	last := func() *acp.SessionUsageUpdate {
		var u *acp.SessionUsageUpdate
		for _, up := range h.client.updates(id) {
			if up.UsageUpdate != nil {
				u = up.UsageUpdate
			}
		}
		return u
	}
	eventually(t, func() bool { return last() != nil }, "a new thread was not told its usage")
	require.Equal(t, int64(200000), last().Size)
	require.Zero(t, last().Used)
	require.Nil(t, last().Cost)

	stop, err := h.prompt(id, acp.TextBlock("Hello"))
	require.NoError(t, err)
	require.Equal(t, acp.StopReasonEndTurn, stop)
	eventually(t, func() bool { return last().Used == 1050 }, "the turn's usage was not sent")
	require.Equal(t, int64(200000), last().Size)
	require.NotNil(t, last().Cost)
	require.Equal(t, "USD", last().Cost.Currency)
	require.InDelta(t, 1000*3/1e6+50*15/1e6, last().Cost.Amount, 1e-9)
}

// An MCP server of the project that needs the user to sign in sends the
// user to its sign-in link through a client that opens links, and the
// client hears when the sign-in is done.
func TestMCPSignIn(t *testing.T) {
	t.Parallel()
	cwd := t.TempDir()
	script(t, cwd, func(request) reply { return say("Hi") })
	mcpURL := oauthMCP(t)
	// Its own port: the ones Crush picks from are shared by every Crush on
	// the machine. The name has it too, as sign-ins are kept by name.
	port := freePort(t)
	name := fmt.Sprintf("signin-%d", port)
	addMCP(t, cwd, name, map[string]any{"type": "http", "url": mcpURL, "oauth": true, "oauth_callback_port": port})
	h := connect(t, cwd, "")
	h.client.setAnswer(func(_ context.Context, p acp.CreateElicitationRequest) acp.CreateElicitationResponse {
		if p.Url == nil {
			return acp.CreateElicitationResponse{Cancel: &acp.CreateElicitationCancel{}}
		}
		followSignIn(t, p.Url.Url)
		return acp.CreateElicitationResponse{Accept: &acp.CreateElicitationAccept{}}
	})
	h.init(acp.ClientCapabilities{Elicitation: &acp.ElicitationCapabilities{Url: &acp.ElicitationUrlCapabilities{}}})
	id := h.newSession().SessionId

	eventually(t, func() bool { return slices.Contains(mcpServersAt(mcpURL), name) }, "the MCP server was never signed in to")
	asked := h.client.elicitations()
	require.Len(t, asked, 1)
	require.NotNil(t, asked[0].Url)
	require.Contains(t, asked[0].Url.Message, name)
	require.Equal(t, id, asked[0].Url.Session.SessionId)
	eventually(t, func() bool {
		h.client.mu.Lock()
		defer h.client.mu.Unlock()
		return slices.Equal(h.client.completed, []acp.ElicitationId{asked[0].Url.ElicitationId})
	}, "the client never heard the sign-in was done")
}

// A client that shows compactions sees one start, its summary as Crush
// writes it, and its end, when a turn fills the context window.
func TestCompaction(t *testing.T) {
	t.Parallel()
	cwd := t.TempDir()
	var steps atomic.Int32
	script(t, cwd, func(request) reply {
		if steps.Add(1) == 1 {
			r := use(tools.LSToolName, map[string]any{"path": cwd})
			r.tokens = [2]int64{199000, 100}
			return r
		}
		return say("Done")
	})
	h := connect(t, cwd, proto.WorkspacePermissionModeYolo)
	h.init(acp.ClientCapabilities{Session: &acp.ClientSessionCapabilities{Compaction: &acp.CompactionCapabilities{}}})
	id := h.newSession().SessionId

	stop, err := h.prompt(id, acp.TextBlock("Look around"))
	require.NoError(t, err)
	require.Equal(t, acp.StopReasonEndTurn, stop)

	var statuses []acp.CompactionStatus
	var compaction acp.CompactionId
	var summary strings.Builder
	for _, u := range h.client.updates(id) {
		switch {
		case u.CompactionUpdate != nil:
			statuses = append(statuses, u.CompactionUpdate.Status)
			compaction = u.CompactionUpdate.CompactionId
		case u.CompactionSummaryChunk != nil:
			require.Equal(t, compaction, u.CompactionSummaryChunk.CompactionId)
			summary.WriteString(u.CompactionSummaryChunk.Content.Text.Text)
		}
	}
	require.Equal(t, []acp.CompactionStatus{acp.CompactionStatusInProgress, acp.CompactionStatusCompleted}, statuses)
	require.Contains(t, summary.String(), scriptedTitle)
}

// Searching a project through a client that reads files sees the changes
// the user has not saved: in the files that match on disk, and in the
// files the thread read through the client.
func TestSearchSeesUnsavedChanges(t *testing.T) {
	t.Parallel()
	cwd := t.TempDir()
	read, stale := filepath.Join(cwd, "read.txt"), filepath.Join(cwd, "stale.txt")
	writeFile(t, read, "hello world\n")
	writeFile(t, stale, "an old needle\n")
	p := script(t, cwd, func(r request) reply {
		switch len(r.steps()) {
		case 0:
			return use(tools.ViewToolName, map[string]any{"file_path": read})
		case 1:
			return use(tools.GrepToolName, map[string]any{"pattern": "needle", "path": cwd})
		}
		return say("Done")
	})
	h := connect(t, cwd, proto.WorkspacePermissionModeYolo)
	h.client.buffers = map[string]string{read: "hello\nan unsaved needle\n", stale: "no longer here\n"}
	h.init(acp.ClientCapabilities{Fs: acp.FileSystemCapabilities{ReadTextFile: true}})
	id := h.newSession().SessionId

	stop, err := h.prompt(id, acp.TextBlock("Find the needle"))
	require.NoError(t, err)
	require.Equal(t, acp.StopReasonEndTurn, stop)
	result := p.sent()[2].body
	require.Contains(t, result, "Line 2, Char 12: an unsaved needle", "the unsaved match was missed")
	require.NotContains(t, result, "an old needle", "a match the user removed was found")
}

// A background job the user approved runs in the client's terminal too:
// its output reaches the agent as it comes, and once it ends.
func TestBackgroundJobInTheClientsTerminal(t *testing.T) {
	t.Parallel()
	backgroundJob(t, func(cwd string) *harness { return connect(t, cwd, proto.WorkspacePermissionModeSysadmin) })
}

// backgroundJob runs a background job through the client connect makes,
// whose agent runs in Sysadmin mode.
func backgroundJob(t *testing.T, connect func(cwd string) *harness) {
	t.Helper()
	cwd := t.TempDir()
	command := "echo started; sleep 3; echo finished"
	if runtime.GOOS == "windows" {
		command = "echo started & ping -n 4 127.0.0.1 > nul & echo finished"
	}
	var job string
	p := script(t, cwd, func(r request) reply {
		switch len(r.steps()) {
		case 0:
			return use(tools.BashToolName, map[string]any{"command": command, "description": "Wait", "run_in_background": true})
		case 1:
			m := regexp.MustCompile(`ID: (\w+)`).FindStringSubmatch(string(r.Messages[len(r.Messages)-1].Content))
			require.NotNil(t, m, "no job was started")
			job = m[1]
			return use(tools.JobOutputToolName, map[string]any{"shell_id": job, "wait": false})
		case 2:
			return use(tools.JobOutputToolName, map[string]any{"shell_id": job, "wait": true})
		}
		return say("Done")
	})
	h := connect(cwd)
	h.init(acp.ClientCapabilities{Terminal: true})
	id := h.newSession().SessionId

	stop, err := h.prompt(id, acp.TextBlock("Run it in the background"))
	require.NoError(t, err)
	require.Equal(t, acp.StopReasonEndTurn, stop)
	h.client.mu.Lock()
	require.Equal(t, []string{shellArgs + " " + command}, h.client.commands)
	h.client.mu.Unlock()
	sent := p.sent()
	running := string(sent[2].Messages[len(sent[2].Messages)-1].Content)
	require.Contains(t, running, "started", "the output did not come as it came")
	require.NotContains(t, running, "finished")
	require.Contains(t, string(sent[3].Messages[len(sent[3].Messages)-1].Content), "finished")
	calls := toolCalls(h.client.updates(id), acp.ToolKindExecute)
	require.NotEmpty(t, calls)
	ran := callOf(h.client.updates(id), calls[0].ToolCallId)
	require.NotEmpty(t, ran.content)
	require.NotNil(t, ran.content[0].Terminal, "the job's terminal was not shown")
}

// A file the user links to is attached as the client has it, unsaved
// changes and all, when the client reads files.
func TestLinkedFilesThroughTheClient(t *testing.T) {
	t.Parallel()
	cwd := t.TempDir()
	file := filepath.Join(cwd, "ref.txt")
	writeFile(t, file, "saved-content\n")
	p := script(t, cwd, func(request) reply { return say("Seen") })
	h := connect(t, cwd, "")
	h.client.buffers = map[string]string{file: "unsaved-content\n"}
	h.init(acp.ClientCapabilities{Fs: acp.FileSystemCapabilities{ReadTextFile: true}})
	id := h.newSession().SessionId

	stop, err := h.prompt(id, acp.TextBlock("Read "), acp.ResourceLinkBlock("ref.txt", fileURI(cwd, "ref.txt")))
	require.NoError(t, err)
	require.Equal(t, acp.StopReasonEndTurn, stop)
	prompt := p.sent()[0].prompt()
	require.Contains(t, prompt, "unsaved-content", "the linked file was not read through the client")
	require.NotContains(t, prompt, "\nsaved-content")
}

type pathProject struct{ project }

func (pathProject) Path() string { return "/work" }

// A command can start before the event of its tool call arrives. The call
// shows its terminal all the same.
func TestTerminalBeforeItsToolCall(t *testing.T) {
	t.Parallel()
	s := &session{w: &workspace{p: pathProject{}}} // Not announced, so it holds its updates.
	s.reset(sess.Session{}, "", false)
	s.held = nil

	s.showTerminal("early", "term-9")
	require.Empty(t, s.held, "the client does not know the call yet")
	s.toolCallLocked(message.ToolCall{ID: "early", Name: tools.BashToolName, Input: `{"command":"ls"}`, Finished: true}, false)
	s.toolResultLocked(message.ToolResult{ToolCallID: "early", Name: tools.BashToolName, Content: "x"})

	ran := callOf(s.held, "early")
	require.Equal(t, acp.ToolCallStatusCompleted, ran.status)
	require.Len(t, ran.content, 1)
	require.NotNil(t, ran.content[0].Terminal)
	require.Equal(t, "term-9", string(ran.content[0].Terminal.TerminalId))
}

// A quick command can be over, and its terminal released, before the event of
// its tool call arrives. The client no longer knows the terminal then, so the
// call shows what the command printed.
func TestTerminalGoneBeforeItsToolCall(t *testing.T) {
	t.Parallel()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	t.Cleanup(func() {
		_ = inW.Close()
		_ = outW.Close()
	})
	c := &client{}
	acp.NewClientSideConnection(c, inW, outR)
	a := &agent{ctx: t.Context()}
	a.conn = acp.NewAgentSideConnection(a, outW, inR)
	s := &session{a: a, w: &workspace{p: pathProject{}}} // Not announced, so it holds its updates.
	s.reset(sess.Session{}, "", false)
	s.held = nil

	_, err := (&host{a: a, s: s}).RunCommand(t.Context(), tools.CommandRequest{ToolCallID: "quick", Command: "echo it"})
	require.NoError(t, err)
	require.Equal(t, []string{"term-1"}, c.released)
	s.toolCallLocked(message.ToolCall{ID: "quick", Name: tools.BashToolName, Input: `{"command":"echo it"}`, Finished: true}, false)
	s.toolResultLocked(message.ToolResult{ToolCallID: "quick", Name: tools.BashToolName, Content: "it"})

	for i := range s.held {
		for _, shown := range callOf(s.held[:i+1], "quick").content {
			require.Nil(t, shown.Terminal, "the client is shown a terminal it no longer has")
		}
	}
	quick := callOf(s.held, "quick")
	require.Equal(t, acp.ToolCallStatusCompleted, quick.status)
	require.Equal(t, "it", quick.content[0].Content.Content.Text.Text)
}

// The call of a background job can be over before the client has opened its
// terminal. The call shows the terminal, and stays over.
func TestTerminalAfterItsToolCall(t *testing.T) {
	t.Parallel()
	s := &session{w: &workspace{p: pathProject{}}} // Not announced, so it holds its updates.
	s.reset(sess.Session{}, "", false)
	s.held = nil

	s.toolCallLocked(message.ToolCall{ID: "job", Name: tools.BashToolName, Input: `{"command":"serve"}`, Finished: true}, false)
	s.toolResultLocked(message.ToolResult{ToolCallID: "job", Name: tools.BashToolName, Content: "Background shell started"})
	s.showTerminal("job", "term-9")

	job := callOf(s.held, "job")
	require.Equal(t, "term-9", string(job.content[0].Terminal.TerminalId))
	require.Equal(t, acp.ToolCallStatusCompleted, job.status, "the call runs again")
}
