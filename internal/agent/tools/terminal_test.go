package tools

import (
	"context"
	"encoding/json"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/shell"
	"github.com/charmbracelet/crush/internal/terminal"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/stretchr/testify/require"
)

// fakeTerminalService records display requests and reports an attached UI
// unless told otherwise. It runs every call in this process.
type fakeTerminalService struct {
	terminal.Service
	available bool
	shown     []terminal.Request
}

func (f *fakeTerminalService) Exec(context.Context, terminal.Call) (terminal.Result, bool, error) {
	return terminal.Result{}, false, nil
}

func newFakeTerminalService() *fakeTerminalService {
	return &fakeTerminalService{available: true}
}

func (f *fakeTerminalService) Subscribe(context.Context) <-chan pubsub.Event[terminal.Request] {
	return make(<-chan pubsub.Event[terminal.Request])
}

func (f *fakeTerminalService) Show(_ context.Context, req terminal.Request) (terminal.Request, error) {
	if !f.available {
		return terminal.Request{}, terminal.ErrUnavailable
	}
	f.shown = append(f.shown, req)
	return req, nil
}

func (f *fakeTerminalService) SetAvailable(available bool) { f.available = available }

func (f *fakeTerminalService) Available() bool { return f.available }

func resetTerminalManager(t *testing.T) {
	t.Helper()
	t.Cleanup(func() {
		mgr := shell.GetInteractiveSessionManager()
		for _, id := range mgr.List() {
			if session, ok := mgr.Get(id); ok {
				_ = session.Kill()
				// Wait for the process to be reaped: a live session keeps its
				// working directory locked on Windows, which would fail the
				// temporary directory cleanup that runs right after this one.
				select {
				case <-session.Done():
				case <-time.After(5 * time.Second):
				}
				_ = session.Close()
			}
			mgr.Remove(id)
		}
	})
}

func runTerminalTool(t *testing.T, tool fantasy.AgentTool, params TerminalParams) fantasy.ToolResponse {
	t.Helper()

	input, err := json.Marshal(params)
	require.NoError(t, err)

	ctx := context.WithValue(context.Background(), SessionIDContextKey, "test-session")
	resp, err := tool.Run(ctx, fantasy.ToolCall{
		ID:    "test-call",
		Name:  TerminalToolName,
		Input: string(input),
	})
	require.NoError(t, err)
	return resp
}

func newTerminalToolForTest(t *testing.T) (fantasy.AgentTool, *fakeTerminalService) {
	t.Helper()

	workingDir := t.TempDir()
	// Register the teardown after the temporary directory: cleanups run in
	// reverse order, so sessions are killed and reaped before Go removes the
	// directory a live session would still hold open on Windows.
	resetTerminalManager(t)

	permissions := &mockBashPermissionService{Broker: pubsub.NewBroker[permission.PermissionRequest]()}
	terminals := newFakeTerminalService()

	return NewTerminalTool(permissions, terminals, workingDir, workingDir, nil), terminals
}

// agentDriven marks a start the agent intends to drive itself, which must
// not block waiting for the user.
func agentDriven() *bool {
	noWait := false
	return &noWait
}

func TestTerminalToolStart(t *testing.T) {
	needsPOSIXShell(t)

	resetTerminalManager(t)

	tool, terminals := newTerminalToolForTest(t)

	resp := runTerminalTool(t, tool, TerminalParams{
		Action:  "start",
		Command: "printf 'prompt-answer\\n'",
	})

	require.False(t, resp.IsError)
	require.Contains(t, resp.Content, "Terminal session")
	require.Contains(t, resp.Content, "finished")
	require.Contains(t, resp.Content, "prompt-answer", "the transcript should be returned")
	require.Len(t, terminals.shown, 1)

	var meta TerminalResponseMetadata
	require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &meta))
	require.Equal(t, "start", meta.Action)
	require.NotEmpty(t, meta.SessionID)
	require.True(t, meta.Exited)

	// The manager teardown registered by the helpers reaps the session
	// before the temporary directories are removed.
	session, ok := shell.GetInteractiveSessionManager().Get(meta.SessionID)
	require.True(t, ok)
	require.Same(t, session, terminals.shown[0].Session)
	require.False(t, terminals.shown[0].AgentDriven, "a waiting start hands the terminal to the user")
}

func TestTerminalStartAgentDrivenMarksRequest(t *testing.T) {
	resetTerminalManager(t)

	tool, terminals := newTerminalToolForTest(t)

	resp := runTerminalTool(t, tool, TerminalParams{
		Action:  "start",
		Command: "sleep 30",
		Wait:    agentDriven(),
	})
	require.False(t, resp.IsError)
	require.Len(t, terminals.shown, 1)
	require.True(t, terminals.shown[0].AgentDriven, "a non-waiting start gives the terminal to the agent")
	require.Contains(t, resp.Content, "read-only")
}

func TestTerminalStartWaitsForUserWork(t *testing.T) {
	needsPOSIXShell(t)

	resetTerminalManager(t)

	tool, _ := newTerminalToolForTest(t)

	resp := runTerminalTool(t, tool, TerminalParams{
		Action:  "start",
		Command: "sh -c 'printf \"user-work\\n\"; exit 3'",
	})
	require.False(t, resp.IsError)
	require.Contains(t, resp.Content, "user-work", "the transcript should be returned")
	require.Contains(t, resp.Content, "exit code 3")

	var meta TerminalResponseMetadata
	require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &meta))
	require.True(t, meta.Exited)
	require.Equal(t, 3, meta.ExitCode)
}

func TestTerminalStartUnblocksWhenUserClosesTerminal(t *testing.T) {
	needsPOSIXShell(t)

	resetTerminalManager(t)

	tool, _ := newTerminalToolForTest(t)

	type result struct {
		resp fantasy.ToolResponse
		err  error
	}
	done := make(chan result, 1)
	go func() {
		input, _ := json.Marshal(TerminalParams{Action: "start", Command: "sleep 60"})
		ctx := context.WithValue(context.Background(), SessionIDContextKey, "test-session")
		resp, err := tool.Run(ctx, fantasy.ToolCall{
			ID:    "test-call",
			Name:  TerminalToolName,
			Input: string(input),
		})
		done <- result{resp, err}
	}()

	// Wait for the session to register, then end it the way the UI does
	// when the user quits the docked terminal.
	var session *shell.InteractiveSession
	require.Eventually(t, func() bool {
		for _, id := range shell.GetInteractiveSessionManager().List() {
			if s, ok := shell.GetInteractiveSessionManager().Get(id); ok {
				session = s
				return true
			}
		}
		return false
	}, 10*time.Second, 20*time.Millisecond)

	require.NoError(t, session.Kill())
	_ = session.Close()

	select {
	case r := <-done:
		require.NoError(t, r.err)
		require.False(t, r.resp.IsError)
		require.Contains(t, r.resp.Content, "finished")
	case <-time.After(15 * time.Second):
		t.Fatal("a waiting start did not unblock when the session was killed")
	}
}

