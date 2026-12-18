package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/env"
	"github.com/charmbracelet/crush/internal/history"
	"github.com/charmbracelet/crush/internal/lsp"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/stretchr/testify/require"
)

// TestFakeExecuteCommandLSPServer doubles as a fake LSP server process: when
// spawned as a child process with CRUSH_FAKE_LSP=1, it speaks LSP over stdio.
// Every request it receives is appended as a JSON line to the file named by
// CRUSH_FAKE_LSP_LOG.
func TestFakeExecuteCommandLSPServer(t *testing.T) {
	if os.Getenv("CRUSH_FAKE_LSP") != "1" {
		return
	}
	runFakeExecuteCommandLSPServer(os.Stdin, os.Stdout, os.Getenv("CRUSH_FAKE_LSP_LOG"))
	os.Exit(0)
}

type fakeLSPMessage struct {
	JSONRPC string           `json:"jsonrpc"`
	ID      *json.RawMessage `json:"id,omitempty"`
	Method  string           `json:"method,omitempty"`
	Params  json.RawMessage  `json:"params,omitempty"`
}

type fakeLSPServer struct {
	w        io.Writer
	logPath  string
	editPath string
	nextID   int
}

func runFakeExecuteCommandLSPServer(r io.Reader, w io.Writer, logPath string) {
	srv := &fakeLSPServer{w: w, logPath: logPath}
	for {
		msg, err := readFakeLSPMessage(r)
		if err != nil {
			return
		}
		srv.logRequest(msg)

		switch msg.Method {
		case "initialize":
			srv.respond(msg.ID, map[string]any{
				"capabilities": map[string]any{
					"executeCommandProvider": map[string]any{
						"commands": []string{"test.echo", "test.null", "test.edit", "test.hang"},
					},
				},
			})
		case "workspace/executeCommand":
			srv.executeCommand(r, msg)
		case "workspace/didChangeWatchedFiles":
			// The client refreshes after a command changed files; answer
			// with a diagnostic for the edited file.
			if srv.editPath != "" {
				srv.notify("textDocument/publishDiagnostics", map[string]any{
					"uri": "file://" + srv.editPath,
					"diagnostics": []map[string]any{
						{
							"range": map[string]any{
								"start": map[string]any{"line": 0, "character": 0},
								"end":   map[string]any{"line": 0, "character": 1},
							},
							"severity": 2,
							"message":  "fake warning",
							"source":   "fake-lsp",
						},
					},
				})
			}
		case "shutdown":
			srv.respond(msg.ID, nil)
		case "exit":
			return
		default:
			if msg.ID != nil {
				srv.respondError(msg.ID, -32601, "method not found: "+msg.Method)
			}
		}
	}
}

func (s *fakeLSPServer) executeCommand(r io.Reader, msg *fakeLSPMessage) {
	var params struct {
		Command   string            `json:"command"`
		Arguments []json.RawMessage `json:"arguments"`
	}
	_ = json.Unmarshal(msg.Params, &params)

	switch params.Command {
	case "test.echo":
		result, _ := json.Marshal(params.Arguments)
		s.respond(msg.ID, json.RawMessage(result))
	case "test.null":
		s.respond(msg.ID, nil)
	case "test.edit":
		var path string
		_ = json.Unmarshal(params.Arguments[0], &path)
		s.editPath = path

		// Apply the edit through the client's workspace/applyEdit handler
		// and wait for its response before answering the command.
		// Use a string ID: numeric ID 0 equals jsonrpc2's zero value and
		// would be misread as a notification by the client.
		reqID := json.RawMessage(strconv.Quote(fmt.Sprintf("srv-%d", s.nextID)))
		s.nextID++
		s.sendRequest(reqID, "workspace/applyEdit", map[string]any{
			"edit": map[string]any{
				"changes": map[string]any{
					"file://" + path: []map[string]any{
						{
							"range": map[string]any{
								"start": map[string]any{"line": 0, "character": 0},
								"end":   map[string]any{"line": 0, "character": 0},
							},
							"newText": "// server edit\n",
						},
					},
				},
			},
		})
		s.waitForResponse(r, reqID)
		s.respond(msg.ID, nil)
	case "test.hang":
		// Never respond; the client must time out on its own.
	default:
		s.respondError(msg.ID, -32602, "unknown command: "+params.Command)
	}
}

