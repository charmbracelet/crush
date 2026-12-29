package acp

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"github.com/stretchr/testify/require"

	"github.com/charmbracelet/crush/internal/agent/notify"
	"github.com/charmbracelet/crush/internal/agent/tools"
	crushclient "github.com/charmbracelet/crush/internal/client"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/mcpname"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/pubsub"
)

// Over a Crush server, ACP works as it does with Crush in its own process.
func TestOverServer(t *testing.T) {
	t.Parallel()

	t.Run("an edit asks permission and shows its change", func(t *testing.T) {
		t.Parallel()
		cwd := t.TempDir()
		file := filepath.Join(cwd, "notes.txt")
		writeFile(t, file, "hello world\n")
		script(t, cwd, editTurn(file, [2]string{"world", "ACP"}))
		h := connectServer(t, cwd, newCrushServer(t))
		h.init(acp.ClientCapabilities{})
		id := h.newSession().SessionId

		stop, err := h.prompt(id, acp.TextBlock("Greet ACP"))
		require.NoError(t, err)
		require.Equal(t, acp.StopReasonEndTurn, stop)
		require.Equal(t, "hello ACP\n", readFile(t, file))
		perms := h.client.permissionRequests()
		require.Len(t, perms, 1)
		edits := toolCalls(h.client.updates(id), acp.ToolKindEdit)
		require.Len(t, edits, 1)
		require.Equal(t, edits[0].ToolCallId, perms[0].ToolCall.ToolCallId)
		edited := callOf(h.client.updates(id), edits[0].ToolCallId)
		require.Equal(t, acp.ToolCallStatusCompleted, edited.status)
		require.Len(t, edited.content, 1)
		require.Equal(t, "hello world\n", *edited.content[0].Diff.OldText)
		require.Equal(t, "hello ACP\n", edited.content[0].Diff.NewText)
	})

	t.Run("a turn can be cancelled", func(t *testing.T) {
		t.Parallel()
		cwd := t.TempDir()
		script(t, cwd, func(request) reply {
			return reply{text: "Working on it", hold: make(chan struct{})}
		})
		h := connectServer(t, cwd, newCrushServer(t))
		h.init(acp.ClientCapabilities{})
		id := h.newSession().SessionId

		done := promptAsync(h, id, "Take your time")
		eventually(t, func() bool {
			return chunks(h.client.updates(id), "agent_message_chunk") == "Working on it"
		}, "the reply never streamed")
		require.NoError(t, h.conn.Cancel(h.ctx(), acp.CancelNotification{SessionId: id}))
		requireStop(t, done, acp.StopReasonCancelled)
	})

	t.Run("questions are asked as forms", func(t *testing.T) {
		t.Parallel()
		cwd := t.TempDir()
		p := script(t, cwd, func(r request) reply {
			if r.last() == "" {
				return use(tools.QuestionToolName, tools.QuestionParams{Questions: []tools.QuestionItem{{
					Type: "single_choice", Question: "Which color?", Description: "Pick one.",
					Choices: []tools.QuestionChoice{{ID: "red", Label: "Red"}, {ID: "blue", Label: "Blue"}},
				}}})
			}
			return say("Noted")
		})
		h := connectServer(t, cwd, newCrushServer(t))
		h.client.setAnswer(func(_ context.Context, req acp.CreateElicitationRequest) acp.CreateElicitationResponse {
			content := make(map[string]acp.ElicitationContentValue)
			for key := range req.Form.RequestedSchema.Properties {
				content[key] = acp.ElicitationContentValue{String: new(acp.ElicitationContentValueString("blue"))}
			}
			return acp.CreateElicitationResponse{Accept: &acp.CreateElicitationAccept{Content: content}}
		})
		h.init(acp.ClientCapabilities{Elicitation: &acp.ElicitationCapabilities{Form: &acp.ElicitationFormCapabilities{}}})
		id := h.newSession().SessionId

		stop, err := h.prompt(id, acp.TextBlock("Ask me"))
		require.NoError(t, err)
		require.Equal(t, acp.StopReasonEndTurn, stop)
		require.True(t, p.sent()[0].offers(tools.QuestionToolName), "the agent has no question tool")
		require.Len(t, h.client.elicitations(), 1)
		require.Contains(t, p.sent()[1].body, "blue")
	})

	t.Run("modes, threads and unknown threads", func(t *testing.T) {
		t.Parallel()
		cwd := t.TempDir()
		script(t, cwd, func(request) reply { return say("Hi") })
		h := connectServer(t, cwd, newCrushServer(t))
		h.init(acp.ClientCapabilities{})
		a := h.newSession().SessionId
		b := h.newSession().SessionId

		require.NoError(t, h.setMode(a, "yolo"))
		eventually(t, func() bool {
			for _, u := range h.client.updates(b) {
				if u.CurrentModeUpdate != nil && u.CurrentModeUpdate.CurrentModeId == "yolo" {
					return true
				}
			}
			return false
		}, "the other thread was not told of the new mode")

		stop, err := h.prompt(a, acp.TextBlock("Hi"))
		require.NoError(t, err)
		require.Equal(t, acp.StopReasonEndTurn, stop)
		list, err := h.conn.ListSessions(h.ctx(), acp.ListSessionsRequest{Cwd: &cwd})
		require.NoError(t, err)
		require.Len(t, list.Sessions, 2)

		_, err = h.conn.LoadSession(h.ctx(), acp.LoadSessionRequest{SessionId: "no-such-session", Cwd: cwd, McpServers: []acp.McpServer{}})
		require.Equal(t, -32002, code(t, err))
		_, err = h.conn.CloseSession(h.ctx(), acp.CloseSessionRequest{SessionId: a})
		require.NoError(t, err)
		_, err = h.conn.LoadSession(h.ctx(), acp.LoadSessionRequest{SessionId: a, Cwd: cwd, McpServers: []acp.McpServer{}})
		require.NoError(t, err)
		require.Equal(t, "HiHi", chunks(h.client.updates(a), "agent_message_chunk"), "the reopened thread was not replayed")
	})

	t.Run("threads keep their directories and instructions", func(t *testing.T) {
		t.Parallel()
		cwd, extra := t.TempDir(), t.TempDir()
		writeFile(t, filepath.Join(extra, "shared.txt"), "shared\n")
		p := script(t, cwd, func(r request) reply {
			if len(r.steps()) == 0 {
				return use(tools.ViewToolName, map[string]any{"file_path": filepath.Join(extra, "shared.txt")})
			}
			return say("Done")
		})
		h := connectServer(t, cwd, newCrushServer(t))
		h.init(acp.ClientCapabilities{})
		resp, err := h.conn.NewSession(h.ctx(), acp.NewSessionRequest{
			Cwd: cwd, McpServers: []acp.McpServer{}, AdditionalDirectories: []string{extra},
			SystemPrompt: &acp.SystemPrompt{Mode: acp.SystemPromptModeAppend, Content: []acp.ContentBlock{acp.TextBlock("Be brief.")}},
		})
		require.NoError(t, err)
		stop, err := h.prompt(resp.SessionId, acp.TextBlock("Read it"))
		require.NoError(t, err)
		require.Equal(t, acp.StopReasonEndTurn, stop)
		require.Empty(t, h.client.permissionRequests(), "a file in the thread's directories asked")
		require.Contains(t, p.sent()[0].body, "Be brief.")
	})

	t.Run("the editor reads, writes and runs for its threads", func(t *testing.T) {
		t.Parallel()
		cwd := t.TempDir()
		file := filepath.Join(cwd, "notes.txt")
		writeFile(t, file, "hello world\n")
		edit := editTurn(file, [2]string{"unsaved", "saved"})
		p := script(t, cwd, func(r request) reply {
			if len(r.steps()) == 2 {
				return use(tools.BashToolName, map[string]any{"command": "echo ran-in-the-editor", "description": "Run it"})
			}
			if len(r.steps()) > 2 {
				return say("Done")
			}
			return edit(r)
		})
		h := connectServer(t, cwd, newCrushServer(t))
		h.client.buffers = map[string]string{file: "hello unsaved world\n"}
		h.init(acp.ClientCapabilities{Terminal: true, Fs: acp.FileSystemCapabilities{ReadTextFile: true, WriteTextFile: true}})
		id := h.newSession().SessionId

		stop, err := h.prompt(id, acp.TextBlock("Save it and run"))
		require.NoError(t, err)
		require.Equal(t, acp.StopReasonEndTurn, stop)
		require.Equal(t, "hello saved world\n", readFile(t, file))
		require.Contains(t, p.sent()[1].body, "hello unsaved world")
		require.Contains(t, p.sent()[3].body, "ran-in-the-editor")
		h.client.mu.Lock()
		defer h.client.mu.Unlock()
		require.Equal(t, []string{file}, h.client.writes)
		require.Equal(t, []string{shellArgs + " echo ran-in-the-editor"}, h.client.commands)
	})

	t.Run("a model picked in the TUI reaches the editor", func(t *testing.T) {
		t.Parallel()
		cwd := t.TempDir()
		script(t, cwd, func(request) reply { return say("Hi") })
		srv := newCrushServer(t)
		h := connectServer(t, cwd, srv)
		h.init(acp.ClientCapabilities{})
		id := h.newSession().SessionId

		c := srv.client(cwd)
		ws, err := c.CreateWorkspace(h.ctx(), proto.Workspace{Path: cwd})
		require.NoError(t, err)
		require.NoError(t, c.SetSessionModel(h.ctx(), ws.ID, string(id), config.SelectedModel{Provider: "mock", Model: "mock-small"}))
		eventually(t, func() bool {
			for _, u := range h.client.updates(id) {
				if u.ConfigOptionUpdate != nil && current(u.ConfigOptionUpdate.ConfigOptions, configModel) == "mock/mock-small" {
					return true
				}
			}
			return false
		}, "the editor did not hear of the new model")
	})

	t.Run("notices reach editors that show them", func(t *testing.T) {
		t.Parallel()
		cwd := t.TempDir()
		script(t, cwd, func(request) reply { return say("Hi") })
		srv := newCrushServer(t)
		h := connectServer(t, cwd, srv)
		h.init(acp.ClientCapabilities{Session: &acp.ClientSessionCapabilities{Notices: &acp.NoticeCapabilities{}}})
		id := h.newSession().SessionId

		ws, err := srv.client(cwd).CreateWorkspace(h.ctx(), proto.Workspace{Path: cwd})
		require.NoError(t, err)
		bws, err := srv.b.GetWorkspace(ws.ID)
		require.NoError(t, err)
		noticed := func(text string) func() bool {
			return func() bool {
				for _, u := range h.client.updates(id) {
					if n := u.Notice; n != nil && n.Severity == acp.NoticeSeverityWarning && strings.Contains(n.Title, text) {
						return true
					}
				}
				return false
			}
		}
		bws.AgentNotifications().Publish(pubsub.CreatedEvent, notify.Notification{Type: notify.TypeReAuthenticate, ProviderID: "mock"})
		eventually(t, noticed("mock"), "the editor was not told to sign in again")
		bws.AgentNotifications().Publish(pubsub.CreatedEvent, notify.Notification{Type: notify.TypeRetrying, SessionID: string(id), Progress: "Too Many Requests. Retrying in 5s."})
		eventually(t, noticed("Too Many Requests. Retrying in 5s."), "the editor was not told of the retry")
	})

	t.Run("background jobs run in the editor's terminal", func(t *testing.T) {
		t.Parallel()
		backgroundJob(t, func(cwd string) *harness {
			srv := newCrushServer(t)
			return connectWith(t, cwd, Options{Server: srv.client(cwd), PermissionMode: proto.WorkspacePermissionModeSysadmin})
		})
	})

	t.Run("resumed and deleted threads", func(t *testing.T) {
		t.Parallel()
		cwd := t.TempDir()
		script(t, cwd, func(request) reply { return say("Hi") })
		h := connectServer(t, cwd, newCrushServer(t))
		h.init(acp.ClientCapabilities{})
		id := h.newSession().SessionId
		_, err := h.prompt(id, acp.TextBlock("Hi"))
		require.NoError(t, err)
		_, err = h.conn.CloseSession(h.ctx(), acp.CloseSessionRequest{SessionId: id})
		require.NoError(t, err)
		_, err = h.conn.ResumeSession(h.ctx(), acp.ResumeSessionRequest{SessionId: id, Cwd: cwd})
		require.NoError(t, err)
		require.Equal(t, "Hi", chunks(h.client.updates(id), "agent_message_chunk"))
		_, err = h.conn.DeleteSession(h.ctx(), acp.DeleteSessionRequest{SessionId: id})
		require.NoError(t, err)
		list, err := h.conn.ListSessions(h.ctx(), acp.ListSessionsRequest{Cwd: &cwd})
		require.NoError(t, err)
		require.Empty(t, list.Sessions)
	})

	t.Run("MCP servers stay with their threads", func(t *testing.T) {
		t.Parallel()
		cwd := t.TempDir()
		p := script(t, cwd, func(request) reply { return say("Hi") })
		probe := mcpProbe(t)
		h := connectServer(t, cwd, newCrushServer(t))
		h.init(acp.ClientCapabilities{})
		with, name := h.newSessionWithMCP(probe.URL)
		without := h.newSession().SessionId

		for _, id := range []acp.SessionId{with, without} {
			stop, err := h.prompt(id, acp.TextBlock("Hi"))
			require.NoError(t, err)
			require.Equal(t, acp.StopReasonEndTurn, stop)
		}
		echo := mcpname.Tool(name, "echo")
		require.True(t, p.sent()[0].offers(echo), "the thread's MCP tools are missing")
		require.False(t, p.sent()[1].offers(echo), "another thread got the MCP tools")

		_, err := h.conn.CloseSession(h.ctx(), acp.CloseSessionRequest{SessionId: with})
		require.NoError(t, err)
		eventually(t, func() bool { return len(mcpServersAt(probe.URL)) == 0 }, "the MCP server outlived its thread")
	})
}