func TestTerminalStartWaitBudgetElapses(t *testing.T) {
	needsPOSIXShell(t)

	resetTerminalManager(t)

	old := terminalStartWaitBudget
	terminalStartWaitBudget = 100 * time.Millisecond
	t.Cleanup(func() { terminalStartWaitBudget = old })

	tool, _ := newTerminalToolForTest(t)

	resp := runTerminalTool(t, tool, TerminalParams{Action: "start", Command: "sleep 60"})
	require.False(t, resp.IsError)
	require.Contains(t, resp.Content, "still running")

	var meta TerminalResponseMetadata
	require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &meta))
	require.False(t, meta.Exited)
}

func TestTerminalToolStartRequiresCommand(t *testing.T) {
	resetTerminalManager(t)

	tool, _ := newTerminalToolForTest(t)
	resp := runTerminalTool(t, tool, TerminalParams{Action: "start"})
	require.True(t, resp.IsError)
	require.Contains(t, resp.Content, "missing command")
}

func TestTerminalToolStartBusy(t *testing.T) {
	needsPOSIXShell(t)

	resetTerminalManager(t)

	tool, _ := newTerminalToolForTest(t)

	first := runTerminalTool(t, tool, TerminalParams{Action: "start", Command: "sleep 30", Wait: agentDriven()})
	require.False(t, first.IsError)

	second := runTerminalTool(t, tool, TerminalParams{Action: "start", Command: "sleep 30", Wait: agentDriven()})
	require.True(t, second.IsError)
	require.Contains(t, second.Content, "already running")
}

func TestTerminalToolStartBusyInAnotherChat(t *testing.T) {
	needsPOSIXShell(t)

	resetTerminalManager(t)

	tool, _ := newTerminalToolForTest(t)
	_, err := shell.GetInteractiveSessionManager().Start(shell.InteractiveSessionOptions{Command: "cat", WorkingDir: t.TempDir(), Owner: "other-chat"})
	require.NoError(t, err)

	resp := runTerminalTool(t, tool, TerminalParams{Action: "start", Command: "sleep 30", Wait: agentDriven()})
	require.True(t, resp.IsError)
	require.Contains(t, resp.Content, "another chat")
	require.Contains(t, resp.Content, "/terminals")
	require.NotContains(t, resp.Content, "kill")
}

func TestTerminalPrivateSessionIsInvisible(t *testing.T) {
	needsPOSIXShell(t)

	resetTerminalManager(t)

	tool, _ := newTerminalToolForTest(t)
	private, err := shell.NewInteractiveSession(shell.InteractiveSessionOptions{Command: "cat", WorkingDir: t.TempDir(), Private: true})
	require.NoError(t, err)
	require.NoError(t, shell.GetInteractiveSessionManager().Register(private))

	for _, action := range []string{"read", "take", "write"} {
		resp := runTerminalTool(t, tool, TerminalParams{Action: action, SessionID: private.ID(), Text: "x"})
		require.True(t, resp.IsError, action)
		require.Contains(t, resp.Content, "not found", action)
	}
	resp := runTerminalTool(t, tool, TerminalParams{Action: "read"})
	require.True(t, resp.IsError)
	require.Contains(t, resp.Content, "no terminal session is running")

	start := runTerminalTool(t, tool, TerminalParams{Action: "start", Command: "sleep 30", Wait: agentDriven()})
	require.True(t, start.IsError)
	require.Contains(t, start.Content, "private terminal")
	require.NotContains(t, start.Content, private.ID(), "the private session's ID is not revealed")
}

func TestTerminalToolStartBlocked(t *testing.T) {
	resetTerminalManager(t)

	tool, terminals := newTerminalToolForTest(t)
	resp := runTerminalTool(t, tool, TerminalParams{Action: "start", Command: "sudo shutdown"})
	require.True(t, resp.IsError)
	require.Contains(t, resp.Content, "blocked")
	require.Empty(t, terminals.shown)
}

func TestTerminalToolUnavailable(t *testing.T) {
	resetTerminalManager(t)

	tool, terminals := newTerminalToolForTest(t)
	terminals.SetAvailable(false)

	resp := runTerminalTool(t, tool, TerminalParams{Action: "start", Command: "printf hi"})
	require.True(t, resp.IsError)
	require.Contains(t, resp.Content, "unavailable")
}

func TestTerminalToolUnknownAction(t *testing.T) {
	resetTerminalManager(t)

	tool, _ := newTerminalToolForTest(t)
	resp := runTerminalTool(t, tool, TerminalParams{Action: "restart"})
	require.True(t, resp.IsError)
	require.Contains(t, resp.Content, "unknown action")
}

// TestTerminalPasteUsesBracketedPaste checks the paste action end to end:
// the child enables bracketed paste, and the pasted text arrives wrapped in
// the paste markers so multi-line input is inserted, not executed.
func TestTerminalPasteUsesBracketedPaste(t *testing.T) {
	needsPOSIXShell(t)

	resetTerminalManager(t)

	tool, _ := newTerminalToolForTest(t)
	resp := runTerminalTool(t, tool, TerminalParams{
		Action:  "start",
		Command: `sh -c 'stty raw -echo; printf "\033[?2004hready"; dd bs=1 count=19 2>/dev/null | od -An -tx1; stty sane'`,
		Wait:    agentDriven(),
	})

	var meta TerminalResponseMetadata
	require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &meta))

	// Paste only once the mode is on; the ready marker proves it.
	require.Eventually(t, func() bool {
		read := runTerminalTool(t, tool, TerminalParams{Action: "read", SessionID: meta.SessionID})
		return strings.Contains(read.Content, "ready")
	}, 15*time.Second, 50*time.Millisecond)

	paste := runTerminalTool(t, tool, TerminalParams{
		Action:    "paste",
		SessionID: meta.SessionID,
		Text:      "one\ntwo",
	})
	require.False(t, paste.IsError)

	var pasteMeta TerminalResponseMetadata
	require.NoError(t, json.Unmarshal([]byte(paste.Metadata), &pasteMeta))
	require.Equal(t, "paste", pasteMeta.Action)

	require.Eventually(t, func() bool {
		read := runTerminalTool(t, tool, TerminalParams{Action: "read", SessionID: meta.SessionID})
		screen := strings.Join(strings.Fields(read.Content), " ")
		return strings.Contains(screen, "1b 5b 32 30 30 7e") && strings.Contains(screen, "1b 5b 32 30 31 7e")
	}, 15*time.Second, 50*time.Millisecond, "the pasted bytes carry the bracketed paste markers")
}

func TestTerminalPasteNeedsText(t *testing.T) {
	resetTerminalManager(t)

	tool, _ := newTerminalToolForTest(t)
	resp := runTerminalTool(t, tool, TerminalParams{
		Action:  "start",
		Command: "sleep 30",
		Wait:    agentDriven(),
	})

	var meta TerminalResponseMetadata
	require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &meta))

	paste := runTerminalTool(t, tool, TerminalParams{Action: "paste", SessionID: meta.SessionID})
	require.True(t, paste.IsError)
	require.Contains(t, paste.Content, "nothing to paste")
}

