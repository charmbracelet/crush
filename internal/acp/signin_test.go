package acp

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"github.com/stretchr/testify/require"

	mcptools "github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/backend"
	crushclient "github.com/charmbracelet/crush/internal/client"
	"github.com/charmbracelet/crush/internal/mcpname"
	"github.com/charmbracelet/crush/internal/proto"
)

var opensLinks = acp.ClientCapabilities{Elicitation: &acp.ElicitationCapabilities{Url: &acp.ElicitationUrlCapabilities{}}}

// issueTracker is a project whose model calls the tool its prompt names, of an
// MCP server the user is signed in to without any scope.
type issueTracker struct {
	t    *testing.T
	cwd  string
	name string
	p    *provider
	base string // Of the MCP server.
	port int    // That its sign-ins end at.
}

func newIssueTracker(t *testing.T) *issueTracker {
	t.Helper()
	port := freePort(t)
	tr := &issueTracker{t: t, port: port, cwd: t.TempDir(), name: fmt.Sprintf("tracker-%d", port)}
	tr.p = script(t, tr.cwd, func(r request) reply {
		if r.last() == "" {
			return use(mcpname.Tool(tr.name, r.prompt()), map[string]any{})
		}
		return say("Done")
	})
	url := oauthMCP(t)
	base := strings.TrimSuffix(url, "/mcp")
	tr.base = base
	addMCP(t, tr.cwd, tr.name, map[string]any{
		"type": "http", "url": url, "oauth": true, "oauth_callback_port": port,
		"oauth_token": map[string]any{
			"access_token": "signed-in", "refresh_token": "r", "expires_at": time.Now().Add(time.Hour).Unix(),
			"client": map[string]any{"client_id": "crush", "issuer": base, "auth_url": base + "/authorize", "token_url": base + "/token"},
		},
	})
	return tr
}

// session opens a thread once the MCP server is connected.
func (tr *issueTracker) session(h *harness) acp.SessionId {
	tr.t.Helper()
	id := h.newSession().SessionId
	eventually(tr.t, func() bool { return mcpStates()[tr.name].Counts.Tools > 0 }, "the MCP server never connected")
	return id
}

// takePort keeps the sign-ins from getting a link.
func (tr *issueTracker) takePort(t *testing.T) {
	t.Helper()
	taken, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", fmt.Sprintf("localhost:%d", tr.port))
	require.NoError(t, err)
	t.Cleanup(func() { _ = taken.Close() })
}

// through puts handle in front of the server, which next goes on to.
func (s *crushServer) through(handle func(w http.ResponseWriter, r *http.Request, next http.Handler)) {
	up := *s.handler.Load()
	h := http.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { handle(w, r, up) }))
	s.handler.Store(&h)
}

// scopesAsked are the scopes that a prompt's link asks for.
func scopesAsked(t *testing.T, p acp.CreateElicitationRequest) []string {
	t.Helper()
	u, err := url.Parse(p.Url.Url)
	require.NoError(t, err)
	return strings.Fields(u.Query().Get("scope"))
}

// workspace returns the project's workspace and its backend.
func (tr *issueTracker) workspace() (*backend.Backend, *backend.Workspace) {
	tr.t.Helper()
	backends.mu.Lock()
	all := slices.Clone(backends.all)
	backends.mu.Unlock()
	for _, b := range all {
		for _, w := range b.ListWorkspaces() {
			ws, err := b.GetWorkspace(w.ID)
			if err != nil || ws.App == nil || ws.MCPManager == nil {
				continue
			}
			if _, ok := ws.MCPManager.GetState(tr.name); ok {
				return b, ws
			}
		}
	}
	tr.t.Fatal("the project is not open")
	return nil, nil
}

func (tr *issueTracker) pending() []mcptools.PendingAuthServer {
	_, ws := tr.workspace()
	return ws.MCPManager.PendingAuthMCPs()
}

// results are the requests to the model that carry a tool's result.
func (tr *issueTracker) results() string {
	var b strings.Builder
	for _, r := range tr.p.sent() {
		if r.last() != "" {
			b.WriteString(r.body)
		}
	}
	return b.String()
}

// requireWaits fails unless the client is asked n times and the calls wait.
func (tr *issueTracker) requireWaits(h *harness, n int) []acp.CreateElicitationRequest {
	tr.t.Helper()
	eventually(tr.t, func() bool { return len(h.client.elicitations()) == n }, "the client was not asked to sign in")
	require.Never(tr.t, func() bool { return tr.results() != "" }, 100*time.Millisecond, 10*time.Millisecond, "the call did not wait")
	return h.client.elicitations()
}