// What a client set up for its sessions goes when it does, even when it
// leaves without undoing it, as one that crashed does.
func TestOverServerReleasesWhatADepartedClientSetUp(t *testing.T) {
	t.Parallel()
	cwd := t.TempDir()
	script(t, cwd, func(request) reply { return say("Hi") })
	probe := mcpProbe(t)
	c := newCrushServer(t).client(cwd)
	ctx := t.Context()
	ws, err := c.CreateWorkspace(ctx, proto.Workspace{Path: cwd})
	require.NoError(t, err)
	_, err = c.SubscribeEvents(ctx, ws.ID)
	require.NoError(t, err)
	sess, err := c.CreateSession(ctx, ws.ID, "Editor")
	require.NoError(t, err)
	require.NoError(t, c.SetSessionMCP(ctx, ws.ID, sess.ID, map[string]config.MCPConfig{"probe": {Type: config.MCPHttp, URL: probe.URL}}))
	eventually(t, func() bool { return len(mcpServersAt(probe.URL)) == 1 }, "the MCP server never started")
	require.NoError(t, c.SetSessionHost(ctx, ws.ID, sess.ID, []string{"read"}))
	require.NotNil(t, tools.HostOf(sess.ID))

	require.NoError(t, c.RetireClient(ctx))
	eventually(t, func() bool { return len(mcpServersAt(probe.URL)) == 0 }, "the MCP server outlived its client")
	eventually(t, func() bool { return tools.HostOf(sess.ID) == nil }, "the session kept a host that left")
}