func TestTerminalRead(t *testing.T) {
	needsPOSIXShell(t)

	resetTerminalManager(t)

	tool, _ := newTerminalToolForTest(t)

	resp := runTerminalTool(t, tool, TerminalParams{Action: "start", Command: "printf 'read-me\\n'"})
	require.False(t, resp.IsError)

	var meta TerminalResponseMetadata
	require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &meta))

	read := runTerminalTool(t, tool, TerminalParams{Action: "read", SessionID: meta.SessionID, WaitSeconds: 10})
	require.False(t, read.IsError)
	require.Contains(t, read.Content, "read-me")
	require.Contains(t, read.Content, "exited")
	require.Contains(t, read.Content, "Screen is", "the logical size is reported")
}

// TestTerminalReadReportsHiddenCursor checks that a read reports the cursor
// position even when the program hid its cursor: apps move the hidden
// cursor while drawing, so the position still says where the program is
// focused.
func TestTerminalReadReportsHiddenCursor(t *testing.T) {
	needsPOSIXShell(t)

	resetTerminalManager(t)

	tool, _ := newTerminalToolForTest(t)
	resp := runTerminalTool(t, tool, TerminalParams{
		Action:  "start",
		Command: "sh -c 'printf \"\\033[?25l\"; sleep 30'",
		Wait:    agentDriven(),
	})

	var meta TerminalResponseMetadata
	require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &meta))

	// The child needs a moment to emit the escape sequence.
	require.Eventually(t, func() bool {
		read := runTerminalTool(t, tool, TerminalParams{Action: "read", SessionID: meta.SessionID})
		return !read.IsError && strings.Contains(read.Content, "Cursor at row") && strings.Contains(read.Content, "hid its cursor")
	}, 10*time.Second, 100*time.Millisecond)
}

// TestTerminalWriteReportsGeometry checks that a write result carries the
// session geometry so the agent knows where its typing landed.
func TestTerminalWriteReportsGeometry(t *testing.T) {
	needsPOSIXShell(t)

	resetTerminalManager(t)

	tool, _ := newTerminalToolForTest(t)
	resp := runTerminalTool(t, tool, TerminalParams{
		Action:  "start",
		Command: "sleep 30",
		Wait:    agentDriven(),
	})

	var meta TerminalResponseMetadata
	require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &meta))

	write := runTerminalTool(t, tool, TerminalParams{Action: "write", SessionID: meta.SessionID, Text: "hi\r"})
	require.False(t, write.IsError)
	require.Contains(t, write.Content, "Cursor at row", "write results report the cursor")
	require.Contains(t, write.Content, "Screen is", "write results report the size")
}

func TestTerminalReadWaitForExit(t *testing.T) {
	needsPOSIXShell(t)

	resetTerminalManager(t)

	tool, _ := newTerminalToolForTest(t)
	resp := runTerminalTool(t, tool, TerminalParams{Action: "start", Command: `sh -c 'sleep 1; echo slow-done'`})
	require.False(t, resp.IsError)

	var meta TerminalResponseMetadata
	require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &meta))

	read := runTerminalTool(t, tool, TerminalParams{Action: "read", SessionID: meta.SessionID, WaitSeconds: 10})
	require.False(t, read.IsError)
	require.Contains(t, read.Content, "slow-done")
}

func TestTerminalReadWaitsForText(t *testing.T) {
	needsPOSIXShell(t)

	resetTerminalManager(t)

	tool, _ := newTerminalToolForTest(t)
	resp := runTerminalTool(t, tool, TerminalParams{
		Action:  "start",
		Command: `sh -c 'sleep 0.3; printf "Password: "; sleep 30'`,
		Wait:    agentDriven(),
	})
	require.False(t, resp.IsError)

	start := time.Now()
	read := runTerminalTool(t, tool, TerminalParams{Action: "read", WaitFor: "Password:", WaitSeconds: 20})
	require.False(t, read.IsError)
	require.Contains(t, read.Content, `"Password:" is on the screen`)
	require.Less(t, time.Since(start), 10*time.Second, "the read returns once the text shows, not after the wait")

	missing := runTerminalTool(t, tool, TerminalParams{Action: "read", WaitFor: "never-printed", WaitSeconds: 1})
	require.False(t, missing.IsError)
	require.Contains(t, missing.Content, `"never-printed" did not show up`)
}

func TestTerminalReadNoSession(t *testing.T) {
	resetTerminalManager(t)

	tool, _ := newTerminalToolForTest(t)
	resp := runTerminalTool(t, tool, TerminalParams{Action: "read"})
	require.True(t, resp.IsError)
	require.Contains(t, resp.Content, "no terminal session is running")
}

func TestTerminalReadNotFound(t *testing.T) {
	resetTerminalManager(t)

	tool, _ := newTerminalToolForTest(t)
	resp := runTerminalTool(t, tool, TerminalParams{Action: "read", SessionID: "0FF"})
	require.True(t, resp.IsError)
	require.Contains(t, resp.Content, "not found")
}

func TestTerminalWrite(t *testing.T) {
	needsPOSIXShell(t)

	resetTerminalManager(t)

	tool, _ := newTerminalToolForTest(t)

	resp := runTerminalTool(t, tool, TerminalParams{Action: "start", Command: `read line; echo "got:$line"`, Wait: agentDriven()})
	require.False(t, resp.IsError)

	var meta TerminalResponseMetadata
	require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &meta))

	write := runTerminalTool(t, tool, TerminalParams{Action: "write", SessionID: meta.SessionID, Text: "hello-agent\r"})
	require.False(t, write.IsError)
	require.Contains(t, write.Content, "Sent")
	require.Contains(t, write.Content, "<screen>", "writes return the settled screen")

	read := runTerminalTool(t, tool, TerminalParams{Action: "read", SessionID: meta.SessionID, WaitSeconds: 10})
	require.False(t, read.IsError)
	require.Contains(t, read.Content, "got:hello-agent")
}

func TestTerminalWriteExited(t *testing.T) {
	needsPOSIXShell(t)

	resetTerminalManager(t)

	tool, _ := newTerminalToolForTest(t)
	resp := runTerminalTool(t, tool, TerminalParams{Action: "start", Command: "true"})
	require.False(t, resp.IsError)

	var meta TerminalResponseMetadata
	require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &meta))

	session, ok := shell.GetInteractiveSessionManager().Get(meta.SessionID)
	require.True(t, ok)
	select {
	case <-session.Done():
	case <-time.After(15 * time.Second):
		t.Fatal("session did not exit")
	}

	write := runTerminalTool(t, tool, TerminalParams{Action: "write", SessionID: meta.SessionID, Text: "nope\r"})
	require.True(t, write.IsError)
	require.Contains(t, write.Content, "already exited")
}

