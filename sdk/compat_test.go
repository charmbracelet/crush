package sdk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// The fixtures in testdata are shared with the Crush server's tests in
// internal/server/sdk_wire_test.go. testdata/wire holds what the server
// sends, written by those tests; testdata/requests holds what this SDK
// sends, written by these tests with -update and decoded by the server's.
var update = flag.Bool("update", false, "update testdata/requests")

// fixture returns the compacted JSON of testdata/wire/name.json.
func fixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "wire", name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := json.Compact(&buf, data); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// fixtureServer answers like a Crush server, from the wire fixtures, and
// records the request bodies it receives by route.
type fixtureServer struct {
	t *testing.T
	// emit, once closed, sends the event fixtures on the event stream.
	emit chan struct{}

	mu       sync.Mutex
	requests map[string][]byte
}

func (f *fixtureServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	route := r.Method + " " + r.URL.Path
	f.mu.Lock()
	f.requests[route] = body
	f.mu.Unlock()

	reply := func(name string) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(fixture(f.t, name))
	}
	switch route {
	case "GET /v1/health", "DELETE /v1/workspaces/ws-1":
	case "GET /v1/version":
		reply("response_version")
	case "POST /v1/workspaces", "GET /v1/workspaces/ws-1":
		reply("response_workspace")
	case "GET /v1/workspaces":
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, "[%s]", fixture(f.t, "response_workspace"))
	case "POST /v1/workspaces/ws-1/sessions", "GET /v1/workspaces/ws-1/sessions/session-1":
		reply("response_session")
	case "GET /v1/workspaces/ws-1/sessions/session-1/messages":
		reply("response_messages")
	case "GET /v1/workspaces/ws-1/agent":
		reply("response_agent")
	case "POST /v1/workspaces/ws-1/agent":
		w.WriteHeader(http.StatusAccepted)
	case "GET /v1/workspaces/ws-1/sessions/missing":
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write(fixture(f.t, "response_error"))
	case "GET /v1/workspaces/ws-1/events":
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		select {
		case <-f.emit:
		case <-r.Context().Done():
			return
		}
		for _, name := range []string{
			"event_session", "event_message", "event_permission_request",
			"event_question_request", "event_tool_progress", "event_agent_error",
			"event_run_complete", "event_permission_notification",
			"event_question_notification", "event_client_session", "event_host_theme",
		} {
			fmt.Fprintf(w, "data: %s\n\n", fixture(f.t, name))
		}
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	default:
		if r.Method == http.MethodGet {
			http.NotFound(w, r)
		}
	}
}

func (f *fixtureServer) request(route string) []byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.requests[route]
}

