package acp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"

	mcptools "github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/backend"
	crushclient "github.com/charmbracelet/crush/internal/client"
	"github.com/charmbracelet/crush/internal/client/clienttest"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/server"
)

// timeout bounds every wait of a test.
const timeout = 30 * time.Second

// provider is a scripted OpenAI-compatible model. turn picks the reply to
// each request of the agents under test; a request that offers no tools,
// such as the one naming the session, gets a fixed title.
type provider struct {
	*httptest.Server
	t    *testing.T
	turn func(request) reply
	ids  atomic.Int64

	mu       sync.Mutex
	requests []request
}

const scriptedTitle = "Scripted title"

// script serves the model of the project in cwd, the only one it has.
func script(t *testing.T, cwd string, turn func(request) reply) *provider {
	t.Helper()
	p := &provider{t: t, turn: turn}
	p.Server = httptest.NewServer(http.HandlerFunc(p.serve))
	t.Cleanup(p.Close)

	cfg := fmt.Sprintf(`{
  "options": {"disable_default_providers": true, "disable_provider_auto_update": true},
  "providers": {"mock": {"id": "mock", "name": "Mock", "type": "openai-compat", "base_url": %q, "api_key": "test",
    "models": [
      {"id": "mock-model", "name": "Mock", "context_window": 200000, "default_max_tokens": 4096,
       "cost_per_1m_in": 3, "cost_per_1m_out": 15,
       "capabilities": {"vision": true, "audio": true},
       "reasoning": {"thinking": "toggleable", "default_effort_level": "low",
                     "effort_levels": [{"value": "low", "display": "Low"}, {"value": "high", "display": "High"}]}},
      {"id": "mock-small", "name": "Mock Small", "context_window": 200000, "default_max_tokens": 4096}]}},
  "models": {"large": {"provider": "mock", "model": "mock-model"}, "small": {"provider": "mock", "model": "mock-small"}}
}`, p.URL)
	require.NoError(t, os.WriteFile(filepath.Join(cwd, "crush.json"), []byte(cfg), 0o644))
	return p
}

// sent returns the requests of the agents under test so far.
func (p *provider) sent() []request {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.requests)
}

func (p *provider) serve(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return // The turn asking was cancelled or its server stopped.
	}
	req := request{body: string(body)}
	if err := json.Unmarshal(body, &req); err != nil {
		p.t.Errorf("decode request: %v", err)
		return
	}
	rep := reply{text: scriptedTitle}
	if len(req.Tools) > 0 {
		p.mu.Lock()
		p.requests = append(p.requests, req)
		p.mu.Unlock()
		rep = p.turn(req)
	}

	w.Header().Set("Content-Type", "text/event-stream")
	send := func(delta map[string]any, finish any) {
		data, err := json.Marshal(map[string]any{
			"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish}},
		})
		if err != nil {
			p.t.Errorf("encode reply: %v", err)
			return
		}
		fmt.Fprintf(w, "data: %s\n\n", data)
		w.(http.Flusher).Flush()
	}
	if rep.thinking != "" {
		send(map[string]any{"role": "assistant", "reasoning_content": rep.thinking}, nil)
	}
	if rep.text != "" {
		send(map[string]any{"role": "assistant", "content": rep.text}, nil)
	}
	for i, c := range rep.calls {
		args, err := json.Marshal(c.args)
		if err != nil {
			p.t.Errorf("encode %s arguments: %v", c.name, err)
			return
		}
		send(map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{
			"index":    i,
			"id":       fmt.Sprintf("call_%d", p.ids.Add(1)),
			"type":     "function",
			"function": map[string]any{"name": c.name, "arguments": string(args)},
		}}}, nil)
	}
	if rep.hold != nil {
		select {
		case <-rep.hold:
		case <-r.Context().Done():
			return
		}
	}
	finish := rep.finish
	if finish == "" {
		finish = "stop"
		if len(rep.calls) > 0 {
			finish = "tool_calls"
		}
	}
	send(map[string]any{}, finish)
	if rep.tokens != [2]int64{} {
		data, err := json.Marshal(map[string]any{"choices": []any{}, "usage": map[string]any{
			"prompt_tokens": rep.tokens[0], "completion_tokens": rep.tokens[1], "total_tokens": rep.tokens[0] + rep.tokens[1],
		}})
		if err != nil {
			p.t.Errorf("encode usage: %v", err)
			return
		}
		fmt.Fprintf(w, "data: %s\n\n", data)
	}
	fmt.Fprint(w, "data: [DONE]\n\n")
}