func TestTerminalKill(t *testing.T) {
	needsPOSIXShell(t)

	resetTerminalManager(t)

	tool, _ := newTerminalToolForTest(t)
	resp := runTerminalTool(t, tool, TerminalParams{Action: "start", Command: `sh -c 'echo kill-me; sleep 60'`, Wait: agentDriven()})
	require.False(t, resp.IsError)

	var meta TerminalResponseMetadata
	require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &meta))

	session, ok := shell.GetInteractiveSessionManager().Get(meta.SessionID)
	require.True(t, ok)

	require.Eventually(t, func() bool {
		return strings.Contains(session.CaptureText(), "kill-me")
	}, 10*time.Second, 50*time.Millisecond)

	kill := runTerminalTool(t, tool, TerminalParams{Action: "kill", SessionID: meta.SessionID})
	require.False(t, kill.IsError)
	require.Contains(t, kill.Content, "Session terminated")
	require.Contains(t, kill.Content, "kill-me")
	require.True(t, session.Exited())

	// The session stays registered so the transcript remains readable.
	_, ok = shell.GetInteractiveSessionManager().Get(meta.SessionID)
	require.True(t, ok)
}

func TestTerminalWriteKeysNavigateTUIs(t *testing.T) {
	needsPOSIXShell(t)

	resetTerminalManager(t)

	tool, _ := newTerminalToolForTest(t)

	// The child enables application cursor keys mode and reads three raw
	// bytes; a plain write would send the wrong escape sequence, while a
	// semantic key is encoded for the mode the child asked for.
	resp := runTerminalTool(t, tool, TerminalParams{
		Action:  "start",
		Command: "sh -c 'stty raw -echo; printf \"\\033[?1h\"; dd bs=1 count=3 2>/dev/null | od -An -tx1; printf \"\\033[?1l\"; stty sane'",
		Wait:    agentDriven(),
	})
	require.False(t, resp.IsError)

	var meta TerminalResponseMetadata
	require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &meta))

	// The child must have reported its mode to the emulator before the
	// key is sent; give it a moment to write the sequence.
	time.Sleep(300 * time.Millisecond)

	write := runTerminalTool(t, tool, TerminalParams{Action: "write", SessionID: meta.SessionID, Keys: []string{"up"}})
	require.False(t, write.IsError)

	// od pads with extra spaces; normalize before matching.
	normalized := strings.Join(strings.Fields(write.Content), " ")
	require.Contains(t, normalized, "1b 4f 41", "application cursor keys encoding: %s", write.Content)
}

func TestTerminalWriteCtrlCInterrupts(t *testing.T) {
	needsPOSIXShell(t)

	resetTerminalManager(t)

	tool, _ := newTerminalToolForTest(t)
	resp := runTerminalTool(t, tool, TerminalParams{Action: "start", Command: "sleep 60", Wait: agentDriven()})
	require.False(t, resp.IsError)

	var meta TerminalResponseMetadata
	require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &meta))

	session, ok := shell.GetInteractiveSessionManager().Get(meta.SessionID)
	require.True(t, ok)

	write := runTerminalTool(t, tool, TerminalParams{Action: "write", SessionID: meta.SessionID, Keys: []string{"ctrl+c"}})
	require.False(t, write.IsError)

	select {
	case <-session.Done():
	case <-time.After(15 * time.Second):
		t.Fatal("session did not exit after ctrl+c")
	}
}

func TestTerminalWriteUnknownKey(t *testing.T) {
	resetTerminalManager(t)

	tool, _ := newTerminalToolForTest(t)
	resp := runTerminalTool(t, tool, TerminalParams{Action: "start", Command: "sleep 30", Wait: agentDriven()})
	require.False(t, resp.IsError)

	var meta TerminalResponseMetadata
	require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &meta))

	write := runTerminalTool(t, tool, TerminalParams{Action: "write", SessionID: meta.SessionID, Keys: []string{"banana"}})
	require.True(t, write.IsError)
	require.Contains(t, write.Content, "unknown key")
}

func TestTerminalWriteNothingToSend(t *testing.T) {
	resetTerminalManager(t)

	tool, _ := newTerminalToolForTest(t)
	resp := runTerminalTool(t, tool, TerminalParams{Action: "start", Command: "sleep 30", Wait: agentDriven()})
	require.False(t, resp.IsError)

	var meta TerminalResponseMetadata
	require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &meta))

	write := runTerminalTool(t, tool, TerminalParams{Action: "write", SessionID: meta.SessionID})
	require.True(t, write.IsError)
	require.Contains(t, write.Content, "nothing to send")
}

func TestTerminalWriteMouseReachesTUIs(t *testing.T) {
	needsPOSIXShell(t)

	resetTerminalManager(t)

	tool, _ := newTerminalToolForTest(t)

	// The child enables SGR mouse tracking and reads a click sequence.
	resp := runTerminalTool(t, tool, TerminalParams{
		Action:  "start",
		Command: "sh -c 'stty raw -echo; printf \"\\033[?1000h\\033[?1006h\"; dd bs=1 count=9 2>/dev/null | od -An -tx1; stty sane'",
		Wait:    agentDriven(),
	})
	require.False(t, resp.IsError)

	var meta TerminalResponseMetadata
	require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &meta))

	time.Sleep(300 * time.Millisecond)

	write := runTerminalTool(t, tool, TerminalParams{
		Action:    "write",
		SessionID: meta.SessionID,
		Mouse:     &TerminalMouse{Action: "click", Button: "left", X: 1, Y: 1},
	})
	require.False(t, write.IsError)

	// SGR left click at 1,1: ESC [ < 0 ; 1 ; 1 M
	normalized := strings.Join(strings.Fields(write.Content), " ")
	require.Contains(t, normalized, "1b 5b 3c 30 3b 31 3b 31 4d", "mouse click encoding: %s", write.Content)
}

func TestTerminalMouseValidation(t *testing.T) {
	t.Parallel()

	_, err := terminalMouseEvent(TerminalMouse{Action: "click"})
	require.Error(t, err)

	_, err = terminalMouseEvent(TerminalMouse{Action: "wheel", Button: "left"})
	require.Error(t, err)

	_, err = terminalMouseEvent(TerminalMouse{Action: "wiggle", Button: "left"})
	require.Error(t, err)

	_, err = terminalMouseEvent(TerminalMouse{Action: "", Button: "left"})
	require.Error(t, err)

	_, err = terminalMouseEvent(TerminalMouse{Action: "click", Button: "banana"})
	require.Error(t, err)

	event, err := terminalMouseEvent(TerminalMouse{Action: "click", Button: "left", X: 2, Y: 3})
	require.NoError(t, err)
	click, ok := event.(uv.MouseClickEvent)
	require.True(t, ok)
	require.Equal(t, 1, click.X, "1-based input becomes 0-based emulator coordinates")
	require.Equal(t, 2, click.Y)
	require.Equal(t, uv.MouseLeft, click.Button)
}