// An editor that goes takes its tools along. A prompt a TUI has waiting
// behind the editor's turn, and a turn of the TUI's that already runs, go on
// with Crush's own, however long the editor's MCP servers take to stop.
func TestOverServerGoesOnWithoutTheEditor(t *testing.T) {
	t.Parallel()
	for name, waiting := range map[string]bool{"a waiting prompt": true, "a running turn": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cwd := t.TempDir()
			file := filepath.Join(cwd, "notes.txt")
			writeFile(t, file, "from the disk\n")
			left := make(chan struct{})
			p := script(t, cwd, func(r request) reply {
				switch {
				case r.prompt() == "From the editor":
					return reply{text: "Working on it", hold: make(chan struct{})}
				case r.last() == "":
					return reply{calls: []call{{tools.ViewToolName, map[string]any{"file_path": file}}}, hold: left}
				}
				return say("Read it")
			})
			// An MCP server that does not stop until the test is over.
			probe, over := mcpProbe(t), make(chan struct{})
			slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodDelete {
					<-over
				}
				probe.Config.Handler.ServeHTTP(w, r)
			}))
			t.Cleanup(slow.Close)
			t.Cleanup(func() { close(over) })

			srv := newCrushServer(t)
			editor, tui := srv.client(cwd), srv.client(cwd)
			ctx := t.Context()
			ws, err := editor.CreateWorkspace(ctx, proto.Workspace{Path: cwd})
			require.NoError(t, err)
			_, err = tui.CreateWorkspace(ctx, proto.Workspace{Path: cwd})
			require.NoError(t, err)
			for _, c := range []*crushclient.Client{editor, tui} {
				_, err = c.SubscribeEvents(ctx, ws.ID)
				require.NoError(t, err)
			}
			require.NoError(t, tui.InitiateAgentProcessing(ctx, ws.ID, true))
			sess, err := editor.CreateSession(ctx, ws.ID, "Editor")
			require.NoError(t, err)
			require.NoError(t, editor.SetSessionMCP(ctx, ws.ID, sess.ID, map[string]config.MCPConfig{"probe": {Type: config.MCPHttp, URL: slow.URL}}))
			eventually(t, func() bool { return len(mcpServersAt(slow.URL)) == 1 }, "the MCP server never started")
			require.NoError(t, editor.SetSessionContext(ctx, ws.ID, sess.ID, proto.SessionContextRequest{SystemPrompt: "The editor says so."}))
			require.NoError(t, editor.SetSessionHost(ctx, ws.ID, sess.ID, []string{"read"}))

			if waiting {
				require.NoError(t, editor.SendMessage(ctx, ws.ID, sess.ID, "", "From the editor"))
				eventually(t, func() bool { return len(p.sent()) == 1 }, "the editor's turn never started")
			}
			require.NoError(t, tui.SendMessage(ctx, ws.ID, sess.ID, "", "From the TUI"))
			eventually(t, func() bool {
				queued, err := tui.GetAgentSessionQueuedPrompts(ctx, ws.ID, sess.ID)
				return err == nil && len(p.sent()) == 1 && (queued == 1) == waiting
			}, "the TUI's prompt never arrived")
			require.NoError(t, editor.RetireClient(ctx))
			close(left)

			eventually(t, func() bool {
				msgs, err := tui.ListMessages(ctx, ws.ID, sess.ID)
				return err == nil && len(msgs) > 0 && msgs[len(msgs)-1].Content().Text == "Read it"
			}, "the TUI's prompt hangs on an editor that left")
			sent := p.sent()
			require.Contains(t, sent[len(sent)-1].body, "from the disk")
			if waiting {
				require.NotContains(t, sent[len(sent)-1].body, "The editor says so.", "the prompt got the instructions of an editor that left")
			}
		})
	}
}