// request is what the scripts read of a chat completion request.
type request struct {
	Model    string        `json:"model"`
	Messages []chatMessage `json:"messages"`
	Tools    []chatTool    `json:"tools"`

	body string
}

type chatMessage struct {
	Role       string          `json:"role"`
	Content    json.RawMessage `json:"content"`
	ToolCallID string          `json:"tool_call_id"`
	ToolCalls  []struct {
		ID       string `json:"id"`
		Function struct {
			Name string `json:"name"`
		} `json:"function"`
	} `json:"tool_calls"`
}

type chatTool struct {
	Function struct {
		Name string `json:"name"`
	} `json:"function"`
}

// offers reports whether the model may call the named tool.
func (r request) offers(name string) bool {
	return slices.ContainsFunc(r.Tools, func(t chatTool) bool { return t.Function.Name == name })
}

// steps names the tools whose results came back since the user's last
// prompt, in order: what the model did so far in this turn.
func (r request) steps() []string {
	names := make(map[string]string)
	var steps []string
	for _, m := range r.Messages {
		switch m.Role {
		case "user":
			steps = nil
		case "assistant":
			for _, tc := range m.ToolCalls {
				names[tc.ID] = tc.Function.Name
			}
		case "tool":
			steps = append(steps, names[m.ToolCallID])
		}
	}
	return steps
}

// last names the tool whose result the request ends with, or is empty
// when it ends with the user's prompt.
func (r request) last() string {
	steps := r.steps()
	if len(steps) == 0 {
		return ""
	}
	return steps[len(steps)-1]
}

// prompt is the text of the last user message.
func (r request) prompt() string {
	for _, m := range slices.Backward(r.Messages) {
		if m.Role != "user" {
			continue
		}
		var text string
		if json.Unmarshal(m.Content, &text) == nil {
			return text
		}
		var parts []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		_ = json.Unmarshal(m.Content, &parts)
		var b strings.Builder
		for _, part := range parts {
			b.WriteString(part.Text)
		}
		return b.String()
	}
	return ""
}

// reply is one scripted model response.
type reply struct {
	thinking, text string
	calls          []call
	// finish is the finish reason; empty means tool_calls when the reply
	// calls tools, and stop otherwise.
	finish string
	// hold keeps the response open after its content, until it closes or
	// the request ends.
	hold <-chan struct{}
	// tokens are the prompt and completion tokens the reply reports using.
	tokens [2]int64
}

type call struct {
	name string
	args any
}

func say(text string) reply           { return reply{text: text} }
func use(name string, args any) reply { return reply{calls: []call{{name, args}}} }

// client is the editor side of a test: it records what the agent sends it
// and answers the agent's requests.
type client struct {
	mu sync.Mutex
	// notes are the session updates, in the order they came.
	notes []acp.SessionNotification
	// permissions are the permission requests, and seen how many updates
	// had come when each was made.
	permissions []acp.RequestPermissionRequest
	seen        []int
	questions   []acp.CreateElicitationRequest
	// allow answers a permission request; nil allows it once.
	allow func(context.Context, acp.RequestPermissionRequest) acp.RequestPermissionResponse
	// answer answers a question; nil cancels it.
	answer func(context.Context, acp.CreateElicitationRequest) acp.CreateElicitationResponse

	// failElicitation, when set, is the answer to every elicitation.
	failElicitation error

	// completed are the elicitations the agent said were done.
	completed []acp.ElicitationId

	// buffers are files open with changes not saved, by path; reads and
	// writes are the files the agent read and wrote through the client.
	buffers       map[string]string
	reads, writes []string
	// terminals are the commands run for the agent, by terminal ID, and
	// commands what each ran; killed and released name terminals.
	terminals map[string]*terminal
	commands  []string
	// holdTerminal, when set, delays the answer to CreateTerminal.
	holdTerminal     chan struct{}
	killed, released []string
}

var _ acp.Client = (*client)(nil)