// needsPOSIXShell skips tests that drive a command through the interactive
// session: on Windows those run through cmd.exe, which has none of the
// tools these tests use (sh, stty, dd, od, seq, printf, read).
func needsPOSIXShell(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("needs a POSIX shell; cmd.exe has no sh, stty, dd or od")
	}
}

// denyingPermissionService records requests and denies them.
type denyingPermissionService struct {
	mockBashPermissionService
	requests []permission.CreatePermissionRequest
}

func (d *denyingPermissionService) Request(_ context.Context, req permission.CreatePermissionRequest) (bool, error) {
	d.requests = append(d.requests, req)
	return false, nil
}

func TestTerminalWriteAsksPermission(t *testing.T) {
	needsPOSIXShell(t)

	resetTerminalManager(t)
	workingDir := t.TempDir()

	session, err := shell.GetInteractiveSessionManager().Start(shell.InteractiveSessionOptions{
		Command:     "cat",
		WorkingDir:  workingDir,
		Owner:       "test-session",
		AgentDriven: true,
	})
	require.NoError(t, err)

	permissions := &denyingPermissionService{}
	tool := NewTerminalTool(permissions, newFakeTerminalService(), workingDir, workingDir, nil)

	for _, action := range []string{"write", "paste"} {
		resp := runTerminalTool(t, tool, TerminalParams{Action: action, SessionID: session.ID(), Text: "rm -rf ~\r"})
		require.True(t, resp.IsError, action)
	}
	require.Len(t, permissions.requests, 2)
	require.Equal(t, "write", permissions.requests[0].Action)
	require.Contains(t, permissions.requests[0].Description, "rm -rf ~")
	require.Contains(t, permissions.requests[0].GrantKey, "rm -rf ~\r", "a session grant covers only this exact input")
	require.NotEqual(t, permissions.requests[0].GrantKey, permissions.requests[1].GrantKey, "typing and pasting are granted apart")
}

func TestTerminalStartGrantCoversOnlyThatCommand(t *testing.T) {
	resetTerminalManager(t)
	workingDir := t.TempDir()

	permissions := &denyingPermissionService{}
	tool := NewTerminalTool(permissions, newFakeTerminalService(), workingDir, workingDir, nil)

	resp := runTerminalTool(t, tool, TerminalParams{Action: "start", Command: "git commit"})
	require.True(t, resp.IsError)
	require.Len(t, permissions.requests, 1)
	require.Equal(t, "git commit", permissions.requests[0].GrantKey)
}

// grantingPermissionService records requests and grants them.
type grantingPermissionService struct {
	mockBashPermissionService
	requests []permission.CreatePermissionRequest
}

func (g *grantingPermissionService) Request(_ context.Context, req permission.CreatePermissionRequest) (bool, error) {
	g.requests = append(g.requests, req)
	return true, nil
}

func TestTerminalNavigationAsksOnce(t *testing.T) {
	needsPOSIXShell(t)

	resetTerminalManager(t)
	workingDir := t.TempDir()

	session, err := shell.GetInteractiveSessionManager().Start(shell.InteractiveSessionOptions{
		Command:     "cat",
		WorkingDir:  workingDir,
		Owner:       "test-session",
		AgentDriven: true,
	})
	require.NoError(t, err)

	permissions := &grantingPermissionService{}
	tool := NewTerminalTool(permissions, newFakeTerminalService(), workingDir, workingDir, nil)
	write := func(params TerminalParams) {
		t.Helper()
		params.Action, params.SessionID, params.SettleMs = "write", session.ID(), 1
		resp := runTerminalTool(t, tool, params)
		require.False(t, resp.IsError, resp.Content)
	}

	write(TerminalParams{Keys: []string{"down"}})
	require.Len(t, permissions.requests, 1, "the first navigation asks")
	write(TerminalParams{Keys: []string{"up", "Tab", "esc"}})
	write(TerminalParams{Mouse: &TerminalMouse{Action: "wheel", Button: "wheeldown", X: 1, Y: 1}})
	require.Len(t, permissions.requests, 1, "later navigation goes through")

	write(TerminalParams{Keys: []string{"down", "enter"}})
	write(TerminalParams{Text: "x"})
	write(TerminalParams{Mouse: &TerminalMouse{Action: "click", Button: "left", X: 1, Y: 1}})
	require.Len(t, permissions.requests, 4, "enter, text, and clicks still ask")
}

func TestTerminalInputChecksBlockedCommands(t *testing.T) {
	needsPOSIXShell(t)

	resetTerminalManager(t)
	workingDir := t.TempDir()

	session, err := shell.GetInteractiveSessionManager().Start(shell.InteractiveSessionOptions{
		Command:     "cat",
		WorkingDir:  workingDir,
		Owner:       "test-session",
		AgentDriven: true,
	})
	require.NoError(t, err)

	permissions := &denyingPermissionService{}
	tool := NewTerminalTool(permissions, newFakeTerminalService(), workingDir, workingDir, nil)

	for _, action := range []string{"write", "paste"} {
		resp := runTerminalTool(t, tool, TerminalParams{Action: action, SessionID: session.ID(), Text: "ls\rsudo shutdown now\r"})
		require.True(t, resp.IsError, action)
		require.Contains(t, resp.Content, "blocked", action)
	}
	require.Empty(t, permissions.requests, "a blocked command never reaches a prompt, so yolo mode cannot approve it")

	// Input that is not a shell command still goes to the prompt.
	runTerminalTool(t, tool, TerminalParams{Action: "write", SessionID: session.ID(), Text: "print('sudo')\r"})
	require.Len(t, permissions.requests, 1)
}

// sysadminPermissionService denies every request in sysadmin mode.
type sysadminPermissionService struct {
	denyingPermissionService
}

func (*sysadminPermissionService) PermissionMode() permission.PermissionMode {
	return permission.PermissionModeSysadmin
}

func TestTerminalSysadminSkipsBlockList(t *testing.T) {
	needsPOSIXShell(t)

	resetTerminalManager(t)
	workingDir := t.TempDir()

	session, err := shell.GetInteractiveSessionManager().Start(shell.InteractiveSessionOptions{
		Command:     "cat",
		WorkingDir:  workingDir,
		Owner:       "test-session",
		AgentDriven: true,
	})
	require.NoError(t, err)

	permissions := &sysadminPermissionService{}
	tool := NewTerminalTool(permissions, newFakeTerminalService(), workingDir, workingDir, nil)

	for _, params := range []TerminalParams{
		{Action: "start", Command: "sudo mount /dev/sda1 /mnt"},
		{Action: "write", SessionID: session.ID(), Text: "mount /dev/sda1 /mnt\r"},
		{Action: "paste", SessionID: session.ID(), Text: "sudo shutdown now\r"},
	} {
		resp := runTerminalTool(t, tool, params)
		require.NotContains(t, resp.Content, "blocked", params.Action)
	}
	require.Len(t, permissions.requests, 3, "sysadmin mode refuses nothing, so every call reaches the permission service")
}

