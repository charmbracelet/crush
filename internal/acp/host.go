package acp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/proto"
)

// host is the client a session runs in, doing the work of Crush's tools
// that the client offered to do: reading the files it has open, writing
// them, and running commands in its terminals.
type host struct {
	a *agent
	s *session
	// can is what the client offered.
	can map[tools.HostOp]bool
}

// newHost returns the host of s, or nil when the client offered nothing.
func (a *agent) newHost(s *session) *host {
	a.mu.Lock()
	caps := a.caps
	a.mu.Unlock()
	can := map[tools.HostOp]bool{
		tools.HostRead:  caps.Fs.ReadTextFile,
		tools.HostWrite: caps.Fs.WriteTextFile,
		tools.HostShell: caps.Terminal,
	}
	if !can[tools.HostRead] && !can[tools.HostWrite] && !can[tools.HostShell] {
		return nil
	}
	return &host{a: a, s: s, can: can}
}

// ops lists what the host does.
func (h *host) ops() []tools.HostOp {
	var ops []tools.HostOp
	for _, op := range []tools.HostOp{tools.HostRead, tools.HostWrite, tools.HostShell} {
		if h.can[op] {
			ops = append(ops, op)
		}
	}
	return ops
}

func (h *host) Can(op tools.HostOp) bool { return h.can[op] }

func (h *host) ReadTextFile(ctx context.Context, path string) (string, error) {
	resp, err := h.a.conn.ReadTextFile(ctx, acp.ReadTextFileRequest{SessionId: acp.SessionId(h.s.id), Path: path})
	return resp.Content, err
}

func (h *host) WriteTextFile(ctx context.Context, path, content string) error {
	_, err := h.a.conn.WriteTextFile(ctx, acp.WriteTextFileRequest{SessionId: acp.SessionId(h.s.id), Path: path, Content: content})
	return err
}

// RunCommand runs the command in a terminal of the client, shown in the
// tool call that runs it, and waits for it to end. A call that ends first
// kills it.
func (h *host) RunCommand(ctx context.Context, req tools.CommandRequest) (tools.CommandResult, error) {
	sid := acp.SessionId(h.s.id)
	exe, err := os.Executable()
	if err != nil {
		return tools.CommandResult{}, err
	}
	// Crush reads .env where it starts, which must not be the project's. The
	// command still runs in its working directory, which Env carries.
	create := acp.CreateTerminalRequest{
		SessionId: sid, Command: exe, Args: []string{tools.HostedShellCommand}, Cwd: new(filepath.Dir(exe)),
	}
	for _, kv := range req.Env {
		if name, value, ok := strings.Cut(kv, "="); ok {
			create.Env = append(create.Env, acp.EnvVariable{Name: name, Value: value})
		}
	}
	if req.OutputLimit > 0 {
		create.OutputByteLimit = new(int64(req.OutputLimit))
	}
	id, err := h.createTerminal(ctx, create)
	if err != nil {
		return tools.CommandResult{}, err
	}
	// The terminal goes once the command is over, even when the call was
	// cancelled; the client keeps showing what it ran.
	defer func() {
		h.s.forgetTerminal(req.ToolCallID)
		_, _ = h.a.conn.ReleaseTerminal(h.a.ctx, acp.ReleaseTerminalRequest{SessionId: sid, TerminalId: id})
	}()
	h.s.showTerminal(req.ToolCallID, string(id))

	var exit acp.WaitForTerminalExitResponse
	if req.Output != nil {
		exit, err = h.stream(ctx, sid, id, req.Output)
	} else {
		exit, err = h.a.conn.WaitForTerminalExit(ctx, acp.WaitForTerminalExitRequest{SessionId: sid, TerminalId: id})
	}
	if err != nil {
		if ctx.Err() != nil {
			h.killTerminal(id)
		}
		return tools.CommandResult{}, err
	}
	out, err := h.a.conn.TerminalOutput(ctx, acp.TerminalOutputRequest{SessionId: sid, TerminalId: id})
	if err != nil {
		return tools.CommandResult{}, err
	}
	res := tools.CommandResult{Output: out.Output, Truncated: out.Truncated}
	if exit.ExitCode != nil {
		res.ExitCode = new(int(*exit.ExitCode))
	}
	if exit.Signal != nil {
		res.Signal = *exit.Signal
	}
	return res, nil
}

// createTerminal starts a command in a terminal of the client. The client may
// start it although ctx has ended by the time it answers, so the answer is
// waited for regardless, and the command killed then.
func (h *host) createTerminal(ctx context.Context, req acp.CreateTerminalRequest) (acp.TerminalId, error) {
	type answer struct {
		term acp.CreateTerminalResponse
		err  error
	}
	answered := make(chan answer, 1)
	go func() {
		term, err := h.a.conn.CreateTerminal(h.a.ctx, req)
		answered <- answer{term, err}
	}()
	select {
	case a := <-answered:
		return a.term.TerminalId, a.err
	case <-ctx.Done():
		go func() {
			if a := <-answered; a.err == nil {
				h.killTerminal(a.term.TerminalId)
				_, _ = h.a.conn.ReleaseTerminal(h.a.ctx, acp.ReleaseTerminalRequest{SessionId: req.SessionId, TerminalId: a.term.TerminalId})
			}
		}()
		return "", ctx.Err()
	}
}