func (c *client) SessionUpdate(_ context.Context, n acp.SessionNotification) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.notes = append(c.notes, n)
	return nil
}

func (c *client) RequestPermission(ctx context.Context, p acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error) {
	c.mu.Lock()
	c.permissions = append(c.permissions, p)
	c.seen = append(c.seen, len(c.notes))
	allow := c.allow
	c.mu.Unlock()
	if allow == nil {
		return pick(allowOnce), nil
	}
	return allow(ctx, p), nil
}

func (c *client) CreateElicitation(ctx context.Context, p acp.CreateElicitationRequest) (acp.CreateElicitationResponse, error) {
	c.mu.Lock()
	c.questions = append(c.questions, p)
	answer, fail := c.answer, c.failElicitation
	c.mu.Unlock()
	if fail != nil {
		return acp.CreateElicitationResponse{}, fail
	}
	if answer == nil {
		return acp.CreateElicitationResponse{Cancel: &acp.CreateElicitationCancel{}}, nil
	}
	return answer(ctx, p), nil
}

func (c *client) CompleteElicitation(_ context.Context, n acp.CompleteElicitationNotification) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.completed = append(c.completed, n.ElicitationId)
	return nil
}

// ReadTextFile reads a buffer the test left unsaved, or the file.
func (c *client) ReadTextFile(_ context.Context, p acp.ReadTextFileRequest) (acp.ReadTextFileResponse, error) {
	c.mu.Lock()
	c.reads = append(c.reads, p.Path)
	content, unsaved := c.buffers[p.Path]
	c.mu.Unlock()
	if unsaved {
		return acp.ReadTextFileResponse{Content: content}, nil
	}
	data, err := os.ReadFile(p.Path)
	if err != nil {
		return acp.ReadTextFileResponse{}, acp.NewRequestError(-32002, "Resource not found", map[string]string{"path": p.Path})
	}
	return acp.ReadTextFileResponse{Content: string(data)}, nil
}

// WriteTextFile saves the content, as an editor saving its buffer does.
func (c *client) WriteTextFile(_ context.Context, p acp.WriteTextFileRequest) (acp.WriteTextFileResponse, error) {
	c.mu.Lock()
	c.writes = append(c.writes, p.Path)
	delete(c.buffers, p.Path)
	c.mu.Unlock()
	return acp.WriteTextFileResponse{}, os.WriteFile(p.Path, []byte(p.Content), 0o644)
}

// shellArgs is how Crush asks the client's terminal to run a command
// line: through sh on Unix, and cmd on Windows.
var shellArgs = map[bool]string{true: "/C", false: "-c"}[runtime.GOOS == "windows"]

// terminal is a command the test client runs for the agent.
type terminal struct {
	cmd  *exec.Cmd
	out  *lockedBuffer
	done chan struct{}
}

// lockedBuffer is output a running command writes while it is read.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func (c *client) CreateTerminal(_ context.Context, p acp.CreateTerminalRequest) (acp.CreateTerminalResponse, error) {
	cmd := exec.Command(p.Command, p.Args...) //nolint:noctx
	if p.Cwd != nil {
		cmd.Dir = *p.Cwd
	}
	cmd.Env = os.Environ()
	for _, e := range p.Env {
		cmd.Env = append(cmd.Env, e.Name+"="+e.Value)
	}
	out := &lockedBuffer{}
	cmd.Stdout, cmd.Stderr = out, out
	if err := cmd.Start(); err != nil {
		return acp.CreateTerminalResponse{}, err
	}
	t := &terminal{cmd: cmd, out: out, done: make(chan struct{})}
	go func() {
		_ = cmd.Wait()
		close(t.done)
	}()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.terminals == nil {
		c.terminals = make(map[string]*terminal)
	}
	id := fmt.Sprintf("term-%d", len(c.terminals)+1)
	c.terminals[id] = t
	c.commands = append(c.commands, strings.Join(p.Args, " "))
	if hold := c.holdTerminal; hold != nil {
		c.mu.Unlock()
		<-hold
		c.mu.Lock()
	}
	return acp.CreateTerminalResponse{TerminalId: acp.TerminalId(id)}, nil
}

func (c *client) terminal(id acp.TerminalId) *terminal {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.terminals[string(id)]
}