func TestTerminalRefusesSessionsItDoesNotOwn(t *testing.T) {
	needsPOSIXShell(t)

	resetTerminalManager(t)
	tool, _ := newTerminalToolForTest(t)
	manager := shell.GetInteractiveSessionManager()

	// A shell the user opened: readable, but not writable or killable.
	user, err := shell.NewInteractiveSession(shell.InteractiveSessionOptions{Command: "cat", WorkingDir: t.TempDir()})
	require.NoError(t, err)
	require.NoError(t, manager.Register(user))

	read := runTerminalTool(t, tool, TerminalParams{Action: "read", SessionID: user.ID()})
	require.False(t, read.IsError)
	for _, action := range []string{"write", "paste", "kill"} {
		resp := runTerminalTool(t, tool, TerminalParams{Action: action, SessionID: user.ID(), Text: "x"})
		require.True(t, resp.IsError, action)
		require.Contains(t, resp.Content, "belongs to the user", action)
	}
	require.False(t, user.Exited())
	require.NoError(t, user.Kill())
	select {
	case <-user.Done():
	case <-time.After(5 * time.Second):
	}

	// A session another chat started is invisible.
	other, err := manager.Start(shell.InteractiveSessionOptions{Command: "cat", WorkingDir: t.TempDir(), Owner: "other-chat"})
	require.NoError(t, err)
	for _, action := range []string{"read", "write", "kill"} {
		resp := runTerminalTool(t, tool, TerminalParams{Action: action, SessionID: other.ID(), Text: "x"})
		require.True(t, resp.IsError, action)
		require.Contains(t, resp.Content, "not found", action)
	}
	manager.Remove(user.ID())
	resp := runTerminalTool(t, tool, TerminalParams{Action: "read"})
	require.True(t, resp.IsError)
	require.Contains(t, resp.Content, "no terminal session is running")
}

// TestTerminalToolRunsOnRemoteClient drives the tool through a service
// that forwards calls, with a goroutine standing in for the client: the
// agent's half checks and approves each call, and the client's half runs
// it against the sessions on its machine.
func TestTerminalToolRunsOnRemoteClient(t *testing.T) {
	needsPOSIXShell(t)

	workingDir := t.TempDir()
	resetTerminalManager(t)

	server := terminal.NewService()
	server.SetRouter(func(string, string) (string, error) { return "client", nil })
	client := newFakeTerminalService()
	calls := server.SubscribeCalls(t.Context())
	go func() {
		for ev := range calls {
			call := ev.Payload
			if call.Op == terminal.OpCancel {
				continue
			}
			go func() {
				result, err := ExecTerminal(t.Context(), client, workingDir, call)
				if err != nil {
					result = terminal.Result{Content: err.Error(), IsError: true}
				}
				server.Respond(call.ID, "client", result)
			}()
		}
	}()

	permissions := &mockBashPermissionService{Broker: pubsub.NewBroker[permission.PermissionRequest]()}
	tool := NewTerminalTool(permissions, server, workingDir, workingDir, nil)

	start := runTerminalTool(t, tool, TerminalParams{Action: "start", Command: "cat", Wait: agentDriven()})
	require.False(t, start.IsError, start.Content)
	require.Len(t, client.shown, 1, "the client shows the terminal it runs")

	var meta TerminalResponseMetadata
	require.NoError(t, json.Unmarshal([]byte(start.Metadata), &meta))

	write := runTerminalTool(t, tool, TerminalParams{Action: "write", SessionID: meta.SessionID, Text: "remote-echo\r"})
	require.False(t, write.IsError, write.Content)
	require.Contains(t, write.Content, "remote-echo")

	kill := runTerminalTool(t, tool, TerminalParams{Action: "kill", SessionID: meta.SessionID})
	require.False(t, kill.IsError, kill.Content)
	require.Contains(t, kill.Content, "Session terminated")
}

func TestTerminalToolRemoteWithoutClient(t *testing.T) {
	resetTerminalManager(t)

	server := terminal.NewService()
	server.SetRouter(func(string, string) (string, error) { return "", terminal.ErrUnavailable })
	permissions := &mockBashPermissionService{Broker: pubsub.NewBroker[permission.PermissionRequest]()}
	tool := NewTerminalTool(permissions, server, t.TempDir(), t.TempDir(), nil)

	resp := runTerminalTool(t, tool, TerminalParams{Action: "start", Command: "printf hi"})
	require.True(t, resp.IsError)
	require.Contains(t, resp.Content, "unavailable")
}

// startAgentDriven starts a session the agent drives and returns it.
func startAgentDriven(t *testing.T, tool fantasy.AgentTool, command string) *shell.InteractiveSession {
	t.Helper()
	resp := runTerminalTool(t, tool, TerminalParams{Action: "start", Command: command, Wait: agentDriven()})
	require.False(t, resp.IsError, resp.Content)

	var meta TerminalResponseMetadata
	require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &meta))
	session, ok := shell.GetInteractiveSessionManager().Get(meta.SessionID)
	require.True(t, ok)
	require.True(t, session.AgentDriven())
	return session
}

// runTerminalToolAsync runs the tool in the background, for calls that
// block until the user acts.
func runTerminalToolAsync(t *testing.T, tool fantasy.AgentTool, params TerminalParams) <-chan fantasy.ToolResponse {
	t.Helper()
	done := make(chan fantasy.ToolResponse, 1)
	go func() { done <- runTerminalTool(t, tool, params) }()
	return done
}

func awaitResponse(t *testing.T, done <-chan fantasy.ToolResponse) fantasy.ToolResponse {
	t.Helper()
	select {
	case resp := <-done:
		return resp
	case <-time.After(10 * time.Second):
		t.Fatal("the call did not return")
		return fantasy.ToolResponse{}
	}
}

func TestTerminalHandoverWaitsForTheUser(t *testing.T) {
	needsPOSIXShell(t)

	tool, terminals := newTerminalToolForTest(t)
	session := startAgentDriven(t, tool, "cat")

	done := runTerminalToolAsync(t, tool, TerminalParams{
		Action:      "handover",
		SessionID:   session.ID(),
		Description: "Type your password",
	})
	require.Eventually(t, func() bool { return !session.AgentDriven() }, 5*time.Second, 10*time.Millisecond,
		"the user gets the keyboard")

	// The user hands it back from the panel.
	session.HandToAgent("test-session")
	resp := awaitResponse(t, done)
	require.False(t, resp.IsError, resp.Content)
	require.Contains(t, resp.Content, "handed you the keyboard")

	require.Len(t, terminals.shown, 2, "the start and the handover reach the UI")
	handover := terminals.shown[1]
	require.Same(t, session, handover.Session)
	require.False(t, handover.AgentDriven)
	require.Equal(t, "Type your password", handover.Description)

	write := runTerminalTool(t, tool, TerminalParams{Action: "write", SessionID: session.ID(), Text: "back\r"})
	require.False(t, write.IsError, write.Content)
}