func (s *fakeLSPServer) waitForResponse(r io.Reader, id json.RawMessage) {
	for {
		msg, err := readFakeLSPMessage(r)
		if err != nil {
			return
		}
		if msg.ID != nil && string(*msg.ID) == string(id) && msg.Method == "" {
			return
		}
	}
}

func (s *fakeLSPServer) logRequest(msg *fakeLSPMessage) {
	if s.logPath == "" || msg.Method == "" {
		return
	}
	f, err := os.OpenFile(s.logPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	line, _ := json.Marshal(map[string]any{"method": msg.Method, "params": msg.Params})
	_, _ = f.Write(append(line, '\n'))
	_ = f.Close()
}

func (s *fakeLSPServer) respond(id *json.RawMessage, result any) {
	if id == nil {
		return
	}
	raw := json.RawMessage("null")
	if result != nil {
		if r, ok := result.(json.RawMessage); ok {
			raw = r
		} else {
			raw, _ = json.Marshal(result)
		}
	}
	resp, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "result": raw})
	writeFakeLSPMessage(s.w, resp)
}

func (s *fakeLSPServer) respondError(id *json.RawMessage, code int, message string) {
	if id == nil {
		return
	}
	resp, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"error":   map[string]any{"code": code, "message": message},
	})
	writeFakeLSPMessage(s.w, resp)
}

func (s *fakeLSPServer) sendRequest(id json.RawMessage, method string, params any) {
	req, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
		"params":  params,
	})
	writeFakeLSPMessage(s.w, req)
}

func (s *fakeLSPServer) notify(method string, params any) {
	req, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"method":  method,
		"params":  params,
	})
	writeFakeLSPMessage(s.w, req)
}

func readFakeLSPMessage(r io.Reader) (*fakeLSPMessage, error) {
	contentLength := -1
	for {
		var header string
		for {
			var b [1]byte
			if _, err := r.Read(b[:]); err != nil {
				return nil, err
			}
			if b[0] == '\n' {
				break
			}
			header += string(b[0])
		}
		header = strings.TrimSpace(header)
		if header == "" {
			if contentLength >= 0 {
				break
			}
			continue
		}
		if rest, ok := strings.CutPrefix(header, "Content-Length:"); ok {
			if n, err := strconv.Atoi(strings.TrimSpace(rest)); err == nil {
				contentLength = n
			}
		}
	}
	if contentLength < 0 {
		return nil, io.ErrUnexpectedEOF
	}
	body := make([]byte, contentLength)
	if _, err := io.ReadFull(r, body); err != nil {
		return nil, err
	}
	var msg fakeLSPMessage
	if err := json.Unmarshal(body, &msg); err != nil {
		return nil, err
	}
	return &msg, nil
}

func writeFakeLSPMessage(w io.Writer, body []byte) {
	_, _ = io.WriteString(w, "Content-Length: "+strconv.Itoa(len(body))+"\r\n\r\n")
	_, _ = w.Write(body)
}

// gatePermissionService grants or denies while remembering requests.
type gatePermissionService struct {
	mockPermissionService
	grant    bool
	requests []permission.CreatePermissionRequest
}

func (m *gatePermissionService) Request(_ context.Context, req permission.CreatePermissionRequest) (bool, error) {
	m.requests = append(m.requests, req)
	return m.grant, nil
}

// recordingHistoryService remembers CreateVersion calls.
type recordingHistoryService struct {
	mockHistoryService
	mu       sync.Mutex
	versions []string
}

func (m *recordingHistoryService) CreateVersion(_ context.Context, _ string, path, content string) (history.File, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.versions = append(m.versions, path)
	return history.File{Path: path, Content: content}, nil
}

// recordingFileTracker remembers RecordRead calls.
type recordingFileTracker struct {
	mockFileTrackerService
	mu    sync.Mutex
	reads []string
}