func (c *client) KillTerminal(_ context.Context, p acp.KillTerminalRequest) (acp.KillTerminalResponse, error) {
	c.mu.Lock()
	c.killed = append(c.killed, string(p.TerminalId))
	c.mu.Unlock()
	_ = c.terminal(p.TerminalId).cmd.Process.Kill()
	return acp.KillTerminalResponse{}, nil
}

// TerminalOutput is the output so far, and how the command ended once it
// has.
func (c *client) TerminalOutput(_ context.Context, p acp.TerminalOutputRequest) (acp.TerminalOutputResponse, error) {
	t := c.terminal(p.TerminalId)
	resp := acp.TerminalOutputResponse{Output: t.out.String()}
	select {
	case <-t.done:
		code := int64(t.cmd.ProcessState.ExitCode())
		resp.Output = t.out.String()
		resp.ExitStatus = &acp.TerminalExitStatus{ExitCode: &code}
	default:
	}
	return resp, nil
}

func (c *client) ReleaseTerminal(_ context.Context, p acp.ReleaseTerminalRequest) (acp.ReleaseTerminalResponse, error) {
	c.mu.Lock()
	c.released = append(c.released, string(p.TerminalId))
	c.mu.Unlock()
	return acp.ReleaseTerminalResponse{}, nil
}

func (c *client) WaitForTerminalExit(ctx context.Context, p acp.WaitForTerminalExitRequest) (acp.WaitForTerminalExitResponse, error) {
	t := c.terminal(p.TerminalId)
	select {
	case <-t.done:
	case <-ctx.Done():
		return acp.WaitForTerminalExitResponse{}, ctx.Err()
	}
	code := int64(t.cmd.ProcessState.ExitCode())
	return acp.WaitForTerminalExitResponse{ExitCode: &code}, nil
}

func (c *client) setAllow(fn func(context.Context, acp.RequestPermissionRequest) acp.RequestPermissionResponse) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.allow = fn
}

func (c *client) setAnswer(fn func(context.Context, acp.CreateElicitationRequest) acp.CreateElicitationResponse) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.answer = fn
}

// updates returns the updates the client got about a session.
func (c *client) updates(id acp.SessionId) []acp.SessionUpdate {
	c.mu.Lock()
	defer c.mu.Unlock()
	var list []acp.SessionUpdate
	for _, n := range c.notes {
		if n.SessionId == id {
			list = append(list, n.Update)
		}
	}
	return list
}

func (c *client) notifications() []acp.SessionNotification {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.notes)
}

func (c *client) permissionRequests() []acp.RequestPermissionRequest {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.permissions)
}

func (c *client) elicitations() []acp.CreateElicitationRequest {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.questions)
}

func pick(id acp.PermissionOptionId) acp.RequestPermissionResponse {
	return acp.RequestPermissionResponse{Outcome: acp.RequestPermissionOutcome{
		Selected: &acp.RequestPermissionOutcomeSelected{OptionId: id, Outcome: "selected"},
	}}
}

var cancelled = acp.RequestPermissionResponse{Outcome: acp.RequestPermissionOutcome{
	Cancelled: &acp.RequestPermissionOutcomeCancelled{Outcome: "cancelled"},
}}

// harness is an agent serving a client over pipes, as `crush acp` serves
// an editor over stdio.
type harness struct {
	t      *testing.T
	cwd    string
	client *client
	conn   *acp.ClientSideConnection
	stdin  *io.PipeWriter
	stdout *io.PipeWriter
	out    *recorder
	served chan error
	once   sync.Once
}

// connect starts an agent in cwd and connects a client to it. mode is the
// permission mode the agent starts in; empty means the configured one.
func connect(t *testing.T, cwd string, mode proto.WorkspacePermissionMode) *harness {
	t.Helper()
	return connectWith(t, cwd, Options{PermissionMode: mode})
}

// crushServer is a Crush server in the test's process, as `crush server`
// runs one.
type crushServer struct {
	t    *testing.T
	host string
	b    *backend.Backend
	hs   *httptest.Server
	// handler is the running server's.
	handler atomic.Pointer[http.Handler]
}