// A project open in a Crush server is shared: the editor's threads and a
// TUI on the same directory run side by side, and each answers its own
// permission prompts. When the editor goes, its turns stop while the TUI
// carries on.
func TestOverServerSharesTheProject(t *testing.T) {
	t.Parallel()
	cwd := t.TempDir()
	file := filepath.Join(cwd, "notes.txt")
	writeFile(t, file, "hello world\n")
	tui := editTurn(file, [2]string{"world", "TUI"})
	script(t, cwd, func(r request) reply {
		switch {
		case strings.Contains(r.prompt(), "From the TUI"):
			return tui(r)
		case strings.Contains(r.prompt(), "Take your time"):
			return reply{text: "Working on it", hold: make(chan struct{})}
		}
		return say("Hi")
	})
	srv := newCrushServer(t)
	h := connectServer(t, cwd, srv)
	h.init(acp.ClientCapabilities{})
	id := h.newSession().SessionId

	// The TUI joins the project the editor opened.
	c := srv.client(cwd)
	ws, err := c.CreateWorkspace(h.ctx(), proto.Workspace{Path: cwd})
	require.NoError(t, err)
	workspaces, err := c.ListWorkspaces(h.ctx())
	require.NoError(t, err)
	require.Len(t, workspaces, 1, "the project is open twice")
	events, err := c.SubscribeEvents(h.ctx(), ws.ID)
	require.NoError(t, err)
	require.NoError(t, c.InitiateAgentProcessing(h.ctx(), ws.ID, true))
	tuiSession, err := c.CreateSession(h.ctx(), ws.ID, "TUI")
	require.NoError(t, err)

	// The TUI's prompt asks permission, which the editor leaves alone.
	require.NoError(t, c.SendMessage(h.ctx(), ws.ID, tuiSession.ID, "", "From the TUI"))
	var req proto.PermissionRequest
	for req.ID == "" {
		select {
		case ev := <-events:
			if e, ok := ev.(pubsub.Event[proto.PermissionRequest]); ok && e.Payload.SessionID == tuiSession.ID {
				req = e.Payload
			}
		case <-h.ctx().Done():
			t.Fatal("the TUI was never asked permission")
		}
	}
	stop, err := h.prompt(id, acp.TextBlock("Hi"))
	require.NoError(t, err)
	require.Equal(t, acp.StopReasonEndTurn, stop)
	require.Empty(t, h.client.permissionRequests(), "the editor was asked the TUI's permission")
	resolved, err := c.GrantPermission(h.ctx(), ws.ID, proto.PermissionGrant{Permission: req, Action: proto.PermissionAllow})
	require.NoError(t, err)
	require.True(t, resolved, "the editor answered the TUI's permission prompt")
	eventually(t, func() bool { return readFile(t, file) == "hello TUI\n" }, "the TUI's edit never landed")

	// The editor leaves mid-turn: its turn stops, the project stays.
	promptAsync(h, id, "Take your time")
	eventually(t, func() bool {
		return chunks(h.client.updates(id), "agent_message_chunk") == "HiWorking on it"
	}, "the reply never streamed")
	h.close()
	eventually(t, func() bool {
		info, err := c.GetAgentSessionInfo(context.Background(), ws.ID, string(id))
		return err == nil && !info.IsBusy
	}, "the editor's turn outlived the editor")
	_, err = c.GetWorkspace(context.Background(), ws.ID)
	require.NoError(t, err, "the project closed under the TUI")
}