func TestTerminalHandoverWithoutWaitLocksTheAgentOut(t *testing.T) {
	needsPOSIXShell(t)

	tool, _ := newTerminalToolForTest(t)
	session := startAgentDriven(t, tool, "cat")

	resp := runTerminalTool(t, tool, TerminalParams{Action: "handover", SessionID: session.ID(), Wait: agentDriven()})
	require.False(t, resp.IsError, resp.Content)
	require.False(t, session.AgentDriven())

	for _, action := range []string{"write", "paste", "kill", "handover"} {
		resp := runTerminalTool(t, tool, TerminalParams{Action: action, SessionID: session.ID(), Text: "x"})
		require.True(t, resp.IsError, action)
		require.Contains(t, resp.Content, "the user holds the keyboard", action)
	}

	read := runTerminalTool(t, tool, TerminalParams{Action: "read", SessionID: session.ID()})
	require.False(t, read.IsError)
	require.Contains(t, read.Content, "The user holds the keyboard")
}

func TestTerminalStartReturnsWhenTheUserHandsOver(t *testing.T) {
	needsPOSIXShell(t)

	tool, _ := newTerminalToolForTest(t)
	done := runTerminalToolAsync(t, tool, TerminalParams{Action: "start", Command: "cat"})

	var session *shell.InteractiveSession
	require.Eventually(t, func() bool {
		var ok bool
		session, ok = shell.GetInteractiveSessionManager().Active()
		return ok
	}, 5*time.Second, 10*time.Millisecond)
	require.False(t, session.AgentDriven(), "a waiting start puts the user at the keyboard")

	session.HandToAgent("test-session")
	resp := awaitResponse(t, done)
	require.False(t, resp.IsError, resp.Content)
	require.Contains(t, resp.Content, "handed you the keyboard")
}

func TestTerminalTakeAsksTheUser(t *testing.T) {
	needsPOSIXShell(t)

	workingDir := t.TempDir()
	resetTerminalManager(t)

	// A shell the user opened themselves.
	user, err := shell.NewInteractiveSession(shell.InteractiveSessionOptions{Command: "cat", WorkingDir: workingDir})
	require.NoError(t, err)
	require.NoError(t, shell.GetInteractiveSessionManager().Register(user))

	denying := &denyingPermissionService{}
	resp := runTerminalTool(t, NewTerminalTool(denying, newFakeTerminalService(), workingDir, workingDir, nil),
		TerminalParams{Action: "take", SessionID: user.ID()})
	require.True(t, resp.IsError)
	require.Len(t, denying.requests, 1)
	require.Equal(t, "take", denying.requests[0].Action)
	require.Contains(t, denying.requests[0].Description, `"cat"`)
	require.Empty(t, user.Owner(), "a refused take leaves the terminal with the user")

	terminals := newFakeTerminalService()
	permissions := &mockBashPermissionService{Broker: pubsub.NewBroker[permission.PermissionRequest]()}
	tool := NewTerminalTool(permissions, terminals, workingDir, workingDir, nil)
	resp = runTerminalTool(t, tool, TerminalParams{Action: "take", SessionID: user.ID()})
	require.False(t, resp.IsError, resp.Content)
	require.Equal(t, "test-session", user.Owner())
	require.True(t, user.AgentDriven())
	require.Len(t, terminals.shown, 1)
	require.True(t, terminals.shown[0].AgentDriven, "the panel turns read-only")

	again := runTerminalTool(t, tool, TerminalParams{Action: "take", SessionID: user.ID()})
	require.False(t, again.IsError)
	require.Contains(t, again.Content, "already hold")

	write := runTerminalTool(t, tool, TerminalParams{Action: "write", SessionID: user.ID(), Text: "mine\r"})
	require.False(t, write.IsError, write.Content)
}

// TestTerminalToolGivesUpOnALostCall checks that a forwarded call nobody
// answers fails within its budget instead of stalling the agent, and that
// the client is told to stop.
func TestTerminalToolGivesUpOnALostCall(t *testing.T) {
	resetTerminalManager(t)
	slack := terminalCallSlack
	terminalCallSlack = 100 * time.Millisecond
	t.Cleanup(func() { terminalCallSlack = slack })

	server := terminal.NewService()
	server.SetRouter(func(string, string) (string, error) { return "client", nil })
	calls := server.SubscribeCalls(t.Context())
	permissions := &mockBashPermissionService{Broker: pubsub.NewBroker[permission.PermissionRequest]()}
	tool := NewTerminalTool(permissions, server, t.TempDir(), t.TempDir(), nil)

	resp := runTerminalTool(t, tool, TerminalParams{Action: "read"})
	require.True(t, resp.IsError)
	require.Contains(t, resp.Content, "did not answer")

	var ops []string
	for range 2 {
		select {
		case ev := <-calls:
			ops = append(ops, ev.Payload.Op)
		case <-time.After(5 * time.Second):
			t.Fatal("the call and its cancel were not published")
		}
	}
	require.Equal(t, []string{"read", terminal.OpCancel}, ops)
}

func TestTerminalCallBudget(t *testing.T) {
	waits, noWait := true, false
	require.Equal(t, terminalStartWaitBudget+terminalCallSlack, terminalCallBudget("start", TerminalParams{}))
	require.Equal(t, terminalStartWaitBudget+terminalCallSlack, terminalCallBudget("handover", TerminalParams{Wait: &waits}))
	require.Equal(t, terminalCallSlack, terminalCallBudget("start", TerminalParams{Wait: &noWait}))
	require.Equal(t, 7*time.Second+terminalCallSlack, terminalCallBudget("read", TerminalParams{WaitSeconds: 7}))
	require.Equal(t, TerminalMaxReadWait+terminalCallSlack, terminalCallBudget("read", TerminalParams{WaitSeconds: 1 << 62}), "no overflow")
	require.Equal(t, terminalCallSlack, terminalCallBudget("write", TerminalParams{}))
}

func TestLineEditsReassemblesSplitWrites(t *testing.T) {
	// One write leaves a half-typed line pending...
	submitted, pending := lineEdits(typedLine{}, "cu")
	require.Empty(t, submitted)
	require.Equal(t, typedLine{line: "cu"}, pending)

	// ...and the next write's fragment is judged against it, so the
	// command the shell will actually run is checked whole.
	submitted, pending = lineEdits(pending, "rl example.com\r")
	require.Equal(t, []string{"curl example.com"}, submitted)
	require.Equal(t, typedLine{}, pending)
}

func TestLineEditsModelsLineEditing(t *testing.T) {
	// Backspace erases the character before the cursor.
	_, line := lineEdits(typedLine{line: "curl"}, "\x7f\x7f")
	require.Equal(t, typedLine{line: "cu"}, line)

	// Ctrl-c and ctrl-u discard the line.
	_, line = lineEdits(typedLine{line: "curl"}, "\x03")
	require.Equal(t, typedLine{}, line)
	_, line = lineEdits(typedLine{line: "curl"}, "\x15")
	require.Equal(t, typedLine{}, line)

	// Ctrl-w kills the last word and the whitespace before it.
	_, line = lineEdits(typedLine{line: "curl example.com"}, "\x17")
	require.Equal(t, typedLine{line: "curl "}, line)

	// A newline submits the line like a carriage return.
	submitted, _ := lineEdits(typedLine{line: "curl"}, " example.com\n")
	require.Equal(t, []string{"curl example.com"}, submitted)
}