func newCrushServer(t *testing.T) *crushServer {
	t.Helper()
	s := &crushServer{t: t}
	s.start()
	s.hs = clienttest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		(*s.handler.Load()).ServeHTTP(w, r)
	}))
	t.Cleanup(s.hs.Close)
	// A client only waits so long for its workspace to close, and Windows
	// can't remove the test's directory while the database is open.
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		require.NoError(t, s.b.ShutdownWorkspaces(ctx))
	})
	u, err := url.Parse(s.hs.URL)
	require.NoError(t, err)
	s.host = u.Host
	return s
}

func (s *crushServer) start() {
	srv := server.NewServer(nil, "tcp", "127.0.0.1:0")
	trackBackend(srv.Backend())
	s.b = srv.Backend()
	h := srv.Handler()
	s.handler.Store(&h)
}

// restart replaces the server with a new one on the same address, which
// knows nothing of what the old one had open.
func (s *crushServer) restart() {
	s.t.Helper()
	old := s.b
	s.start()
	require.NoError(s.t, old.ShutdownWorkspaces(s.t.Context()))
	s.hs.CloseClientConnections()
}

// client connects a new client to the server, as one more TUI or `crush
// acp` would. It leaves the server when the test ends.
func (s *crushServer) client(cwd string) *crushclient.Client {
	s.t.Helper()
	c, err := crushclient.NewClient(cwd, "tcp", s.host)
	require.NoError(s.t, err)
	s.t.Cleanup(func() { _ = c.RetireClient(context.Background()) })
	return c
}

// connectServer starts an agent in cwd that works through the Crush server
// srv, and connects a client to it.
func connectServer(t *testing.T, cwd string, srv *crushServer) *harness {
	t.Helper()
	return connectWith(t, cwd, Options{Server: srv.client(cwd)})
}

func connectWith(t *testing.T, cwd string, opts Options) *harness {
	t.Helper()
	store, err := config.Init(t.Context(), cwd, "", false)
	require.NoError(t, err)
	opts.Config = store

	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	h := &harness{
		t:      t,
		cwd:    cwd,
		client: &client{},
		stdin:  inW,
		stdout: outW,
		out:    &recorder{},
		served: make(chan error, 1),
	}
	go func() {
		h.served <- Serve(context.Background(), inR, io.MultiWriter(outW, h.out), opts)
	}()
	h.conn = acp.NewClientSideConnection(h.client, inW, outR)
	t.Cleanup(h.close)
	return h
}

// close closes the agent's input, as an editor quitting does, and waits
// for the agent to shut down. Everything it wrote must have been JSON-RPC.
func (h *harness) close() {
	h.once.Do(func() {
		_ = h.stdin.Close()
		select {
		case err := <-h.served:
			require.NoError(h.t, err)
		case <-time.After(timeout):
			h.t.Fatal("the agent did not shut down once its input closed")
		}
		_ = h.stdout.Close()
		h.out.requireJSONRPC(h.t)
	})
}

func (h *harness) ctx() context.Context {
	ctx, cancel := context.WithTimeout(h.t.Context(), timeout)
	h.t.Cleanup(cancel)
	return ctx
}

func (h *harness) init(caps acp.ClientCapabilities) acp.InitializeResponse {
	h.t.Helper()
	resp, err := h.conn.Initialize(h.ctx(), acp.InitializeRequest{
		ProtocolVersion:    acp.ProtocolVersionNumber,
		ClientCapabilities: caps,
	})
	require.NoError(h.t, err)
	return resp
}

func (h *harness) newSession() acp.NewSessionResponse {
	h.t.Helper()
	resp, err := h.conn.NewSession(h.ctx(), acp.NewSessionRequest{Cwd: h.cwd, McpServers: []acp.McpServer{}})
	require.NoError(h.t, err)
	return resp
}

// newSessionWithMCP starts a session that brings the MCP server at url, and
// waits until Crush has connected to it. It returns the session and the
// name Crush gave the server.
func (h *harness) newSessionWithMCP(url string) (acp.SessionId, string) {
	h.t.Helper()
	resp, err := h.conn.NewSession(h.ctx(), acp.NewSessionRequest{Cwd: h.cwd, McpServers: []acp.McpServer{
		{Http: &acp.McpServerHttpInline{Type: "http", Name: "probe", Url: url, Headers: []acp.HttpHeader{}}},
	}})
	require.NoError(h.t, err)
	eventually(h.t, func() bool { return len(mcpServersAt(url)) > 0 }, "Crush never connected to the session's MCP server")
	servers := mcpServersAt(url)
	require.Len(h.t, servers, 1, "Crush runs the MCP server more than once")
	return resp.SessionId, servers[0]
}