// A TUI carries on with a thread the editor opened: closing the thread, or
// quitting the editor with it open, leaves the TUI's turn running.
func TestOverServerLeavesTheTUIsTurnsRunning(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ closeThread, crash bool }{
		"the thread was closed": {closeThread: true},
		"the thread is open":    {},
		"the editor crashed":    {crash: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cwd := t.TempDir()
			release := make(chan struct{})
			script(t, cwd, func(request) reply { return reply{text: "Working on it", hold: release} })
			srv := newCrushServer(t)
			editor := srv.client(cwd)
			h := connectWith(t, cwd, Options{Server: editor})
			h.init(acp.ClientCapabilities{Fs: acp.FileSystemCapabilities{ReadTextFile: true}})
			id := h.newSession().SessionId

			c := srv.client(cwd)
			ws, err := c.CreateWorkspace(h.ctx(), proto.Workspace{Path: cwd})
			require.NoError(t, err)
			_, err = c.SubscribeEvents(t.Context(), ws.ID)
			require.NoError(t, err)
			busy := func() bool {
				info, err := c.GetAgentSessionInfo(context.Background(), ws.ID, string(id))
				return err == nil && info.IsBusy
			}
			require.NoError(t, c.SendMessage(h.ctx(), ws.ID, string(id), "", "From the TUI"))
			eventually(t, func() bool {
				return busy() && chunks(h.client.updates(id), "agent_message_chunk") == "Working on it"
			}, "the TUI's turn never started")

			if tc.closeThread {
				_, err = h.conn.CloseSession(h.ctx(), acp.CloseSessionRequest{SessionId: id})
				require.NoError(t, err)
				require.Nil(t, tools.HostOf(string(id)))
			}
			if tc.crash {
				require.NoError(t, editor.RetireClient(h.ctx()))
			} else {
				h.close()
			}
			eventually(t, func() bool { return tools.HostOf(string(id)) == nil }, "the session kept a host that left")
			require.Never(t, func() bool { return !busy() }, 300*time.Millisecond, 20*time.Millisecond, "the TUI's turn was cancelled")
			close(release)
			eventually(t, func() bool { return !busy() }, "the TUI's turn never ended")
			msgs, err := c.ListMessages(context.Background(), ws.ID, string(id))
			require.NoError(t, err)
			for _, part := range msgs[len(msgs)-1].Parts {
				if f, ok := part.(proto.Finish); ok {
					require.Equal(t, proto.FinishReasonEndTurn, f.Reason)
				}
			}
		})
	}
}