// overBoth runs a test with Crush in the agent's process and on a server.
func overBoth(t *testing.T, test func(t *testing.T, connect func(cwd string) *harness)) {
	t.Run("in process", func(t *testing.T) {
		t.Parallel()
		test(t, func(cwd string) *harness { return connect(t, cwd, "") })
	})
	t.Run("over a server", func(t *testing.T) {
		t.Parallel()
		test(t, func(cwd string) *harness { return connectServer(t, cwd, newCrushServer(t)) })
	})
}

func accept(t *testing.T, p acp.CreateElicitationRequest) acp.CreateElicitationResponse {
	followSignIn(t, p.Url.Url)
	return acp.CreateElicitationResponse{Accept: &acp.CreateElicitationAccept{}}
}

// hold makes the client's user look at a prompt until the test answers it or
// the agent withdraws it, which withdrawn counts.
func hold(t *testing.T, h *harness) (answer chan struct{}, withdrawn *atomic.Int32) {
	answer, withdrawn = make(chan struct{}, 10), &atomic.Int32{}
	h.client.setAnswer(func(ctx context.Context, p acp.CreateElicitationRequest) acp.CreateElicitationResponse {
		select {
		case <-answer:
			return accept(t, p)
		case <-ctx.Done():
			withdrawn.Add(1)
			return acp.CreateElicitationResponse{Cancel: &acp.CreateElicitationCancel{}}
		}
	})
	return answer, withdrawn
}

// A call that needs more scopes waits for the user to sign in, asked in the
// thread that made it, and then goes on.
func TestCallWaitsForSignIn(t *testing.T) {
	t.Parallel()
	overBoth(t, func(t *testing.T, connect func(string) *harness) {
		tr := newIssueTracker(t)
		h := connect(tr.cwd)
		answer, _ := hold(t, h)
		h.init(opensLinks)
		var id acp.SessionId
		for range 4 { // Any other thread is the wrong one to ask in.
			id = tr.session(h)
		}

		done := promptAsync(h, id, "create_issue")
		asked := tr.requireWaits(h, 1)
		require.Equal(t, id, asked[0].Url.Session.SessionId)
		require.Contains(t, asked[0].Url.Message, "→ Create Issue would like to reauthorize with these added scopes: issues:write")

		answer <- struct{}{}
		requireStop(t, done, acp.StopReasonEndTurn)
		require.Contains(t, tr.results(), "did create_issue")
		require.Len(t, h.client.elicitations(), 1)
		eventually(t, func() bool {
			h.client.mu.Lock()
			defer h.client.mu.Unlock()
			return slices.Equal(h.client.completed, []acp.ElicitationId{asked[0].Url.ElicitationId})
		}, "the client never heard the sign-in was done")
	})
}

// A call never outlives the prompt it waits for.
func TestCallEndsWithoutSignIn(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		set   func(*testing.T, *issueTracker, *client)
		want  string
		asked int // For each call.
	}{
		"declined": {func(*testing.T, *issueTracker, *client) {}, "declined to sign in", 1}, // The client cancels by default.
		"the editor errored": {func(_ *testing.T, _ *issueTracker, c *client) {
			c.failElicitation = errors.New("no browser")
		}, "declined to sign in", 1},
		"no link": {func(t *testing.T, tr *issueTracker, _ *client) { tr.takePort(t) }, "sign in again to grant", 0},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			overBoth(t, func(t *testing.T, connect func(string) *harness) {
				tr := newIssueTracker(t)
				h := connect(tr.cwd)
				tt.set(t, tr, h.client)
				h.init(opensLinks)
				id := tr.session(h)
				for n := 1; n <= 2; n++ { // The next call asks again.
					requireStop(t, promptAsync(h, id, "create_issue"), acp.StopReasonEndTurn)
					require.Contains(t, tr.results(), tt.want)
					require.Len(t, h.client.elicitations(), n*tt.asked)
				}
			})
		})
	}
}