func TestLineEditsDropsEscapeSequences(t *testing.T) {
	// An escape sequence never enters the line a shell reads, so a write
	// that hides the command behind one is still checked without it.
	submitted, line := lineEdits(typedLine{}, "\x1b[Ccurl example.com\r")
	require.Equal(t, []string{"curl example.com"}, submitted)
	require.Equal(t, typedLine{}, line)

	// The sequence split across writes is dropped the same way.
	_, line = lineEdits(typedLine{}, "\x1b")
	require.Equal(t, typedLine{esc: escStart}, line)
	submitted, line = lineEdits(line, "[Ccurl example.com\r")
	require.Equal(t, []string{"curl example.com"}, submitted)
	require.Equal(t, typedLine{}, line)

	// An operating system command ends at BEL.
	submitted, line = lineEdits(typedLine{line: "cu"}, "\x1b]0;title\x07rl example.com\r")
	require.Equal(t, []string{"curl example.com"}, submitted)
	require.Equal(t, typedLine{}, line)

	// A two-byte escape drops its second byte too.
	submitted, line = lineEdits(typedLine{line: "cu"}, "\x1bbl example.com\r")
	require.Equal(t, []string{"cul example.com"}, submitted)
	require.Equal(t, typedLine{}, line)
}

func TestApplyTypedKey(t *testing.T) {
	// Enter submits the line as it stands.
	next, submitted := applyTypedKey(typedLine{line: "cu"}, "enter")
	require.Equal(t, typedLine{}, next)
	require.Equal(t, "cu", submitted)

	// Backspace erases, ctrl-c and ctrl-u discard, ctrl-w kills the word.
	next, _ = applyTypedKey(typedLine{line: "cu"}, "backspace")
	require.Equal(t, typedLine{line: "c"}, next)
	next, _ = applyTypedKey(typedLine{line: "cu"}, "ctrl+u")
	require.Equal(t, typedLine{}, next)
	next, _ = applyTypedKey(typedLine{line: "curl example.com"}, "Ctrl+W")
	require.Equal(t, typedLine{line: "curl "}, next)

	// A printable key is text, with or without modifiers.
	next, _ = applyTypedKey(typedLine{line: "cu"}, "r")
	require.Equal(t, typedLine{line: "cur"}, next)
	next, _ = applyTypedKey(typedLine{line: "cur"}, "space")
	require.Equal(t, typedLine{line: "cur "}, next)

	// Ctrl keys and cursor keys leave the line alone: neither can remove
	// text from it, so the tracked line keeps erring toward blocking.
	for _, key := range []string{"ctrl+d", "up", "tab", "delete", "f5", "shift+tab", "home"} {
		next, _ = applyTypedKey(typedLine{line: "cu"}, key)
		require.Equal(t, typedLine{line: "cu"}, next, key)
	}
}

func TestCheckTypedInputBlocksAssembledCommands(t *testing.T) {
	tool := terminalTool{
		pendingLines: csync.NewMap[string, typedLine](),
		pendingMu:    &sync.Mutex{},
	}
	funcs := blockFuncs(resolveBlockedCommands(nil))
	key := "chat\x00session"

	// A fragment is harmless on its own and stays pending.
	require.NoError(t, tool.checkTypedInput(key, TerminalParams{Action: "write", Text: "cu"}, funcs))
	pending, _ := tool.pendingLines.Get(key)
	require.Equal(t, typedLine{line: "cu"}, pending)

	// The fragment that completes the command is blocked whole, and the
	// pending line is left as it was: nothing was sent.
	require.ErrorIs(t, tool.checkTypedInput(key, TerminalParams{Action: "write", Text: "rl example.com\r"}, funcs), shell.ErrCommandBlocked)
	pending, _ = tool.pendingLines.Get(key)
	require.Equal(t, typedLine{line: "cu"}, pending, "a blocked write sends nothing, so the line is unchanged")

	// Typing the characters as named keys is not a way around it.
	require.ErrorIs(t, tool.checkTypedInput(key, TerminalParams{Action: "write", Keys: []string{"r", "l"}}, funcs), shell.ErrCommandBlocked)

	// Backspacing the fragments away opens the line for a harmless one.
	require.NoError(t, tool.checkTypedInput(key, TerminalParams{Action: "write", Text: "\x7f\x7f"}, funcs))
	require.NoError(t, tool.checkTypedInput(key, TerminalParams{Action: "write", Text: "cut example.com\r"}, funcs))
	pending, _ = tool.pendingLines.Get(key)
	require.Equal(t, typedLine{}, pending)

	// Input that does not parse as a shell command still passes, alone or
	// reassembled: it is input for something else, like a REPL.
	require.NoError(t, tool.checkTypedInput(key, TerminalParams{Action: "write", Text: "print('cu"}, funcs))
	require.NoError(t, tool.checkTypedInput(key, TerminalParams{Action: "write", Text: "rl')\r"}, funcs))
}

func TestTerminalInputChecksAssembledCommands(t *testing.T) {
	needsPOSIXShell(t)

	workingDir := t.TempDir()
	resetTerminalManager(t)

	session, err := shell.GetInteractiveSessionManager().Start(shell.InteractiveSessionOptions{
		Command:     "cat",
		WorkingDir:  workingDir,
		Owner:       "test-session",
		AgentDriven: true,
	})
	require.NoError(t, err)

	permissions := &grantingPermissionService{}
	tool := NewTerminalTool(permissions, newFakeTerminalService(), workingDir, workingDir, nil)

	// The first fragment is harmless on its own and goes through.
	first := runTerminalTool(t, tool, TerminalParams{Action: "write", SessionID: session.ID(), Text: "cu", SettleMs: 1})
	require.False(t, first.IsError, first.Content)
	require.Len(t, permissions.requests, 1)

	// The fragment that completes a blocked command is judged against the
	// line the shell is already holding, before any prompt.
	second := runTerminalTool(t, tool, TerminalParams{Action: "write", SessionID: session.ID(), Text: "rl example.com\r", SettleMs: 1})
	require.True(t, second.IsError)
	require.Contains(t, second.Content, "blocked")
	require.Len(t, permissions.requests, 1, "a blocked command never reaches a prompt, so yolo mode cannot approve it")

	// Typing the command one character per key is not a way around it.
	chars := runTerminalTool(t, tool, TerminalParams{Action: "write", SessionID: session.ID(), Keys: []string{"r", "l"}, SettleMs: 1})
	require.True(t, chars.IsError)
	require.Contains(t, chars.Content, "blocked")
	require.Len(t, permissions.requests, 1)
}