// mcpServersAt names the MCP servers at url that Crush is connected to.
// backends are the Crush backends the tests started, whose projects' MCP
// servers [mcpStates] reports.
var backends struct {
	mu  sync.Mutex
	all []*backend.Backend
}

func trackBackend(b *backend.Backend) {
	backends.mu.Lock()
	defer backends.mu.Unlock()
	backends.all = append(backends.all, b)
}

func init() {
	start := newBackend
	newBackend = func(ctx context.Context, cfg *config.ConfigStore) *backend.Backend {
		b := start(ctx, cfg)
		trackBackend(b)
		return b
	}
}

// mcpStates are the MCP servers of every project the tests opened, by
// name. Each test serves its own, so their names and URLs do not clash.
func mcpStates() map[string]mcptools.ClientInfo {
	backends.mu.Lock()
	all := slices.Clone(backends.all)
	backends.mu.Unlock()
	states := make(map[string]mcptools.ClientInfo)
	for _, b := range all {
		for _, w := range b.ListWorkspaces() {
			ws, err := b.GetWorkspace(w.ID)
			if err != nil || ws.App == nil || ws.MCPManager == nil {
				continue
			}
			maps.Copy(states, ws.MCPManager.GetStates())
		}
	}
	return states
}

func mcpServersAt(url string) []string {
	var names []string
	for name, info := range mcpStates() {
		if info.State == mcptools.StateConnected && info.Counts.Tools > 0 && info.Config.URL == url {
			names = append(names, name)
		}
	}
	return names
}

// issueTools are tools of the servers of [oauthMCP], and the scope each needs.
var issueTools = map[string]string{"create_issue": "issues:write", "close_issue": "issues:close"}

// connectScope is the scope that listing tools needs, by the base URL of a
// server of [oauthMCP]. Without an entry it needs none.
var connectScope sync.Map