// A server that needs more scopes to connect asks once. No call waits for it,
// and the user who declined is left alone.
func TestConnectingAsksOnce(t *testing.T) {
	t.Parallel()
	overBoth(t, func(t *testing.T, connect func(string) *harness) {
		tr := newIssueTracker(t)
		connectScope.Store(tr.base, "tools:list")
		h := connect(tr.cwd)
		h.init(opensLinks) // The client declines by default.
		h.newSession()
		eventually(t, func() bool { return len(h.client.elicitations()) > 0 }, "the client was not asked to sign in")
		require.Contains(t, h.client.elicitations()[0].Url.Message, "with these added scopes: tools:list")
		require.Never(t, func() bool { return len(h.client.elicitations()) > 1 }, 1500*time.Millisecond, 20*time.Millisecond, "the client was asked again")

		h.client.setAnswer(func(_ context.Context, p acp.CreateElicitationRequest) acp.CreateElicitationResponse {
			return accept(t, p)
		})
		h.newSession() // Opening a thread asks for what is still pending.
		eventually(t, func() bool { return mcpStates()[tr.name].State == mcptools.StateConnected }, "the MCP server never connected")
	})
}

// Without anyone to ask, the call fails at once.
func TestCallDoesNotWaitWithoutElicitation(t *testing.T) {
	t.Parallel()
	overBoth(t, func(t *testing.T, connect func(string) *harness) {
		tr := newIssueTracker(t)
		h := connect(tr.cwd)
		h.init(acp.ClientCapabilities{Fs: acp.FileSystemCapabilities{ReadTextFile: true}})
		id := tr.session(h)
		requireStop(t, promptAsync(h, id, "create_issue"), acp.StopReasonEndTurn)
		require.Contains(t, tr.results(), "sign in again to grant: issues:write")
		require.Empty(t, h.client.elicitations())
	})
}

// Cancelling the turn or closing the thread takes its prompt away.
func TestCancelledCallWithdrawsSignIn(t *testing.T) {
	t.Parallel()
	for name, stop := range map[string]func(*harness, acp.SessionId) error{
		"cancelled": func(h *harness, id acp.SessionId) error {
			return h.conn.Cancel(h.ctx(), acp.CancelNotification{SessionId: id})
		},
		"closed": func(h *harness, id acp.SessionId) error {
			_, err := h.conn.CloseSession(h.ctx(), acp.CloseSessionRequest{SessionId: id})
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			overBoth(t, func(t *testing.T, connect func(string) *harness) {
				tr := newIssueTracker(t)
				h := connect(tr.cwd)
				_, withdrawn := hold(t, h)
				h.init(opensLinks)
				id := tr.session(h)
				done := promptAsync(h, id, "create_issue")
				tr.requireWaits(h, 1)
				require.NoError(t, stop(h, id))
				requireStop(t, done, acp.StopReasonCancelled)
				eventually(t, func() bool { return withdrawn.Load() == 1 }, "the prompt stayed")
				eventually(t, func() bool { return mcpStates()[tr.name].State == mcptools.StateConnected }, "the sign-in stayed pending")
			})
		})
	}
}

// An editor that quits in process takes its turn along.
func TestQuittingEndsSignIn(t *testing.T) {
	t.Parallel()
	tr := newIssueTracker(t)
	h := connect(t, tr.cwd, "")
	hold(t, h)
	h.init(opensLinks)
	promptAsync(h, tr.session(h), "create_issue")
	tr.requireWaits(h, 1)
	h.close() // Fails if the agent does not shut down.
}

// The turn of another front end in the editor's thread goes on when the editor
// leaves, without waiting for a prompt that went with it.
func TestOverServerLeavingEndsSignIn(t *testing.T) {
	t.Parallel()
	for name, crash := range map[string]bool{"quit": false, "crashed": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			tr := newIssueTracker(t)
			srv := newCrushServer(t)
			editor := srv.client(tr.cwd)
			h := connectWith(t, tr.cwd, Options{Server: editor})
			hold(t, h)
			h.init(opensLinks)
			id := tr.session(h)

			c := srv.client(tr.cwd)
			ws, err := c.CreateWorkspace(h.ctx(), proto.Workspace{Path: tr.cwd, PermissionMode: proto.WorkspacePermissionModeYolo})
			require.NoError(t, err)
			_, err = c.SubscribeEvents(t.Context(), ws.ID)
			require.NoError(t, err)
			require.NoError(t, c.SendMessage(h.ctx(), ws.ID, string(id), "", "create_issue"))
			tr.requireWaits(h, 1)

			if crash {
				require.NoError(t, editor.RetireClient(h.ctx()))
			} else {
				h.close()
			}
			eventually(t, func() bool { return strings.Contains(tr.results(), "sign in again to grant") }, "the call still waits")
		})
	}
}