// TestServerResponses decodes the server's responses and events, as the
// server's own tests write them, through the SDK.
func TestServerResponses(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	f := &fixtureServer{t: t, emit: make(chan struct{}), requests: map[string][]byte{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	c, err := Connect(ctx, "http://"+srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })

	if v, err := c.Version(ctx); err != nil || v != (VersionInfo{Version: "v1.0.0", Commit: "abc", GoVersion: "go1.27", Platform: "linux/amd64"}) {
		t.Errorf("Version = %+v, %v", v, err)
	}

	ws, err := c.OpenWorkspace(ctx, "project", WorkspaceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if ws.ID() != "ws-1" || ws.Path() != "/project" {
		t.Errorf("workspace %q at %q", ws.ID(), ws.Path())
	}

	sess, err := ws.Session(ctx, "session-1")
	want := Session{
		ID: "session-1", Title: "Title", MessageCount: 2, PromptTokens: 10, CompletionTokens: 20,
		Cost: 0.5, CreatedAt: 1700000000, UpdatedAt: 1700000001, IsBusy: true,
	}
	if err != nil || sess != want {
		t.Errorf("Session = %+v, %v; want %+v", sess, err, want)
	}
	if _, err := ws.Session(ctx, "missing"); !errors.Is(err, ErrNotFound) || !strings.Contains(err.Error(), "workspace not found") {
		t.Errorf("missing Session error = %v", err)
	}

	msgs, err := ws.Messages(ctx, "session-1")
	if err != nil || len(msgs) != 1 {
		t.Fatalf("Messages = %+v, %v", msgs, err)
	}
	checkMessage(t, msgs[0])

	info, err := ws.Agent(ctx)
	if err != nil || info != (AgentInfo{Ready: true, Busy: true, Model: "model-1", Provider: "provider-1", MainAgent: "coder"}) {
		t.Errorf("Agent = %+v, %v", info, err)
	}

	events, err := ws.Events(ctx)
	if err != nil {
		t.Fatal(err)
	}
	close(f.emit)
	const total = 11
	var got []Event
	for len(got) < total {
		select {
		case ev, ok := <-events:
			if !ok {
				t.Fatalf("event stream closed after %d events", len(got))
			}
			got = append(got, ev)
		case <-ctx.Done():
			t.Fatalf("got %d of %d events", len(got), total)
		}
	}

	if e, ok := got[0].(SessionEvent); !ok || e.Kind != Created || e.Session.ID != "session-1" || e.Session.Title != "Title" {
		t.Errorf("session event = %#v", got[0])
	}
	if e, ok := got[1].(MessageEvent); !ok || e.Kind != Updated {
		t.Errorf("message event = %#v", got[1])
	} else {
		checkMessage(t, e.Message)
	}
	perm, ok := got[2].(PermissionEvent)
	if !ok || perm.Request.ID != "perm-1" || perm.Request.ToolName != "bash" || perm.Request.SessionID != "session-1" ||
		perm.Request.Action != "execute" || !bytes.Contains(perm.Request.Params, []byte(`"command":"ls"`)) {
		t.Errorf("permission event = %#v", got[2])
	}
	q, ok := got[3].(QuestionEvent)
	if !ok || q.Request.ID != "batch-1" || len(q.Request.Questions) != 2 ||
		q.Request.ConfirmTitle != "Ready?" || q.Request.ConfirmDescription != "Check your answers." ||
		q.Request.Questions[0].Type != "yes_no" || q.Request.Questions[0].Text != "Continue?" ||
		!slices.Equal(q.Request.Questions[1].Choices, []Choice{{ID: "c-1", Label: "Red"}, {ID: "c-2", Label: "Blue", Description: "Calm."}}) {
		t.Errorf("question event = %#v", got[3])
	}
	if e := got[4]; e != (ToolProgressEvent{SessionID: "session-1", ToolCallID: "call-1", Output: "partial"}) {
		t.Errorf("tool progress event = %#v", e)
	}
	if e := got[5]; e != (AgentErrorEvent{SessionID: "session-1", RunID: "run-1", Message: "Provider failed."}) {
		t.Errorf("agent error event = %#v", e)
	}
	if e := got[6]; e != (RunCompleteEvent{SessionID: "session-1", RunID: "run-1", MessageID: "msg-1", Text: "Hello."}) {
		t.Errorf("run complete event = %#v", e)
	}
	if e := got[7]; e != (PermissionResolvedEvent{SessionID: "session-1", ToolCallID: "call-1", Granted: true}) {
		t.Errorf("permission resolved event = %#v", e)
	}
	if e := got[8]; e != (QuestionResolvedEvent{RequestID: "batch-1", SessionID: "session-1"}) {
		t.Errorf("question resolved event = %#v", e)
	}
	if e := got[9]; e != (ClientSessionEvent{ClientID: "client-1", SessionID: "session-1"}) {
		t.Errorf("client session event = %#v", e)
	}
	theme, ok := got[10].(HostThemeEvent)
	if !ok || theme.Theme == nil || theme.Theme.Name != "Joy" || theme.Theme.Base != "charmtone-panther" ||
		theme.Theme.Palette["primary"] != "#ff00ff" || theme.Theme.Syntax["keyword"] != "#00ff00" {
		t.Errorf("host theme event = %#v", got[10])
	}

	list, err := c.Workspaces(ctx)
	if err != nil || len(list) != 1 || list[0] != (WorkspaceInfo{ID: "ws-1", Path: "/project", PermissionMode: PermissionModeYolo}) {
		t.Errorf("Workspaces = %+v, %v", list, err)
	}
	attached, err := c.AttachWorkspace(ctx, "ws-1")
	if err != nil || attached.Path() != "/project" {
		t.Fatalf("AttachWorkspace = %v, %v", attached, err)
	}
	if info, err := attached.Info(ctx); err != nil || info.PermissionMode != PermissionModeYolo {
		t.Errorf("Info = %+v, %v", info, err)
	}
}

func checkMessage(t *testing.T, m Message) {
	t.Helper()
	if m.ID != "msg-1" || m.SessionID != "session-1" || m.Role != RoleAssistant ||
		m.Model != "model-1" || m.Provider != "provider-1" || m.CreatedAt != 1700000000 {
		t.Errorf("message = %+v", m)
	}
	if m.Text() != "Hello." {
		t.Errorf("Text() = %q", m.Text())
	}
	if f, ok := m.Finished(); !ok || f.Reason != FinishReasonEndTurn {
		t.Errorf("Finished() = %+v, %v", f, ok)
	}
	want := []Part{
		ReasoningPart{Thinking: "Thinking."},
		TextPart{Text: "Hello."},
		TextPart{Text: "Hidden.", Hidden: true},
		ToolCallPart{ID: "call-1", Name: "bash", Input: `{"command":"ls"}`, Finished: true},
		ToolResultPart{ToolCallID: "call-1", Name: "bash", Content: "main.go", Metadata: `{"exit_code":0}`},
		nil, // The binary part is not modeled.
		FinishPart{Reason: FinishReasonEndTurn},
	}
	if len(m.Parts) != len(want) {
		t.Fatalf("got %d parts, want %d: %#v", len(m.Parts), len(want), m.Parts)
	}
	for i, p := range want {
		if p == nil {
			if u, ok := m.Parts[i].(UnknownPart); !ok || u.Type != "binary" {
				t.Errorf("part %d = %#v, want an unknown binary part", i, m.Parts[i])
			}
			continue
		}
		if m.Parts[i] != p {
			t.Errorf("part %d = %#v, want %#v", i, m.Parts[i], p)
		}
	}
}

// TestRequests pins the request bodies the SDK sends. The server's tests
// decode the same files into its own types.
func TestRequests(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	f := &fixtureServer{t: t, requests: map[string][]byte{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	c, err := Connect(ctx, "http://"+srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })

	project, err := filepath.Abs("project")
	if err != nil {
		t.Fatal(err)
	}
	ws, err := c.OpenWorkspace(ctx, project, WorkspaceOptions{
		PermissionMode: PermissionModeYolo,
		DataDir:        "/data",
		Env:            []string{"KEY=value"},
		Debug:          true,
	})
	if err != nil {
		t.Fatal(err)
	}

	ev, err := decodeEvent(fixture(t, "event_permission_request"))
	if err != nil {
		t.Fatal(err)
	}
	perm := ev.(PermissionEvent).Request
	yes := true
	runID := ""
	steps := []struct {
		name  string
		route string
		call  func() error
	}{
		{"open_workspace", "POST /v1/workspaces", func() error { return nil }},
		{"new_session", "POST /v1/workspaces/ws-1/sessions", func() error {
			_, err := ws.NewSession(ctx, "Title")
			return err
		}},
		{"send", "POST /v1/workspaces/ws-1/agent", func() error {
			var err error
			runID, err = ws.Send(ctx, "session-1", "Hello", Attachment{FileName: "image.png", MimeType: "image/png", Content: []byte("png")})
			return err
		}},
		{"answer_permission", "POST /v1/workspaces/ws-1/permissions/grant", func() error {
			return ws.AnswerPermission(ctx, perm, AllowForSession)
		}},
		{"answer_question", "POST /v1/workspaces/ws-1/questions/answer", func() error {
			return ws.AnswerQuestion(ctx, "batch-1", []QuestionAnswer{
				{QuestionID: "q-1", Yes: &yes},
				{QuestionID: "q-2", SelectedIDs: []string{"c-2"}, Notes: map[string]string{"c-2": "Calmer."}},
			})
		}},
		{"cancel_question", "POST /v1/workspaces/ws-1/questions/cancel", func() error {
			return ws.CancelQuestion(ctx, "batch-1")
		}},
		{"view_session", "POST /v1/workspaces/ws-1/current-session", func() error {
			return ws.ViewSession(ctx, "session-1")
		}},
		{"set_host_context", "POST /v1/workspaces/ws-1/host-context", func() error {
			return ws.SetHostContext(ctx, HostContext{OpenFiles: []string{"a.go", "b.go"}, ActiveFile: "a.go", Line: 3})
		}},
		{"add_note", "POST /v1/workspaces/ws-1/agent/sessions/session-1/notes", func() error {
			return ws.AddNote(ctx, "session-1", "The user turned down the edit.")
		}},
		{"set_theme", "POST /v1/workspaces/ws-1/theme", func() error {
			return ws.SetTheme(ctx, &HostTheme{Name: "Joy", Source: "joy", Palette: map[string]string{"primary": "#ff00ff"}})
		}},
		{"set_permission_mode", "POST /v1/workspaces/ws-1/permissions/mode", func() error {
			return ws.SetPermissionMode(ctx, PermissionModeSysadmin)
		}},
	}
	for _, s := range steps {
		if err := s.call(); err != nil {
			t.Fatalf("%s: %v", s.name, err)
		}
		body := f.request(s.route)
		if body == nil {
			t.Fatalf("%s sent nothing to %s", s.name, s.route)
		}
		// Make the body stable: IDs are random and paths differ by OS.
		quotedProject, _ := json.Marshal(project)
		body = bytes.ReplaceAll(body, quotedProject, []byte(`"/project"`))
		body = bytes.ReplaceAll(body, []byte(c.id), []byte("00000000-0000-4000-8000-000000000001"))
		if runID != "" {
			body = bytes.ReplaceAll(body, []byte(runID), []byte("00000000-0000-4000-8000-000000000002"))
		}
		requireRequest(t, s.name, body)
	}
}

func requireRequest(t *testing.T, name string, body []byte) {
	t.Helper()
	var buf bytes.Buffer
	if err := json.Indent(&buf, body, "", "  "); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	buf.WriteByte('\n')
	path := filepath.Join("testdata", "requests", name+".json")
	if *update {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v; run go test -run TestRequests -update", err)
	}
	if got := buf.String(); strings.ReplaceAll(string(want), "\r\n", "\n") != got {
		t.Errorf("request %s changed; if intended, run go test -run TestRequests -update and check that the server's tests still pass\ngot:\n%s\nwant:\n%s", name, got, want)
	}
}