// Deleting a thread stops the turn a TUI runs in it too, which closing the
// thread leaves alone.
func TestOverServerDeletingAThreadStopsTheTUIsTurn(t *testing.T) {
	t.Parallel()
	cwd := t.TempDir()
	script(t, cwd, func(request) reply {
		return reply{text: "Working on it", hold: make(chan struct{})}
	})
	srv := newCrushServer(t)
	h := connectServer(t, cwd, srv)
	h.init(acp.ClientCapabilities{})
	id := h.newSession().SessionId

	c := srv.client(cwd)
	ws, err := c.CreateWorkspace(h.ctx(), proto.Workspace{Path: cwd})
	require.NoError(t, err)
	_, err = c.SubscribeEvents(t.Context(), ws.ID)
	require.NoError(t, err)
	require.NoError(t, c.SendMessage(h.ctx(), ws.ID, string(id), "", "From the TUI"))
	eventually(t, func() bool {
		return chunks(h.client.updates(id), "agent_message_chunk") == "Working on it"
	}, "the TUI's turn never started")

	_, err = h.conn.DeleteSession(h.ctx(), acp.DeleteSessionRequest{SessionId: id})
	require.NoError(t, err)
	info, err := c.GetAgentInfo(h.ctx(), ws.ID)
	require.NoError(t, err)
	require.False(t, info.IsBusy, "the TUI's turn outlived its session")
}