// A call refused while another sign-in is still finishing is asked about too,
// in its own thread.
func TestSecondRefusalDuringSignIn(t *testing.T) {
	t.Parallel()
	run := func(t *testing.T, tr *issueTracker, h *harness) {
		answer, _ := hold(t, h)
		h.init(opensLinks)
		first, second := tr.session(h), tr.session(h)
		create := promptAsync(h, first, "create_issue")
		tr.requireWaits(h, 1)
		// Its link does not ask for the scope of the second call.
		closing := promptAsync(h, second, "close_issue")
		eventually(t, func() bool { return len(tr.p.sent()) == 2 }, "the second call was never made")
		tr.requireWaits(h, 1)

		answer <- struct{}{}
		requireStop(t, create, acp.StopReasonEndTurn)
		eventually(t, func() bool { return len(h.client.elicitations()) == 2 }, "the second call was stranded")
		asked := h.client.elicitations()[1].Url
		require.Equal(t, acp.SessionId(second), asked.Session.SessionId)
		require.Contains(t, asked.Message, "Close Issue would like to reauthorize with these added scopes: issues:close")
		answer <- struct{}{}
		requireStop(t, closing, acp.StopReasonEndTurn)
		require.Contains(t, tr.results(), "did create_issue")
		require.Contains(t, tr.results(), "did close_issue")
	}
	t.Run("in process", func(t *testing.T) {
		t.Parallel()
		tr := newIssueTracker(t)
		run(t, tr, connect(t, tr.cwd, ""))
	})
	t.Run("over a server", func(t *testing.T) {
		t.Parallel()
		tr := newIssueTracker(t)
		srv := newCrushServer(t)
		up := *srv.handler.Load()
		var signIns atomic.Int32
		slow := http.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			up.ServeHTTP(w, r)
			if strings.HasSuffix(r.URL.Path, "/mcp/auth") && signIns.Add(1) == 1 {
				// The sign-in is over, but the editor only hears once the
				// second call was refused again.
				for range 500 {
					if mcpStates()[tr.name].State == mcptools.StateNeedsAuth {
						time.Sleep(200 * time.Millisecond) // For the event to arrive.
						return
					}
					time.Sleep(10 * time.Millisecond)
				}
			}
		}))
		srv.handler.Store(&slow)
		run(t, tr, connectServer(t, tr.cwd, srv))
	})
}

