package acp

import (
	"context"
	"runtime"

	acp "github.com/coder/acp-go-sdk"

	"github.com/charmbracelet/crush/internal/agent/tools"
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
		tools.HostRun:   caps.Terminal,
	}
	if !can[tools.HostRead] && !can[tools.HostWrite] && !can[tools.HostRun] {
		return nil
	}
	return &host{a: a, s: s, can: can}
}

// ops lists what the host does.
func (h *host) ops() []tools.HostOp {
	var ops []tools.HostOp
	for _, op := range []tools.HostOp{tools.HostRead, tools.HostWrite, tools.HostRun} {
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
	name, args := "sh", []string{"-c", req.Command}
	if runtime.GOOS == "windows" {
		name, args = "cmd", []string{"/C", req.Command}
	}
	create := acp.CreateTerminalRequest{SessionId: sid, Command: name, Args: args}
	if req.WorkingDir != "" {
		create.Cwd = new(req.WorkingDir)
	}
	if req.OutputLimit > 0 {
		create.OutputByteLimit = new(int64(req.OutputLimit))
	}
	term, err := h.a.conn.CreateTerminal(ctx, create)
	if err != nil {
		return tools.CommandResult{}, err
	}
	id := term.TerminalId
	// The terminal goes once the command is over, even when the call was
	// cancelled; the client keeps showing what it ran.
	defer func() {
		_, _ = h.a.conn.ReleaseTerminal(h.a.ctx, acp.ReleaseTerminalRequest{SessionId: sid, TerminalId: id})
	}()
	h.s.showTerminal(req.ToolCallID, string(id))

	exit, err := h.a.conn.WaitForTerminalExit(ctx, acp.WaitForTerminalExitRequest{SessionId: sid, TerminalId: id})
	if err != nil {
		if ctx.Err() != nil {
			_, _ = h.a.conn.KillTerminal(h.a.ctx, acp.KillTerminalRequest{SessionId: sid, TerminalId: id})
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

// showTerminal shows the client's terminal in the tool call running in it,
// in place of the output Crush would show.
func (s *session) showTerminal(toolCallID, terminalID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	call := s.calls[toolCallID]
	if call == nil {
		// A subagent's tool call: the client does not know it.
		return
	}
	call.terminal = terminalID
	s.sendLocked(acp.UpdateToolCall(acp.ToolCallId(toolCallID),
		acp.WithUpdateStatus(acp.ToolCallStatusInProgress),
		acp.WithUpdateContent([]acp.ToolCallContent{acp.ToolTerminalRef(terminalID)}),
	))
}
