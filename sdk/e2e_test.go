package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// startRealServer starts the crush binary named by $CRUSH_BINARY, isolated
// from the user's config and data, and skips the test when it is unset.
// CI builds the binary from the same commit to check that this SDK and the
// server it ships with agree.
//
// With a non-empty llmURL the server's only provider is the
// OpenAI-compatible API at that URL.
// A non-zero idle timeout is passed on, and Close may then fail, since the
// server can be gone by then.
func startRealServer(t *testing.T, llmURL string, idle time.Duration) *Client {
	t.Helper()
	bin := os.Getenv("CRUSH_BINARY")
	if bin == "" {
		t.Skip("set CRUSH_BINARY to a crush binary to run end-to-end tests")
	}
	home := t.TempDir()
	configDir := filepath.Join(home, "global")
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if llmURL != "" {
		model := map[string]any{"model": "fake-model", "provider": "fake"}
		cfg, _ := json.Marshal(map[string]any{
			"providers": map[string]any{"fake": map[string]any{
				"type":     "completions",
				"base_url": llmURL,
				"api_key":  "test",
				"models": []map[string]any{{
					"id": "fake-model", "name": "Fake", "context_window": 100000, "default_max_tokens": 1000,
				}},
			}},
			"models": map[string]any{"large": model, "small": model},
		})
		if err := os.WriteFile(filepath.Join(configDir, "crush.json"), cfg, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	c, err := StartServer(ctx, ServerOptions{
		Binary:  bin,
		DataDir: filepath.Join(home, "data"),
		Env: []string{
			"HOME=" + home,
			"USERPROFILE=" + home,
			"XDG_CONFIG_HOME=" + filepath.Join(home, "config"),
			"XDG_DATA_HOME=" + filepath.Join(home, "share"),
			"XDG_CACHE_HOME=" + filepath.Join(home, "cache"),
			"LOCALAPPDATA=" + filepath.Join(home, "local"),
			"CRUSH_GLOBAL_CONFIG=" + configDir,
			"CRUSH_DISABLE_METRICS=1",
			"CRUSH_DISABLE_PROVIDER_AUTO_UPDATE=1",
		},
		Stderr:      testWriter{t},
		IdleTimeout: idle,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := c.Close(); err != nil && idle == 0 {
			t.Errorf("Close: %v", err)
		}
		if t.Failed() {
			logServerFiles(t, home)
		}
	})
	return c
}

// logServerFiles logs the server's log files under home.
func logServerFiles(t *testing.T, home string) {
	_ = filepath.WalkDir(home, func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && filepath.Ext(path) == ".log" {
			data, _ := os.ReadFile(path)
			t.Logf("%s:\n%s", path, data)
		}
		return nil
	})
}

type testWriter struct{ t *testing.T }

func (w testWriter) Write(p []byte) (int, error) {
	w.t.Logf("server: %s", p)
	return len(p), nil
}

func TestEndToEnd(t *testing.T) {
	c := startRealServer(t, "", 0)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	if err := c.Health(ctx); err != nil {
		t.Fatal(err)
	}
	if v, err := c.Version(ctx); err != nil || v.Version == "" {
		t.Fatalf("Version = %+v, %v", v, err)
	}

	ws, err := c.OpenWorkspace(ctx, t.TempDir(), WorkspaceOptions{PermissionMode: PermissionModeYolo})
	if err != nil {
		t.Fatal(err)
	}
	if ws.ID() == "" || !filepath.IsAbs(ws.Path()) {
		t.Fatalf("workspace %q at %q", ws.ID(), ws.Path())
	}
	events, err := ws.Events(ctx)
	if err != nil {
		t.Fatal(err)
	}

	sess, err := ws.NewSession(ctx, "SDK test")
	if err != nil {
		t.Fatal(err)
	}
	if sess.ID == "" || sess.Title != "SDK test" {
		t.Fatalf("NewSession = %+v", sess)
	}
	waitFor(t, events, func(ev Event) bool {
		e, ok := ev.(SessionEvent)
		return ok && e.Kind == Created && e.Session.ID == sess.ID
	})

	got, err := ws.Session(ctx, sess.ID)
	if err != nil || got.ID != sess.ID {
		t.Fatalf("Session = %+v, %v", got, err)
	}
	list, err := ws.Sessions(ctx)
	if err != nil || len(list) != 1 || list[0].ID != sess.ID {
		t.Fatalf("Sessions = %+v, %v", list, err)
	}
	if msgs, err := ws.Messages(ctx, sess.ID); err != nil || len(msgs) != 0 {
		t.Fatalf("Messages = %+v, %v", msgs, err)
	}

	for name, err := range map[string]error{
		"ViewSession":       ws.ViewSession(ctx, sess.ID),
		"AutoApprove":       ws.AutoApprove(ctx, sess.ID),
		"SetPermissionMode": ws.SetPermissionMode(ctx, PermissionModeNormal),
		"Cancel":            ws.Cancel(ctx, sess.ID),
	} {
		if err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}

	// With no provider configured the agent never becomes ready.
	if info, err := ws.Agent(ctx); err != nil || info.Ready {
		t.Fatalf("Agent = %+v, %v; want not ready", info, err)
	}
	var apiErr *APIError
	if err := ws.SetHostContext(ctx, HostContext{ActiveFile: "main.go"}); !errors.As(err, &apiErr) || apiErr.StatusCode != 400 {
		t.Fatalf("SetHostContext without an agent = %v, want a 400", err)
	}
	defer func(d time.Duration) { agentReadyTimeout = d }(agentReadyTimeout)
	agentReadyTimeout = time.Second
	if _, err := ws.Send(ctx, sess.ID, "hello"); !errors.Is(err, ErrAgentNotReady) {
		t.Fatalf("Send = %v, want ErrAgentNotReady", err)
	}

	if err := ws.SetTheme(ctx, &HostTheme{Name: "Test", Palette: map[string]string{"primary": "#ff00ff"}}); err != nil {
		t.Errorf("SetTheme: %v", err)
	}
	waitFor(t, events, func(ev Event) bool {
		e, ok := ev.(HostThemeEvent)
		return ok && e.Theme != nil && e.Theme.Name == "Test"
	})
	if err := ws.SetTheme(ctx, nil); err != nil {
		t.Errorf("clearing the theme: %v", err)
	}
	var cfg struct {
		Options struct {
			DataDirectory string `json:"data_directory"`
		} `json:"options"`
	}
	if err := ws.Config(ctx, &cfg); err != nil || cfg.Options.DataDirectory == "" {
		t.Errorf("Config = %+v, %v", cfg, err)
	}
	if info, err := ws.Info(ctx); err != nil || info.ID != ws.ID() || info.PermissionMode != PermissionModeNormal {
		t.Errorf("Info = %+v, %v", info, err)
	}
	if list, err := c.Workspaces(ctx); err != nil || len(list) != 1 || list[0].ID != ws.ID() {
		t.Errorf("Workspaces = %+v, %v", list, err)
	}

	// A second client attaches to the workspace and sees what happens in it.
	other, err := Connect(ctx, c.Host())
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	attached, err := other.AttachWorkspace(ctx, ws.ID())
	if err != nil {
		t.Fatal(err)
	}
	seen, err := attached.Events(ctx)
	if err != nil {
		t.Fatal(err)
	}
	renamed, err := ws.NewSession(ctx, "Seen by the other client")
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, seen, func(ev Event) bool {
		e, ok := ev.(SessionEvent)
		return ok && e.Session.ID == renamed.ID
	})
	if _, err := other.AttachWorkspace(ctx, "no-such-workspace"); !errors.Is(err, ErrNotFound) {
		t.Errorf("AttachWorkspace(missing) = %v, want ErrNotFound", err)
	}
	if err := other.Close(); err != nil {
		t.Errorf("closing the attached client: %v", err)
	}
	// The attached client did not hold the workspace open, nor close it.
	if _, err := ws.Info(ctx); err != nil {
		t.Fatalf("workspace gone after the attached client closed: %v", err)
	}

	if err := ws.DeleteSession(ctx, sess.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := ws.Session(ctx, sess.ID); err == nil {
		t.Fatal("Session found after DeleteSession")
	}
	if err := ws.Close(); err != nil {
		t.Fatal(err)
	}
}

func waitFor(t *testing.T, events <-chan Event, match func(Event) bool) {
	t.Helper()
	timeout := time.After(10 * time.Second)
	for {
		select {
		case ev, ok := <-events:
			if !ok {
				t.Fatal("event stream closed")
			}
			if match(ev) {
				return
			}
		case <-timeout:
			t.Fatal("timed out waiting for an event")
		}
	}
}

// fakeLLM is an OpenAI-compatible chat completions API that streams reply
// to every request.
func fakeLLM(t *testing.T, reply string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		chunk := func(delta map[string]any, finish any) {
			b, _ := json.Marshal(map[string]any{
				"id": "chunk", "object": "chat.completion.chunk", "created": 0, "model": "fake-model",
				"choices": []map[string]any{{"index": 0, "delta": delta, "finish_reason": finish}},
			})
			fmt.Fprintf(w, "data: %s\n\n", b)
		}
		chunk(map[string]any{"role": "assistant", "content": reply}, nil)
		chunk(map[string]any{}, "stop")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(srv.Close)
	return srv.URL + "/v1"
}

func TestEndToEndPrompt(t *testing.T) {
	c := startRealServer(t, fakeLLM(t, "Hello from the fake model."), 0)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	ws, err := c.OpenWorkspace(ctx, t.TempDir(), WorkspaceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := ws.NewSession(ctx, "Prompt")
	if err != nil {
		t.Fatal(err)
	}
	events, err := ws.Events(ctx)
	if err != nil {
		t.Fatal(err)
	}

	reply, err := ws.Prompt(ctx, sess.ID, "Say hello")
	if err != nil {
		t.Fatal(err)
	}
	if reply != "Hello from the fake model." {
		t.Fatalf("Prompt = %q", reply)
	}
	if info, err := ws.Agent(ctx); err != nil || !info.Ready || info.Model != "fake-model" || info.Provider != "fake" {
		t.Fatalf("Agent = %+v, %v", info, err)
	}

	// The reply streamed as message events before the run completed.
	waitFor(t, events, func(ev Event) bool {
		e, ok := ev.(MessageEvent)
		return ok && e.Message.Role == RoleAssistant && e.Message.Text() == reply
	})

	msgs, err := ws.Messages(ctx, sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 2 || msgs[0].Role != RoleUser || msgs[0].Text() != "Say hello" || msgs[1].Text() != reply {
		t.Fatalf("Messages = %+v", msgs)
	}
	if f, ok := msgs[1].Finished(); !ok || f.Reason != FinishReasonEndTurn {
		t.Fatalf("reply finished = %+v, %v", f, ok)
	}

	// A host context and notes can be given once the agent is ready.
	if err := ws.SetHostContext(ctx, HostContext{ActiveFile: "main.go", Line: 1}); err != nil {
		t.Fatal(err)
	}
	if err := ws.AddNote(ctx, sess.ID, "Keep it short."); err != nil {
		t.Fatal(err)
	}
}

// A private server with no workspace stops after its idle timeout.
func TestEndToEndIdleTimeout(t *testing.T) {
	c := startRealServer(t, "", time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for c.Health(ctx) == nil {
		select {
		case <-ctx.Done():
			t.Fatal("server still running long after its idle timeout")
		case <-time.After(100 * time.Millisecond):
		}
	}
}