// A server without the route to host tools still opens threads for an editor
// that only opens links.
func TestSignInOverAnOlderServer(t *testing.T) {
	t.Parallel()
	tr := newIssueTracker(t)
	srv := newCrushServer(t)
	srv.through(func(w http.ResponseWriter, r *http.Request, next http.Handler) {
		if strings.HasSuffix(r.URL.Path, "/host") {
			http.NotFound(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
	h := connectServer(t, tr.cwd, srv)
	h.init(opensLinks)
	requireStop(t, promptAsync(h, tr.session(h), "create_issue"), acp.StopReasonEndTurn)
	require.Contains(t, tr.results(), "sign in again to grant")
}

func TestSignInMessage(t *testing.T) {
	t.Parallel()
	for want, server := range map[string]mcptools.PendingAuthServer{
		"Sign in to the my-tracker MCP server":                                               {Name: "my-tracker"},
		"Tracker would like to reauthorize with these added scopes: a":                       {Name: "tracker", Scopes: []string{"a"}},
		"Tracker → Do It and 1 more would like to reauthorize with these added scopes: a, b": {Name: "tracker", Scopes: []string{"a", "b"}, Callers: []string{"do_it", "x"}},
		"Tracker → doc://a_b would like to reauthorize with these added scopes: a":           {Name: "tracker", Scopes: []string{"a"}, Callers: []string{"doc://a_b"}},
		"Tracker → Do[31M It would like to reauthorize with these added scopes: a b":         {Name: "tracker", Scopes: []string{"a\n\u202eb\x07"}, Callers: []string{"do\x1b[31m_it"}},
	} {
		require.Equal(t, want, signInMessage(server))
	}
}

// Two threads wait for one sign-in. Ending one must not end the other.
func TestSignInMovesToTheThreadThatStillWaits(t *testing.T) {
	t.Parallel()
	for name, stop := range map[string]func(*harness, acp.SessionId) error{
		"cancelled": func(h *harness, id acp.SessionId) error {
			return h.conn.Cancel(h.ctx(), acp.CancelNotification{SessionId: id})
		},
		"closed": func(h *harness, id acp.SessionId) error {
			_, err := h.conn.CloseSession(h.ctx(), acp.CloseSessionRequest{SessionId: id})
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			overBoth(t, func(t *testing.T, connect func(string) *harness) {
				tr := newIssueTracker(t)
				h := connect(tr.cwd)
				answer, withdrawn := hold(t, h)
				h.init(opensLinks)
				first, second := tr.session(h), tr.session(h)
				stopped := promptAsync(h, first, "create_issue")
				tr.requireWaits(h, 1)
				goesOn := promptAsync(h, second, "create_issue")
				eventually(t, func() bool { return len(tr.pending()) == 1 && len(tr.pending()[0].Sessions) == 2 }, "the second call does not wait")

				require.NoError(t, stop(h, first))
				requireStop(t, stopped, acp.StopReasonCancelled)
				eventually(t, func() bool { return len(h.client.elicitations()) == 2 }, "the other thread was not asked")
				require.EqualValues(t, 1, withdrawn.Load())
				require.Equal(t, second, h.client.elicitations()[1].Url.Session.SessionId)
				answer <- struct{}{}
				requireStop(t, goesOn, acp.StopReasonEndTurn)
				require.Contains(t, tr.results(), "did create_issue")
				require.NotContains(t, tr.results(), "declined")
			})
		})
	}
}

// What ends the wait elsewhere takes the editor's prompt away.
func TestPromptGoesWithTheWait(t *testing.T) {
	t.Parallel()
	for name, end := range map[string]func(t *testing.T, tr *issueTracker, id acp.SessionId){
		"cancelled through the backend": func(t *testing.T, tr *issueTracker, id acp.SessionId) {
			b, ws := tr.workspace()
			require.NoError(t, b.CancelSession(ws.ID, string(id)))
		},
		"declined in a TUI": func(_ *testing.T, tr *issueTracker, _ acp.SessionId) {
			_, ws := tr.workspace()
			ws.MCPManager.DeclineAuth(tr.name, "")
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			overBoth(t, func(t *testing.T, connect func(string) *harness) {
				tr := newIssueTracker(t)
				h := connect(tr.cwd)
				_, withdrawn := hold(t, h)
				h.init(opensLinks)
				id := tr.session(h)
				promptAsync(h, id, "create_issue")
				tr.requireWaits(h, 1)
				end(t, tr, id)
				eventually(t, func() bool { return withdrawn.Load() == 1 }, "the prompt stayed")
				eventually(t, func() bool { return mcpStates()[tr.name].State == mcptools.StateConnected }, "the sign-in stayed pending")
			})
		})
	}
}

// The turn ends after the editor started the sign-in, but before it has a link
// to show.
func TestCancelledBeforeThePrompt(t *testing.T) {
	t.Parallel()
	tr := newIssueTracker(t)
	srv := newCrushServer(t)
	starting, cancelled := make(chan struct{}), make(chan struct{})
	srv.through(func(w http.ResponseWriter, r *http.Request, next http.Handler) {
		if strings.HasSuffix(r.URL.Path, "/mcp/auth") {
			close(starting)
			<-cancelled
		}
		next.ServeHTTP(w, r)
	})
	h := connectServer(t, tr.cwd, srv)
	h.init(opensLinks)
	id := tr.session(h)
	done := promptAsync(h, id, "create_issue")
	<-starting
	b, ws := tr.workspace()
	require.NoError(t, b.CancelSession(ws.ID, string(id)))
	requireStop(t, done, acp.StopReasonCancelled)
	close(cancelled)
	require.Never(t, func() bool { return len(h.client.elicitations()) > 0 }, 500*time.Millisecond, 20*time.Millisecond, "the client was asked for nothing")
	require.Equal(t, mcptools.StateConnected, mcpStates()[tr.name].State)
}

// attachTUI opens a thread for a TUI, and returns how to call a tool in it and
// how the TUI leaves.
func (tr *issueTracker) attachTUI(h *harness, srv *crushServer) (thread string, call func(tool string), leave func()) {
	tr.t.Helper()
	c := srv.client(tr.cwd)
	ws, err := c.CreateWorkspace(h.ctx(), proto.Workspace{Path: tr.cwd, PermissionMode: proto.WorkspacePermissionModeYolo})
	require.NoError(tr.t, err)
	// Nobody answers the thread's permission prompts.
	require.NoError(tr.t, c.SetPermissionMode(h.ctx(), ws.ID, proto.WorkspacePermissionModeYolo))
	stream, leave := context.WithCancel(tr.t.Context())
	tr.t.Cleanup(leave)
	_, err = c.SubscribeEvents(stream, ws.ID, crushclient.HostTerminals())
	require.NoError(tr.t, err)
	s, err := c.CreateSession(h.ctx(), ws.ID, "tui")
	require.NoError(tr.t, err)
	return s.ID, func(tool string) {
		require.NoError(tr.t, c.SendMessage(h.ctx(), ws.ID, s.ID, "", tool))
	}, leave
}

func TestCallEndsWhenTheLastTUILeaves(t *testing.T) {
	t.Parallel()
	tr := newIssueTracker(t)
	srv := newCrushServer(t)
	srv.b.SetDetachGrace(time.Second)
	h := connectServer(t, tr.cwd, srv)
	h.init(opensLinks)
	tr.session(h)
	_, call, leave := tr.attachTUI(h, srv)
	call("create_issue")
	eventually(t, func() bool { return len(tr.pending()) == 1 }, "the call does not wait")
	require.Empty(t, tr.results())
	leave()
	require.Never(t, func() bool { return tr.results() != "" }, 300*time.Millisecond, 10*time.Millisecond, "the TUI may be back")
	eventually(t, func() bool { return strings.Contains(tr.results(), "sign in again to grant") }, "the call still waits")
	require.Empty(t, h.client.elicitations())
}

// An editor whose thread no longer waits leaves the sign-in to the TUI whose
// thread does.
func TestEditorLeavesTheSignInToATUI(t *testing.T) {
	t.Parallel()
	tr := newIssueTracker(t)
	srv := newCrushServer(t)
	h := connectServer(t, tr.cwd, srv)
	_, withdrawn := hold(t, h)
	h.init(opensLinks)
	id := tr.session(h)
	done := promptAsync(h, id, "create_issue")
	tr.requireWaits(h, 1)
	thread, call, _ := tr.attachTUI(h, srv)
	call("create_issue")
	eventually(t, func() bool { return len(tr.pending()) == 1 && len(tr.pending()[0].Sessions) == 2 }, "the TUI's call does not wait")

	require.NoError(t, h.conn.Cancel(h.ctx(), acp.CancelNotification{SessionId: id}))
	requireStop(t, done, acp.StopReasonCancelled)
	eventually(t, func() bool { return withdrawn.Load() == 1 }, "the prompt stayed")
	b, ws := tr.workspace()
	link := ""
	signedIn := make(chan error, 1)
	eventually(t, func() bool { link, _ = b.MCPAuthURL(ws.ID, tr.name); return link == "" }, "the editor keeps its sign-in")
	eventually(t, func() bool {
		pending := tr.pending()
		return len(pending) == 1 && slices.Equal(pending[0].Sessions, []string{thread})
	}, "the TUI's call does not wait any more")
	go func() {
		err := b.MCPAuthenticate(t.Context(), ws.ID, tr.name)
		for errors.Is(err, mcptools.ErrAuthInProgress) { // The editor's is just ending.
			time.Sleep(10 * time.Millisecond)
			err = b.MCPAuthenticate(t.Context(), ws.ID, tr.name)
		}
		signedIn <- err
	}()
	eventually(t, func() bool { link, _ = b.MCPAuthURL(ws.ID, tr.name); return link != "" }, "the TUI cannot sign in")
	followSignIn(t, link)
	require.NoError(t, <-signedIn)
	eventually(t, func() bool { return strings.Contains(tr.results(), "did create_issue") }, "the TUI's call did not go on")
}

// A sign-in that cannot start is not tried for ever.
func TestConnectingWithoutALink(t *testing.T) {
	t.Parallel()
	tr := newIssueTracker(t)
	connectScope.Store(tr.base, "tools:list")
	tr.takePort(t)
	srv := newCrushServer(t)
	var tries atomic.Int32
	srv.through(func(w http.ResponseWriter, r *http.Request, next http.Handler) {
		if strings.HasSuffix(r.URL.Path, "/mcp/auth") {
			tries.Add(1)
		}
		next.ServeHTTP(w, r)
	})
	h := connectServer(t, tr.cwd, srv)
	h.init(opensLinks)
	h.newSession()
	eventually(t, func() bool { return tries.Load() > 0 }, "the sign-in was never tried")
	time.Sleep(time.Second) // Opening the thread and the event may both ask.
	settled := tries.Load()
	require.Never(t, func() bool { return tries.Load() > settled }, 2*time.Second, 50*time.Millisecond, "the sign-in is tried again")
}

// Another front end may be signing in, though its link is not there yet.
func TestSignInWaitsForAnotherFrontEnd(t *testing.T) {
	t.Parallel()
	overBoth(t, func(t *testing.T, connect func(string) *harness) {
		tr := newIssueTracker(t)
		h := connect(tr.cwd)
		h.init(opensLinks)
		id := tr.session(h)
		_, ws := tr.workspace()
		finish, cancel, err := ws.MCPManager.BeginAuth(tr.name)
		require.NoError(t, err)
		defer cancel()
		done := promptAsync(h, id, "create_issue")
		eventually(t, func() bool { return len(tr.pending()) == 1 }, "the call does not wait")
		tr.requireWaits(h, 0)

		signedIn := make(chan error, 1)
		go func() { signedIn <- finish(t.Context()) }()
		eventually(t, func() bool { return ws.MCPManager.MCPAuthURL(tr.name) != "" }, "the sign-in has no link")
		followSignIn(t, ws.MCPManager.MCPAuthURL(tr.name))
		require.NoError(t, <-signedIn)
		requireStop(t, done, acp.StopReasonEndTurn)
		require.Contains(t, tr.results(), "did create_issue")
		require.Empty(t, h.client.elicitations())
	})
}

// A server that still needs to be signed in to connects nobody, so the editor
// asks once another front end gave up on that.
func TestSignInAfterAnotherFrontEndFailed(t *testing.T) {
	t.Parallel()
	tr := newIssueTracker(t)
	connectScope.Store(tr.base, "tools:list")
	srv := newCrushServer(t)
	c := srv.client(tr.cwd)
	ws, err := c.CreateWorkspace(t.Context(), proto.Workspace{Path: tr.cwd})
	require.NoError(t, err)
	_, err = c.SubscribeEvents(t.Context(), ws.ID)
	require.NoError(t, err)
	eventually(t, func() bool { return mcpStates()[tr.name].State == mcptools.StateNeedsAuth }, "the server asks for nothing")
	_, local := tr.workspace()
	finish, cancel, err := local.MCPManager.BeginAuth(tr.name)
	require.NoError(t, err)
	defer cancel()

	h := connectServer(t, tr.cwd, srv)
	hold(t, h)
	h.init(opensLinks)
	h.newSession()
	require.Never(t, func() bool { return len(h.client.elicitations()) > 0 }, time.Second, 20*time.Millisecond, "the editor did not wait")
	gaveUp, giveUp := context.WithCancel(t.Context())
	giveUp()
	require.Error(t, finish(gaveUp))
	eventually(t, func() bool { return len(h.client.elicitations()) == 1 }, "the editor never asked")
}

// Another thread's prompt asks for what its call needs, and no longer for what
// the call that left did.
func TestNextPromptOnlyAsksForWhatStillWaits(t *testing.T) {
	t.Parallel()
	overBoth(t, func(t *testing.T, connect func(string) *harness) {
		tr := newIssueTracker(t)
		h := connect(tr.cwd)
		answer, _ := hold(t, h)
		h.init(opensLinks)
		first, second := tr.session(h), tr.session(h)
		stopped := promptAsync(h, first, "create_issue")
		tr.requireWaits(h, 1)
		goesOn := promptAsync(h, second, "close_issue")
		eventually(t, func() bool { return len(tr.pending()) == 1 && len(tr.pending()[0].Sessions) == 2 }, "the second call does not wait")
		require.NoError(t, h.conn.Cancel(h.ctx(), acp.CancelNotification{SessionId: first}))
		requireStop(t, stopped, acp.StopReasonCancelled)
		eventually(t, func() bool { return len(h.client.elicitations()) == 2 }, "the other thread was not asked")
		asked := h.client.elicitations()[1]
		require.Contains(t, asked.Url.Message, "→ Close Issue would like to reauthorize with these added scopes: issues:close")
		require.Equal(t, []string{"issues:close"}, scopesAsked(t, asked))
		answer <- struct{}{}
		requireStop(t, goesOn, acp.StopReasonEndTurn)
		require.Contains(t, tr.results(), "did close_issue")
	})
}

// The thread whose call raised the sign-in may be cancelled before the link is
// there. The first prompt is then for the other one.
func TestFirstPromptGoesToAThreadThatWaits(t *testing.T) {
	t.Parallel()
	tr := newIssueTracker(t)
	srv := newCrushServer(t)
	linked, cancelled := make(chan struct{}), make(chan struct{})
	var once atomic.Bool
	srv.through(func(w http.ResponseWriter, r *http.Request, next http.Handler) {
		if strings.HasSuffix(r.URL.Path, "/mcp/auth-url") {
			if _, ws := tr.workspace(); ws.MCPManager.MCPAuthURL(tr.name) != "" && once.CompareAndSwap(false, true) {
				close(linked)
				<-cancelled
			}
		}
		next.ServeHTTP(w, r)
	})
	h := connectServer(t, tr.cwd, srv)
	hold(t, h)
	h.init(opensLinks)
	first, second := tr.session(h), tr.session(h)
	stopped := promptAsync(h, first, "create_issue")
	<-linked
	promptAsync(h, second, "create_issue")
	eventually(t, func() bool { return len(tr.pending()) == 1 && len(tr.pending()[0].Sessions) == 2 }, "the second call does not wait")
	b, ws := tr.workspace()
	require.NoError(t, b.CancelSession(ws.ID, string(first)))
	requireStop(t, stopped, acp.StopReasonCancelled)
	close(cancelled)
	eventually(t, func() bool { return len(h.client.elicitations()) > 0 }, "nobody was asked")
	require.Equal(t, second, h.client.elicitations()[0].Url.Session.SessionId)
}

// Failing to read what is pending says nothing about the calls that wait, which
// are asked about however long it takes.
func TestUnreadRequestIsNotDeclined(t *testing.T) {
	t.Parallel()
	tr := newIssueTracker(t)
	srv := newCrushServer(t)
	var failing atomic.Int32
	srv.through(func(w http.ResponseWriter, r *http.Request, next http.Handler) {
		if strings.HasSuffix(r.URL.Path, "/mcp/pending-auth") && failing.Add(-1) >= 0 {
			http.Error(w, "busy", http.StatusBadGateway)
			return
		}
		next.ServeHTTP(w, r)
	})
	h := connectServer(t, tr.cwd, srv)
	answer, _ := hold(t, h)
	h.init(opensLinks)
	id := tr.session(h)
	time.Sleep(200 * time.Millisecond) // Opening the thread reads it too.

	failing.Store(3 * signInReads)
	done := promptAsync(h, id, "create_issue")
	tr.requireWaits(h, 1)
	answer <- struct{}{}
	requireStop(t, done, acp.StopReasonEndTurn)
	require.Contains(t, tr.results(), "did create_issue")
}

// A reconnect asks for what is pending, but not what the user said no to.
func TestReconnectingSparesAUserWhoDeclined(t *testing.T) {
	t.Parallel()
	tr := newIssueTracker(t)
	connectScope.Store(tr.base, "tools:list")
	srv := newCrushServer(t)
	var streams atomic.Int32
	srv.through(func(w http.ResponseWriter, r *http.Request, next http.Handler) {
		if strings.HasSuffix(r.URL.Path, "/events") {
			streams.Add(1)
		}
		next.ServeHTTP(w, r)
	})
	h := connectServer(t, tr.cwd, srv)
	h.init(opensLinks) // The client declines by default.
	h.newSession()
	eventually(t, func() bool { return len(h.client.elicitations()) == 1 }, "the client was not asked to sign in")
	time.Sleep(time.Second) // For the sign-in to end.
	before := streams.Load()
	srv.hs.CloseClientConnections()
	eventually(t, func() bool { return streams.Load() > before }, "the editor did not reconnect")
	require.Never(t, func() bool { return len(h.client.elicitations()) > 1 }, 2*time.Second, 20*time.Millisecond, "the client was asked again")
	h.newSession()
	eventually(t, func() bool { return len(h.client.elicitations()) == 2 }, "opening a thread asks again")
}

// No request is pending for a first sign-in, which moves on all the same.
func TestFirstSignInMovesToAnotherThread(t *testing.T) {
	t.Parallel()
	overBoth(t, func(t *testing.T, connect func(string) *harness) {
		cwd := t.TempDir()
		script(t, cwd, func(request) reply { return say("Done") })
		port := freePort(t)
		name := fmt.Sprintf("first-%d", port)
		addMCP(t, cwd, name, map[string]any{"type": "http", "url": oauthMCP(t), "oauth": true, "oauth_callback_port": port})
		h := connect(cwd)
		answer, _ := hold(t, h)
		h.init(opensLinks)
		h.newSession()
		eventually(t, func() bool { return len(h.client.elicitations()) == 1 }, "the client was not asked to sign in")
		h.newSession()
		asked := h.client.elicitations()[0].Url.Session.SessionId
		_, err := h.conn.CloseSession(h.ctx(), acp.CloseSessionRequest{SessionId: asked})
		require.NoError(t, err)
		eventually(t, func() bool { return len(h.client.elicitations()) == 2 }, "the other thread was not asked")
		require.NotEqual(t, asked, h.client.elicitations()[1].Url.Session.SessionId)
		answer <- struct{}{}
		eventually(t, func() bool { return mcpStates()[name].State == mcptools.StateConnected }, "the MCP server never connected")
	})
}