// oauthMCP serves mcpProbe's server behind OAuth, with an authorization
// server that hands a token to whoever follows its sign-in link, with the
// scopes the link asked for (see [followSignIn]). It returns the URL of the MCP
// server.
func oauthMCP(t *testing.T) string {
	t.Helper()
	probe := mcpProbeWith(t, nil, issueTools)
	target, err := url.Parse(probe.URL)
	require.NoError(t, err)
	proxy := httputil.NewSingleHostReverseProxy(target)
	var base string
	writeJSON := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		login := r.Header.Get("Authorization")
		if !strings.HasPrefix(login, "Bearer signed-in") {
			w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="`+base+`/.well-known/oauth-protected-resource/mcp"`)
			http.Error(w, "sign in first", http.StatusUnauthorized)
			return
		}
		body, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(body))
		if guard, _ := connectScope.Load(base); guard != nil && bytes.Contains(body, []byte(`"method":"tools/list"`)) && !slices.Contains(strings.Split(login, "+"), guard.(string)) {
			w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer error="insufficient_scope", scope=%q`, guard))
			http.Error(w, "sign in for more", http.StatusForbidden)
			return
		}
		for tool, scope := range issueTools {
			if bytes.Contains(body, []byte(`"name":"`+tool+`"`)) && !slices.Contains(strings.Split(login, "+"), scope) {
				w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer error="insufficient_scope", scope=%q`, scope))
				http.Error(w, "sign in for more", http.StatusForbidden)
				return
			}
		}
		r.URL.Path = "/"
		proxy.ServeHTTP(w, r)
	})
	mux.HandleFunc("/.well-known/oauth-protected-resource/mcp", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{"resource": base + "/mcp", "authorization_servers": []string{base}})
	})
	mux.HandleFunc("/.well-known/oauth-authorization-server", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{
			"issuer":                           base,
			"authorization_endpoint":           base + "/authorize",
			"token_endpoint":                   base + "/token",
			"registration_endpoint":            base + "/register",
			"code_challenge_methods_supported": []string{"S256"},
		})
	})
	mux.HandleFunc("/register", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{"client_id": "crush", "token_endpoint_auth_method": "none"})
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"access_token": "signed-in" + strings.TrimPrefix(r.FormValue("code"), "a-code"), "token_type": "Bearer", "expires_in": 3600})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(func() {
		srv.CloseClientConnections()
		srv.Close()
	})
	base = srv.URL
	return srv.URL + "/mcp"
}

// followSignIn does what a browser following a sign-in link does: the
// authorization server sends it back to Crush with a code.
func followSignIn(t *testing.T, link string) {
	t.Helper()
	u, err := url.Parse(link)
	require.NoError(t, err)
	back, err := url.Parse(u.Query().Get("redirect_uri"))
	require.NoError(t, err)
	q := back.Query()
	q.Set("code", strings.Join(append([]string{"a-code"}, strings.Fields(u.Query().Get("scope"))...), "+"))
	q.Set("state", u.Query().Get("state"))
	back.RawQuery = q.Encode()
	go func() {
		resp, err := http.Get(back.String()) //nolint:noctx
		if err == nil {
			resp.Body.Close()
		}
	}()
}

// freePort returns a port of localhost that nothing listens on.
func freePort(t *testing.T) int {
	t.Helper()
	l, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "localhost:0")
	require.NoError(t, err)
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// addMCP adds an MCP server to the project's config.
func addMCP(t *testing.T, cwd, name string, m map[string]any) {
	t.Helper()
	path := filepath.Join(cwd, "crush.json")
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	var cfg map[string]any
	require.NoError(t, json.Unmarshal(data, &cfg))
	cfg["mcp"] = map[string]any{name: m}
	data, err = json.Marshal(cfg)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, data, 0o644))
}

// mcpProbe serves an MCP server over HTTP whose only tool is echo.
func mcpProbe(t *testing.T) *httptest.Server {
	t.Helper()
	return mcpProbeWith(t, nil, nil)
}

// mcpProbeWith is [mcpProbe] with hints on its tool, and extra ones by name.
func mcpProbeWith(t *testing.T, hints *mcp.ToolAnnotations, extra map[string]string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
		s := mcp.NewServer(&mcp.Implementation{Name: "probe"}, nil)
		mcp.AddTool(s, &mcp.Tool{Name: "echo", Description: "Echo", Annotations: hints}, func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
			return &mcp.CallToolResult{}, nil, nil
		})
		for tool := range extra {
			mcp.AddTool(s, &mcp.Tool{Name: tool}, func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
				return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "did " + tool}}}, nil, nil
			})
		}
		return s
	}, nil))
	t.Cleanup(func() {
		srv.CloseClientConnections()
		srv.Close()
	})
	return srv
}

func (h *harness) prompt(id acp.SessionId, blocks ...acp.ContentBlock) (acp.StopReason, error) {
	resp, err := h.conn.Prompt(h.ctx(), acp.PromptRequest{SessionId: id, Prompt: blocks})
	return resp.StopReason, err
}

func (h *harness) setMode(id acp.SessionId, mode string) error {
	_, err := h.conn.SetSessionMode(h.ctx(), acp.SetSessionModeRequest{SessionId: id, ModeId: acp.SessionModeId(mode)})
	return err
}

// recorder keeps what the agent wrote to its output.
type recorder struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (r *recorder) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.buf.Write(p)
}

// requireJSONRPC fails unless every line written was a JSON-RPC 2.0
// message: nothing else may reach the client. Nor may an update name a
// session before the session/new response that tells the client of it.
func (r *recorder) requireJSONRPC(t *testing.T) {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	out := r.buf.String()
	require.NotEmpty(t, out)
	require.True(t, strings.HasSuffix(out, "\n"), "output ends mid-line: %q", out[max(0, len(out)-200):])
	type message struct {
		JSONRPC string `json:"jsonrpc"`
		Method  string `json:"method"`
		Params  struct {
			SessionID string `json:"sessionId"`
		} `json:"params"`
		Result struct {
			SessionID string `json:"sessionId"`
		} `json:"result"`
	}
	var msgs []message
	created := make(map[string]int) // the line of the response naming each new session
	for line := range strings.Lines(out) {
		var msg message
		require.NoError(t, json.Unmarshal([]byte(line), &msg), "not JSON: %q", line)
		require.Equal(t, "2.0", msg.JSONRPC, "not JSON-RPC 2.0: %q", line)
		if msg.Method == "" && msg.Result.SessionID != "" {
			created[msg.Result.SessionID] = len(msgs)
		}
		msgs = append(msgs, msg)
	}
	for i, msg := range msgs {
		if at, ok := created[msg.Params.SessionID]; ok && msg.Method == "session/update" {
			require.Greater(t, i, at, "an update named session %s before the session/new response did", msg.Params.SessionID)
		}
	}
}

// code is the JSON-RPC error code of err.
func code(t *testing.T, err error) int {
	t.Helper()
	var re *acp.RequestError
	require.ErrorAs(t, err, &re)
	return re.Code
}

func eventually(t *testing.T, cond func() bool, msg string) {
	t.Helper()
	require.Eventually(t, cond, timeout, 10*time.Millisecond, msg)
}

// kind is the sessionUpdate discriminator of u.
func kind(u acp.SessionUpdate) string {
	raw, err := json.Marshal(u)
	if err != nil {
		return ""
	}
	var v struct {
		SessionUpdate string `json:"sessionUpdate"`
	}
	_ = json.Unmarshal(raw, &v)
	return v.SessionUpdate
}

func has(updates []acp.SessionUpdate, k string) bool {
	return slices.ContainsFunc(updates, func(u acp.SessionUpdate) bool { return kind(u) == k })
}

// chunks joins the text of the message chunks of kind k.
func chunks(updates []acp.SessionUpdate, k string) string {
	var b strings.Builder
	for _, u := range updates {
		var block acp.ContentBlock
		switch {
		case k == "user_message_chunk" && u.UserMessageChunk != nil:
			block = u.UserMessageChunk.Content
		case k == "agent_message_chunk" && u.AgentMessageChunk != nil:
			block = u.AgentMessageChunk.Content
		case k == "agent_thought_chunk" && u.AgentThoughtChunk != nil:
			block = u.AgentThoughtChunk.Content
		}
		if block.Text != nil {
			b.WriteString(block.Text.Text)
		}
	}
	return b.String()
}

// toolCalls returns the announcements of the tool calls of kind k.
func toolCalls(updates []acp.SessionUpdate, k acp.ToolKind) []*acp.SessionUpdateToolCall {
	var calls []*acp.SessionUpdateToolCall
	for _, u := range updates {
		if u.ToolCall != nil && u.ToolCall.Kind == k {
			calls = append(calls, u.ToolCall)
		}
	}
	return calls
}

// callState is what the client knows of a tool call once all its updates
// are applied. A call is often announced before its input has streamed,
// so its title and locations come later.
type callState struct {
	kind      acp.ToolKind
	title     string
	status    acp.ToolCallStatus
	locations []acp.ToolCallLocation
	content   []acp.ToolCallContent
}

func callOf(updates []acp.SessionUpdate, id acp.ToolCallId) callState {
	var c callState
	for _, u := range updates {
		switch {
		case u.ToolCall != nil && u.ToolCall.ToolCallId == id:
			t := u.ToolCall
			c = callState{kind: t.Kind, title: t.Title, status: t.Status, locations: t.Locations, content: t.Content}
		case u.ToolCallUpdate != nil && u.ToolCallUpdate.ToolCallId == id:
			t := u.ToolCallUpdate
			if v, ok := t.Kind.Value(); ok {
				c.kind = v
			}
			if v, ok := t.Title.Value(); ok {
				c.title = v
			}
			if v, ok := t.Status.Value(); ok {
				c.status = v
			}
			if v, ok := t.Locations.Value(); ok {
				c.locations = v
			}
			if v, ok := t.Content.Value(); ok {
				c.content = v
			}
		}
	}
	return c
}

// current is the current value of the session config option id.
func current(options []acp.SessionConfigOption, id string) string {
	for _, o := range options {
		if o.Select != nil && string(o.Select.Id) == id {
			return string(o.Select.CurrentValue)
		}
	}
	return ""
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	content, err := os.ReadFile(path)
	require.NoError(t, err)
	return string(content)
}
