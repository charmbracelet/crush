package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fakeServer is a minimal Crush server. Routes it does not register get
// the router's plain 404, like a server predating them.
type fakeServer struct {
	t      *testing.T
	mux    *http.ServeMux
	events chan string   // Raw SSE data lines for the open stream.
	drop   chan struct{} // Ends the open stream.
	conns  atomic.Int32  // Event streams opened so far.
	frees  atomic.Int32  // Workspace holds released so far.

	mu      sync.Mutex
	prompts []map[string]any
	agent   http.HandlerFunc // Overrides the agent info route if set.
}

func newFakeServer(t *testing.T) *fakeServer {
	t.Helper()
	f := &fakeServer{t: t, mux: http.NewServeMux(), events: make(chan string, 16), drop: make(chan struct{})}
	f.mux.HandleFunc("GET /v1/health", func(http.ResponseWriter, *http.Request) {})
	f.mux.HandleFunc("POST /v1/workspaces", func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		writeJSON(w, map[string]any{"id": "ws1", "path": req["path"]})
	})
	f.mux.HandleFunc("DELETE /v1/workspaces/ws1", func(http.ResponseWriter, *http.Request) { f.frees.Add(1) })
	f.mux.HandleFunc("GET /v1/workspaces/ws1", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{"id": "ws1", "path": "/project", "permission_mode": "yolo"})
	})
	f.mux.HandleFunc("GET /v1/workspaces/ws1/events", func(w http.ResponseWriter, r *http.Request) {
		f.conns.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		for {
			select {
			case <-r.Context().Done():
				return
			case <-f.drop:
				return
			case data := <-f.events:
				fmt.Fprintf(w, "data: %s\n\n", data)
				w.(http.Flusher).Flush()
			}
		}
	})
	f.mux.HandleFunc("GET /v1/workspaces/ws1/agent", func(w http.ResponseWriter, r *http.Request) {
		if f.agent != nil {
			f.agent(w, r)
			return
		}
		writeJSON(w, map[string]any{"is_ready": true, "model_cfg": map[string]any{"model": "m", "provider": "p"}})
	})
	f.mux.HandleFunc("POST /v1/workspaces/ws1/agent", func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		f.mu.Lock()
		f.prompts = append(f.prompts, req)
		f.mu.Unlock()
		w.WriteHeader(http.StatusAccepted)
	})
	return f
}

func (f *fakeServer) start() *Client {
	f.t.Helper()
	srv := httptest.NewServer(f.mux)
	f.t.Cleanup(srv.Close)
	c, err := Connect(context.Background(), "http://"+srv.Listener.Addr().String())
	if err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(func() { _ = c.Close() })
	return c
}