func (m *recordingFileTracker) RecordRead(_ context.Context, _, path string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.reads = append(m.reads, path)
}

// setupExecuteCommandTest spins up the fake LSP server as a child process
// and returns a ready manager with the client registered.
func setupExecuteCommandTest(t *testing.T) (*lsp.Manager, string, string) {
	t.Helper()

	dir := t.TempDir()
	logPath := filepath.Join(dir, "requests.jsonl")

	resolver := config.NewShellVariableResolver(env.NewFromMap(map[string]string{}))
	client, err := lsp.New("fake", config.LSPConfig{
		Command:   os.Args[0],
		Args:      []string{"-test.run=^TestFakeExecuteCommandLSPServer$"},
		Env:       map[string]string{"CRUSH_FAKE_LSP": "1", "CRUSH_FAKE_LSP_LOG": logPath},
		FileTypes: []string{"fake"},
	}, resolver, dir, false)
	require.NoError(t, err)
	t.Cleanup(client.Kill)

	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	_, err = client.Initialize(ctx, dir)
	require.NoError(t, err)
	require.NoError(t, client.WaitForServerReady(ctx))

	mgr := lsp.NewManager(config.NewTestStore(&config.Config{}))
	mgr.Clients().Set("fake", client)
	return mgr, dir, logPath
}

func runExecuteCommandTool(t *testing.T, tool fantasy.AgentTool, params ExecuteCommandParams) fantasy.ToolResponse {
	t.Helper()
	input, err := json.Marshal(params)
	require.NoError(t, err)
	ctx := context.WithValue(t.Context(), SessionIDContextKey, "test-session")
	resp, err := tool.Run(ctx, fantasy.ToolCall{
		ID:    "test-call",
		Name:  ExecuteCommandToolName,
		Input: string(input),
	})
	require.NoError(t, err)
	return resp
}

func TestExecuteCommandToolEchoesArguments(t *testing.T) {
	t.Parallel()

	mgr, dir, logPath := setupExecuteCommandTest(t)
	perms := &gatePermissionService{grant: true}
	tool := NewExecuteCommandTool(mgr, perms, &mockHistoryService{}, mockFileTrackerService{})

	resp := runExecuteCommandTool(t, tool, ExecuteCommandParams{
		Command:   "test.echo",
		Arguments: `["foo", 3]`,
		Path:      dir,
	})
	require.False(t, resp.IsError, resp.Content)
	require.Contains(t, resp.Content, "Executed command 'test.echo' with 2 argument(s)")
	require.Contains(t, resp.Content, `Result: ["foo",3]`)

	// Exactly one permission prompt, naming the command.
	require.Len(t, perms.requests, 1)
	require.Contains(t, perms.requests[0].Description, "test.echo")
	require.Equal(t, ExecuteCommandToolName, perms.requests[0].ToolName)

	// The server recorded the exact request, arguments intact.
	recorded, err := os.ReadFile(logPath)
	require.NoError(t, err)
	require.Contains(t, string(recorded), `"command":"test.echo"`)
	require.Contains(t, string(recorded), `"foo"`)

	// The result is attached as structured metadata.
	var meta ExecuteCommandResponseMetadata
	require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &meta))
	require.Equal(t, "test.echo", meta.Command)
	require.Equal(t, `["foo",3]`, meta.Result)
}

func TestExecuteCommandToolNullResult(t *testing.T) {
	t.Parallel()

	mgr, dir, _ := setupExecuteCommandTest(t)
	tool := NewExecuteCommandTool(mgr, &gatePermissionService{grant: true}, &mockHistoryService{}, mockFileTrackerService{})

	resp := runExecuteCommandTool(t, tool, ExecuteCommandParams{Command: "test.null", Path: dir})
	require.False(t, resp.IsError, resp.Content)
	require.Contains(t, resp.Content, "Result: null")
}