// A server that restarts has forgotten what the client set for its open
// threads: they get it back, and closed threads do not.
func TestOverServerRestoresThreadsAfterARestart(t *testing.T) {
	t.Parallel()
	cwd, extra := t.TempDir(), t.TempDir()
	shared, open := filepath.Join(extra, "shared.txt"), filepath.Join(cwd, "open.txt")
	writeFile(t, shared, "shared\n")
	writeFile(t, open, "saved\n")
	p := script(t, cwd, func(r request) reply {
		switch len(r.steps()) {
		case 0:
			return use(tools.ViewToolName, map[string]any{"file_path": shared})
		case 1:
			return use(tools.ViewToolName, map[string]any{"file_path": open})
		}
		return say("Done")
	})
	probe := mcpProbe(t)
	srv := newCrushServer(t)
	h := connectServer(t, cwd, srv)
	h.client.buffers = map[string]string{open: "unsaved\n"}
	h.init(acp.ClientCapabilities{Fs: acp.FileSystemCapabilities{ReadTextFile: true}})
	closed := h.newSession().SessionId
	_, err := h.conn.CloseSession(h.ctx(), acp.CloseSessionRequest{SessionId: closed})
	require.NoError(t, err)
	resp, err := h.conn.NewSession(h.ctx(), acp.NewSessionRequest{
		Cwd: cwd, AdditionalDirectories: []string{extra},
		McpServers:   []acp.McpServer{{Http: &acp.McpServerHttpInline{Name: "probe", Url: probe.URL, Type: "http", Headers: []acp.HttpHeader{}}}},
		SystemPrompt: &acp.SystemPrompt{Mode: acp.SystemPromptModeAppend, Content: []acp.ContentBlock{acp.TextBlock("Be brief.")}},
	})
	require.NoError(t, err)
	id := resp.SessionId

	srv.restart()
	// No prompt goes through before the thread is set up again.
	eventually(t, func() bool {
		stop, err := h.prompt(id, acp.TextBlock("Read them"))
		return err == nil && stop == acp.StopReasonEndTurn
	}, "the thread never came back")
	require.Empty(t, h.client.permissionRequests(), "a file in the thread's directories asked")
	sent := p.sent()
	last := sent[len(sent)-1]
	require.Contains(t, last.body, "Be brief.")
	require.Contains(t, last.body, "unsaved")
	require.Nil(t, tools.HostOf(string(closed)), "a closed thread was set up again")
	eventually(t, func() bool { return len(mcpServersAt(probe.URL)) > 0 }, "the thread's MCP server did not start again")
}