// lastPrompt waits for a prompt to arrive and returns it.
func (f *fakeServer) lastPrompt() map[string]any {
	f.t.Helper()
	for range 200 {
		f.mu.Lock()
		n := len(f.prompts)
		f.mu.Unlock()
		if n > 0 {
			f.mu.Lock()
			defer f.mu.Unlock()
			return f.prompts[n-1]
		}
		time.Sleep(10 * time.Millisecond)
	}
	f.t.Fatal("no prompt arrived")
	return nil
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func event(typ string, payload any) string {
	inner, _ := json.Marshal(map[string]any{"type": "created", "payload": payload})
	b, _ := json.Marshal(map[string]any{"type": typ, "payload": json.RawMessage(inner)})
	return string(b)
}

func TestPrompt(t *testing.T) {
	t.Parallel()
	f := newFakeServer(t)
	c := f.start()
	ws, err := c.OpenWorkspace(context.Background(), t.TempDir(), WorkspaceOptions{})
	if err != nil {
		t.Fatal(err)
	}

	type result struct {
		text string
		err  error
	}
	done := make(chan result, 1)
	go func() {
		text, err := ws.Prompt(context.Background(), "s1", "hello")
		done <- result{text, err}
	}()

	req := f.lastPrompt()
	if req["prompt"] != "hello" || req["session_id"] != "s1" {
		t.Fatalf("server got prompt %v", req)
	}
	runID, _ := req["run_id"].(string)
	// Another run of the same session finishing first must not end ours.
	f.events <- event("run_complete", map[string]any{"session_id": "s1", "run_id": newID(), "text": "other"})
	f.events <- event("run_complete", map[string]any{"session_id": "s1", "run_id": runID, "text": "hi there"})

	select {
	case r := <-done:
		if r.err != nil || r.text != "hi there" {
			t.Fatalf("Prompt = %q, %v; want %q", r.text, r.err, "hi there")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Prompt did not return")
	}
}

// A server that does not echo run IDs is matched by session.
func TestPromptWithoutRunIDs(t *testing.T) {
	t.Parallel()
	f := newFakeServer(t)
	c := f.start()
	ws, err := c.OpenWorkspace(context.Background(), t.TempDir(), WorkspaceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := ws.Prompt(context.Background(), "s1", "hello")
		done <- err
	}()
	f.lastPrompt()
	f.events <- event("run_complete", map[string]any{"session_id": "s2", "cancelled": true})
	f.events <- event("run_complete", map[string]any{"session_id": "s1", "cancelled": true})
	select {
	case err := <-done:
		if !errors.Is(err, ErrRunCancelled) {
			t.Fatalf("Prompt error = %v, want ErrRunCancelled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Prompt did not return")
	}
}

// Optional features a server lacks are skipped instead of failing.
func TestUnsupportedFeaturesAreSkipped(t *testing.T) {
	t.Parallel()
	f := newFakeServer(t)
	c := f.start()
	ctx := context.Background()
	ws, err := c.OpenWorkspace(ctx, t.TempDir(), WorkspaceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := ws.ViewSession(ctx, "s1"); err != nil {
		t.Errorf("ViewSession on an old server: %v", err)
	}
	if err := ws.SetHostContext(ctx, HostContext{ActiveFile: "main.go"}); err != nil {
		t.Errorf("SetHostContext on an old server: %v", err)
	}
	if err := ws.AutoApprove(ctx, "s1"); err != nil {
		t.Errorf("AutoApprove on an old server: %v", err)
	}
	// Close retires the client, which the server does not support either.
	if err := c.Close(); err != nil {
		t.Errorf("Close on an old server: %v", err)
	}
}

func TestMissingResourceIsNotUnsupported(t *testing.T) {
	t.Parallel()
	f := newFakeServer(t)
	f.mux.HandleFunc("GET /v1/workspaces/ws1/sessions/{sid}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"message":"session not found"}`))
	})
	c := f.start()
	ws, err := c.OpenWorkspace(context.Background(), t.TempDir(), WorkspaceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	_, err = ws.Session(context.Background(), "nope")
	if !errors.Is(err, ErrNotFound) || errors.Is(err, ErrUnsupported) {
		t.Fatalf("Session error = %v, want ErrNotFound only", err)
	}
	_, err = ws.Messages(context.Background(), "nope")
	if !errors.Is(err, ErrUnsupported) || errors.Is(err, ErrNotFound) {
		t.Fatalf("Messages error = %v, want ErrUnsupported only", err)
	}
}

func TestEventsFanOutAndClose(t *testing.T) {
	t.Parallel()
	f := newFakeServer(t)
	c := f.start()
	ws, err := c.OpenWorkspace(context.Background(), t.TempDir(), WorkspaceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	a, err := ws.Events(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	b, err := ws.Events(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	f.events <- event("tool_progress", map[string]any{"session_id": "s1", "output": "x"})
	for _, ch := range []<-chan Event{a, b} {
		select {
		case ev := <-ch:
			if p, ok := ev.(ToolProgressEvent); !ok || p.Output != "x" {
				t.Fatalf("got %#v", ev)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("no event")
		}
	}
	if err := ws.Close(); err != nil {
		t.Fatal(err)
	}
	for _, ch := range []<-chan Event{a, b} {
		select {
		case _, ok := <-ch:
			if ok {
				t.Fatal("event channel still open after Close")
			}
		case <-time.After(5 * time.Second):
			t.Fatal("event channel not closed")
		}
	}
	if _, err := ws.Events(context.Background()); !errors.Is(err, ErrClosed) {
		t.Fatalf("Events after Close = %v, want ErrClosed", err)
	}
}

func TestSendStartsAgent(t *testing.T) {
	t.Parallel()
	f := newFakeServer(t)
	var mu sync.Mutex
	ready := false
	var initBody map[string]any
	f.agent = func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		writeJSON(w, map[string]any{"is_ready": ready})
	}
	f.mux.HandleFunc("POST /v1/workspaces/ws1/agent/init", func(_ http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		_ = json.NewDecoder(r.Body).Decode(&initBody)
		ready = true
	})
	c := f.start()
	ws, err := c.OpenWorkspace(context.Background(), t.TempDir(), WorkspaceOptions{Interactive: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ws.Send(context.Background(), "s1", "hello"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if initBody["interactive"] != true {
		t.Fatalf("agent init body = %v, want interactive", initBody)
	}
}

func TestSendAgentInitFails(t *testing.T) {
	t.Parallel()
	f := newFakeServer(t)
	f.agent = func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{"is_ready": false})
	}
	f.mux.HandleFunc("POST /v1/workspaces/ws1/agent/init", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"message":"no model configured"}`))
	})
	c := f.start()
	ws, err := c.OpenWorkspace(context.Background(), t.TempDir(), WorkspaceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	_, err = ws.Send(context.Background(), "s1", "hello")
	if !errors.Is(err, ErrAgentNotReady) {
		t.Fatalf("Send = %v, want ErrAgentNotReady", err)
	}
}

// A non-interactive Prompt dismisses questions in its session, which
// nobody would answer, and leaves other sessions' questions alone.
func TestPromptDismissesQuestions(t *testing.T) {
	t.Parallel()
	f := newFakeServer(t)
	cancelled := make(chan string, 4)
	f.mux.HandleFunc("POST /v1/workspaces/ws1/questions/cancel", func(_ http.ResponseWriter, r *http.Request) {
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		cancelled <- body["batch_request_id"]
	})
	c := f.start()
	ws, err := c.OpenWorkspace(context.Background(), t.TempDir(), WorkspaceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := ws.Prompt(context.Background(), "s1", "hello")
		done <- err
	}()
	runID, _ := f.lastPrompt()["run_id"].(string)
	f.events <- event("question_batch_request", map[string]any{"id": "other", "session_id": "s2"})
	f.events <- event("question_batch_request", map[string]any{"id": "mine", "session_id": "s1"})
	select {
	case id := <-cancelled:
		if id != "mine" {
			t.Fatalf("cancelled question %q, want %q", id, "mine")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("question not dismissed")
	}
	f.events <- event("run_complete", map[string]any{"session_id": "s1", "run_id": runID})
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	select {
	case id := <-cancelled:
		t.Fatalf("also cancelled %q", id)
	default:
	}
}

// A dropped stream ends subscriptions, and one made while reconnecting only
// starts once the stream is back, so it cannot miss events in the gap.
func TestEventsWaitForReconnect(t *testing.T) {
	t.Parallel()
	f := newFakeServer(t)
	c := f.start()
	ws, err := c.OpenWorkspace(context.Background(), t.TempDir(), WorkspaceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	a, err := ws.Events(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	f.drop <- struct{}{}
	select {
	case _, ok := <-a:
		if ok {
			t.Fatal("got an event, want the channel closed")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("subscription not ended when the stream dropped")
	}

	b, err := ws.Events(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if n := f.conns.Load(); n != 2 {
		t.Fatalf("Events returned with %d streams opened, want 2", n)
	}
	f.events <- event("tool_progress", map[string]any{"output": "back"})
	select {
	case ev := <-b:
		if p, ok := ev.(ToolProgressEvent); !ok || p.Output != "back" {
			t.Fatalf("got %#v", ev)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no event after reconnect")
	}
}

// An attached workspace streams events but is never released, since this
// Client did not open it.
func TestAttachWorkspace(t *testing.T) {
	t.Parallel()
	f := newFakeServer(t)
	c := f.start()
	ws, err := c.AttachWorkspace(context.Background(), "ws1")
	if err != nil {
		t.Fatal(err)
	}
	if ws.ID() != "ws1" || ws.Path() != "/project" {
		t.Fatalf("attached %q at %q", ws.ID(), ws.Path())
	}
	events, err := ws.Events(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	f.events <- event("client_session", map[string]any{"client_id": c.ID(), "session_id": "s1"})
	select {
	case ev := <-events:
		if e, ok := ev.(ClientSessionEvent); !ok || e.ClientID != c.ID() || e.SessionID != "s1" {
			t.Fatalf("got %#v", ev)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no event")
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if n := f.frees.Load(); n != 0 {
		t.Fatalf("released the attached workspace %d times", n)
	}

	if _, err := c.AttachWorkspace(context.Background(), "missing"); !errors.Is(err, ErrUnsupported) && !errors.Is(err, ErrNotFound) {
		t.Fatalf("AttachWorkspace(missing) = %v", err)
	}
}

func TestWorkspaces(t *testing.T) {
	t.Parallel()
	for body, want := range map[string]int{
		`[{"id":"a","path":"/a","config":{"big":[1,2,3]}},{"id":"b","path":"/b","permission_mode":"yolo"}]`: 2,
		`[]`:   0,
		`null`: 0,
	} {
		f := newFakeServer(t)
		f.mux.HandleFunc("GET /v1/workspaces", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(body))
		})
		list, err := f.start().Workspaces(context.Background())
		if err != nil || len(list) != want {
			t.Fatalf("Workspaces(%s) = %+v, %v", body, list, err)
		}
		if want == 2 && list[1] != (WorkspaceInfo{ID: "b", Path: "/b", PermissionMode: PermissionModeYolo}) {
			t.Fatalf("second workspace = %+v", list[1])
		}
	}
	f := newFakeServer(t)
	f.mux.HandleFunc("GET /v1/workspaces", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`[{"id":"a"`))
	})
	if _, err := f.start().Workspaces(context.Background()); err == nil {
		t.Fatal("a cut-off list decoded")
	}
}

// Events the server sends as the stream opens, before anyone subscribed,
// reach the first subscriber.
func TestEventsGetsEarlyEvents(t *testing.T) {
	t.Parallel()
	f := newFakeServer(t)
	f.events <- event("client_session", map[string]any{"client_id": "other", "session_id": "s1"})
	c := f.start()
	ws, err := c.AttachWorkspace(context.Background(), "ws1")
	if err != nil {
		t.Fatal(err)
	}
	// Let the stream deliver the event before subscribing.
	time.Sleep(100 * time.Millisecond)
	first, err := ws.Events(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	select {
	case ev := <-first:
		if e, ok := ev.(ClientSessionEvent); !ok || e.ClientID != "other" {
			t.Fatalf("got %#v", ev)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the early event was lost")
	}
	// A later subscriber starts from now.
	second, err := ws.Events(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	f.events <- event("tool_progress", map[string]any{"output": "now"})
	select {
	case ev := <-second:
		if p, ok := ev.(ToolProgressEvent); !ok || p.Output != "now" {
			t.Fatalf("second subscriber got %#v first", ev)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no event")
	}
}

// A feature the server lacks is asked for once, not on every call.
func TestUnsupportedFeatureIsAskedOnce(t *testing.T) {
	t.Parallel()
	f := newFakeServer(t)
	var tries atomic.Int32
	f.mux.HandleFunc("POST /v1/workspaces/ws1/theme", func(w http.ResponseWriter, _ *http.Request) {
		tries.Add(1)
		w.WriteHeader(http.StatusMethodNotAllowed)
	})
	c := f.start()
	ws, err := c.OpenWorkspace(context.Background(), t.TempDir(), WorkspaceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if err := ws.SetTheme(context.Background(), &HostTheme{Name: "x"}); err != nil {
			t.Fatal(err)
		}
	}
	if n := tries.Load(); n != 1 {
		t.Fatalf("asked %d times, want 1", n)
	}
	// A reconnected stream may lead to a newer server: ask it again.
	f.drop <- struct{}{}
	for f.conns.Load() < 2 {
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := ws.Events(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := ws.SetTheme(context.Background(), &HostTheme{Name: "x"}); err != nil {
		t.Fatal(err)
	}
	if n := tries.Load(); n != 2 {
		t.Fatalf("asked %d times after reconnecting, want 2", n)
	}
}