func TestExecuteCommandToolServerError(t *testing.T) {
	t.Parallel()

	mgr, dir, _ := setupExecuteCommandTest(t)
	tool := NewExecuteCommandTool(mgr, &gatePermissionService{grant: true}, &mockHistoryService{}, mockFileTrackerService{})

	resp := runExecuteCommandTool(t, tool, ExecuteCommandParams{Command: "test.fail", Path: dir})
	require.True(t, resp.IsError)
	require.Contains(t, resp.Content, "-32602")
	require.Contains(t, resp.Content, "unknown command: test.fail")
}

func TestExecuteCommandToolMalformedArguments(t *testing.T) {
	t.Parallel()

	mgr, dir, logPath := setupExecuteCommandTest(t)
	perms := &gatePermissionService{grant: true}
	tool := NewExecuteCommandTool(mgr, perms, &mockHistoryService{}, mockFileTrackerService{})

	resp := runExecuteCommandTool(t, tool, ExecuteCommandParams{
		Command:   "test.echo",
		Arguments: `{not json`,
		Path:      dir,
	})
	require.True(t, resp.IsError)
	require.Contains(t, resp.Content, "invalid arguments")

	// Rejected before the permission prompt and before anything was sent.
	require.Empty(t, perms.requests)
	recorded, err := os.ReadFile(logPath)
	require.NoError(t, err)
	require.NotContains(t, string(recorded), "workspace/executeCommand")
}

func TestExecuteCommandToolPermissionDenied(t *testing.T) {
	t.Parallel()

	mgr, dir, logPath := setupExecuteCommandTest(t)
	perms := &gatePermissionService{grant: false}
	tool := NewExecuteCommandTool(mgr, perms, &mockHistoryService{}, mockFileTrackerService{})

	resp := runExecuteCommandTool(t, tool, ExecuteCommandParams{Command: "test.echo", Path: dir})
	require.True(t, resp.IsError)
	require.True(t, resp.StopTurn)
	require.Contains(t, resp.Content, "User denied permission")
	require.Len(t, perms.requests, 1)

	recorded, err := os.ReadFile(logPath)
	require.NoError(t, err)
	require.NotContains(t, string(recorded), "workspace/executeCommand")
}

func TestExecuteCommandToolReportsChangedFiles(t *testing.T) {
	t.Parallel()

	mgr, dir, _ := setupExecuteCommandTest(t)
	hist := &recordingHistoryService{}
	ft := &recordingFileTracker{}
	tool := NewExecuteCommandTool(mgr, &gatePermissionService{grant: true}, hist, ft)

	target := filepath.Join(dir, "note.fake")
	require.NoError(t, os.WriteFile(target, []byte("original\n"), 0o644))

	resp := runExecuteCommandTool(t, tool, ExecuteCommandParams{
		Command:   "test.edit",
		Arguments: fmt.Sprintf("[%q]", target),
		Path:      dir,
	})
	require.False(t, resp.IsError, resp.Content)

	// The server's workspace edit was applied to disk.
	content, err := os.ReadFile(target)
	require.NoError(t, err)
	require.Equal(t, "// server edit\noriginal\n", string(content))

	// The changed file is listed, tracked, and versioned.
	require.Contains(t, resp.Content, target)
	require.Contains(t, hist.versions, target)
	require.Contains(t, ft.reads, target)

	var meta ExecuteCommandResponseMetadata
	require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &meta))
	require.Contains(t, meta.ChangedFiles, target)

	// Diagnostics published after the edit are appended.
	require.Contains(t, resp.Content, "fake warning")
}

func TestExecuteCommandToolTimesOut(t *testing.T) {
	if testing.Short() {
		t.Skip("timeout test takes 10 seconds")
	}
	t.Parallel()

	mgr, dir, _ := setupExecuteCommandTest(t)
	tool := NewExecuteCommandTool(mgr, &gatePermissionService{grant: true}, &mockHistoryService{}, mockFileTrackerService{})

	start := time.Now()
	resp := runExecuteCommandTool(t, tool, ExecuteCommandParams{Command: "test.hang", Path: dir})
	require.True(t, resp.IsError)
	require.Less(t, time.Since(start), 20*time.Second)
}