func (h *host) killTerminal(id acp.TerminalId) {
	_, _ = h.a.conn.KillTerminal(h.a.ctx, acp.KillTerminalRequest{SessionId: acp.SessionId(h.s.id), TerminalId: id})
}

// showTerminal shows the client's terminal in the tool call running in it,
// in place of the output Crush would show.
func (s *session) showTerminal(toolCallID, terminalID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	call := s.calls[toolCallID]
	if call == nil {
		// The call's own event is still to come, or never does: a subagent's
		// is not one the client knows.
		s.terminals[toolCallID] = terminalID
		return
	}
	s.showTerminalLocked(toolCallID, call, terminalID)
}

// forgetTerminal drops a terminal about to be released that its tool call has
// not shown. The client would not know it any more, so the call shows the
// output Crush has instead.
func (s *session) forgetTerminal(toolCallID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.terminals, toolCallID)
}

func (s *session) showTerminalLocked(toolCallID string, call *toolCall, terminalID string) {
	call.terminal = terminalID
	// The call of a background job can be over by now, and stays that way.
	if call.status == acp.ToolCallStatusPending {
		call.status = acp.ToolCallStatusInProgress
	}
	s.sendLocked(acp.UpdateToolCall(acp.ToolCallId(toolCallID),
		acp.WithUpdateStatus(call.status),
		acp.WithUpdateContent([]acp.ToolCallContent{acp.ToolTerminalRef(terminalID)}),
	))
}

// hostCall does what Crush, over its server, asked the client to do for a
// session's tools, and answers it.
func (a *agent) hostCall(ctx context.Context, w *workspace, call proto.HostCall) {
	var res proto.HostResult
	h := a.hostOf(call.SessionID)
	var err error
	switch {
	case h == nil:
		err = errors.New("the session is not open in this editor")
	case call.Op == string(tools.HostRead):
		res.Content, err = h.ReadTextFile(ctx, call.Path)
	case call.Op == string(tools.HostWrite):
		err = h.WriteTextFile(ctx, call.Path, call.Content)
	case call.Op == string(tools.HostShell) && call.Command != nil:
		req := *call.Command
		if call.Stream {
			req.Output = hostOutput(func(chunk string) error { return w.p.HostOutput(ctx, call.ID, chunk) })
		}
		var cmd tools.CommandResult
		cmd, err = h.RunCommand(ctx, req)
		res.Command = &cmd
	default:
		err = fmt.Errorf("unknown host call %q", call.Op)
	}
	if ctx.Err() != nil {
		// Crush gave up on the call.
		return
	}
	if err != nil {
		res = proto.HostResult{Error: err.Error()}
	}
	if err := w.p.AnswerHost(a.ctx, call.ID, res); err != nil {
		slog.Warn("Failed to answer a host call", "op", call.Op, "error", err)
	}
}

// hostOf returns the host of an open session.
func (a *agent) hostOf(sessionID string) *host {
	s := a.lookup(sessionID)
	if s == nil {
		return nil
	}
	s.mu.Lock()
	hosted := s.hosted
	s.mu.Unlock()
	if !hosted {
		return nil
	}
	return a.newHost(s)
}

// stream passes a terminal's output on to w as it grows, until its command
// exits.
func (h *host) stream(ctx context.Context, sid acp.SessionId, id acp.TerminalId, w io.Writer) (acp.WaitForTerminalExitResponse, error) {
	type exited struct {
		resp acp.WaitForTerminalExitResponse
		err  error
	}
	waited := make(chan exited, 1)
	go func() {
		resp, err := h.a.conn.WaitForTerminalExit(ctx, acp.WaitForTerminalExitRequest{SessionId: sid, TerminalId: id})
		waited <- exited{resp, err}
	}()
	var sent string
	flush := func() {
		out, err := h.a.conn.TerminalOutput(ctx, acp.TerminalOutputRequest{SessionId: sid, TerminalId: id})
		if err != nil {
			return
		}
		// ponytail: once the terminal drops the start of a long output, what
		// follows the last line sent is found again by searching for it;
		// output repeating that line can be passed on twice.
		next := out.Output
		cut := out.Truncated && sent == ""
		if !strings.HasPrefix(next, sent) {
			tail := sent[strings.LastIndexByte(strings.TrimSuffix(sent, "\n"), '\n')+1:]
			if i := strings.LastIndex(next, tail); tail != "" && i >= 0 {
				next = next[i+len(tail):]
			} else {
				cut = out.Truncated
			}
		} else {
			next = next[len(sent):]
		}
		if cut {
			next = "[earlier output was cut]\n" + next
		}
		if next != "" {
			_, _ = io.WriteString(w, next)
		}
		sent = out.Output
	}
	tick := time.NewTicker(streamInterval)
	defer tick.Stop()
	for {
		select {
		case e := <-waited:
			if e.err == nil {
				flush()
			}
			return e.resp, e.err
		case <-tick.C:
			flush()
		}
	}
}

// streamInterval is how often a background command's output is passed on.
const streamInterval = 250 * time.Millisecond

// hostOutput passes a command's output on to Crush as it comes.
type hostOutput func(chunk string) error

func (f hostOutput) Write(p []byte) (int, error) {
	if err := f(string(p)); err != nil {
		return 0, err
	}
	return len(p), nil
}
