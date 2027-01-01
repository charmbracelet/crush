package backend

import (
	"context"
	"errors"
	"io"
	"slices"
	"sync"

	"github.com/google/uuid"

	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/pubsub"
)

// ErrHostGone is returned by a host call whose client went away before it
// answered.
var ErrHostGone = errors.New("the editor hosting the session's tools went away")

// SetSessionHost makes a client the host of a session's tools for the ops
// it does (see [tools.Host]): its tools then ask the client, over its
// event stream, to read and write files or run commands. No ops stop the
// client hosting the session; a client cannot stop another's.
func (b *Backend) SetSessionHost(workspaceID, sessionID, clientID string, ops []string) error {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return err
	}
	if _, err := validateClientID(clientID); err != nil {
		return err
	}
	if len(ops) == 0 {
		if h, ok := tools.HostOf(sessionID).(*hostProxy); ok && h.clientID == clientID {
			tools.SetHost(sessionID, nil)
		}
		ws.recheckSignIns()
		ws.disownIfClear(sessionID)
		return nil
	}
	ws.ownSession(sessionID, clientID)
	tools.SetHost(sessionID, &hostProxy{ws: ws, sessionID: sessionID, clientID: clientID, ops: ops})
	ws.recheckSignIns()
	return nil
}

// signInSession returns the top-level session of the call under ctx, and
// whether its user can be asked to sign in to an MCP server: by a TUI, or by
// the session's own host.
func (ws *Workspace) signInSession(ctx context.Context) (string, bool) {
	sessionID, _ := rootSessionID(ctx, ws, tools.GetSessionFromContext(ctx))
	return sessionID, signsIn(sessionID) || ws.hasTUI()
}

// signsIn reports whether the session's host signs the user in to MCP servers.
func signsIn(sessionID string) bool {
	host := tools.HostOf(sessionID)
	return host != nil && host.Can(tools.HostSignIn)
}

// RespondHost answers a host call with the result from clientID. It
// reports false when no such call waits on that client.
func (b *Backend) RespondHost(workspaceID, callID, clientID string, res proto.HostResult) (bool, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return false, err
	}
	return ws.hostCalls().respond(callID, clientID, res), nil
}

// HostOutput passes on output a client sends for a host call that streams
// it. It reports false when no such call waits on that client.
func (b *Backend) HostOutput(workspaceID, callID, clientID, chunk string) (bool, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return false, err
	}
	return ws.hostCalls().output(callID, clientID, chunk), nil
}

// hostProxy is a [tools.Host] in another process: a client of the server.
type hostProxy struct {
	ws        *Workspace
	sessionID string
	clientID  string
	ops       []string
}

func (h *hostProxy) Can(op tools.HostOp) bool { return slices.Contains(h.ops, string(op)) }

func (h *hostProxy) ReadTextFile(ctx context.Context, path string) (string, error) {
	res, err := h.call(ctx, proto.HostCall{Op: string(tools.HostRead), Path: path})
	return res.Content, err
}

func (h *hostProxy) WriteTextFile(ctx context.Context, path, content string) error {
	_, err := h.call(ctx, proto.HostCall{Op: string(tools.HostWrite), Path: path, Content: content})
	return err
}

func (h *hostProxy) RunCommand(ctx context.Context, req tools.CommandRequest) (tools.CommandResult, error) {
	res, err := h.callStreaming(ctx, proto.HostCall{Op: string(tools.HostRun), Command: &req, Stream: req.Output != nil}, req.Output)
	if err != nil || res.Command == nil {
		return tools.CommandResult{}, cmpErr(err, errors.New("the editor returned no command result"))
	}
	return *res.Command, nil
}

func cmpErr(errs ...error) error {
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

// call sends the call to the client and waits for its answer. A call that
// ends first tells the client to stop.
func (h *hostProxy) call(ctx context.Context, call proto.HostCall) (proto.HostResult, error) {
	return h.callStreaming(ctx, call, nil)
}

// callStreaming is call, passing the output the client sends as it comes
// on to output.
func (h *hostProxy) callStreaming(ctx context.Context, call proto.HostCall, output io.Writer) (proto.HostResult, error) {
	call.ID = uuid.NewString()
	call.ClientID = h.clientID
	call.SessionID = h.sessionID
	calls := h.ws.hostCalls()
	answer := calls.add(call.ID, h.clientID, output)
	defer calls.remove(call.ID)
	h.ws.SendEvent(pubsub.Event[proto.HostCall]{Type: pubsub.CreatedEvent, Payload: call})
	select {
	case res, ok := <-answer:
		if !ok {
			return proto.HostResult{}, ErrHostGone
		}
		if res.Error != "" {
			return res, errors.New(res.Error)
		}
		return res, nil
	case <-ctx.Done():
		h.ws.SendEvent(pubsub.Event[proto.HostCall]{Type: pubsub.CreatedEvent, Payload: proto.HostCall{
			ID: call.ID, ClientID: h.clientID, SessionID: h.sessionID, Op: proto.HostCallCancel,
		}})
		return proto.HostResult{}, ctx.Err()
	}
}

// hostCallSet holds the host calls waiting on their clients.
type hostCallSet struct {
	mu      sync.Mutex
	pending map[string]hostCallWait
}

type hostCallWait struct {
	clientID string
	answer   chan proto.HostResult
	output   io.Writer
}

func (s *hostCallSet) add(id, clientID string, output io.Writer) <-chan proto.HostResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pending == nil {
		s.pending = make(map[string]hostCallWait)
	}
	answer := make(chan proto.HostResult, 1)
	s.pending[id] = hostCallWait{clientID: clientID, answer: answer, output: output}
	return answer
}

// output passes on output of a call that streams it. It reports false
// when no such call waits on clientID.
func (s *hostCallSet) output(id, clientID, chunk string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	w, ok := s.pending[id]
	if !ok || w.clientID != clientID || w.output == nil {
		return false
	}
	_, _ = io.WriteString(w.output, chunk)
	return true
}

func (s *hostCallSet) remove(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.pending, id)
}

func (s *hostCallSet) respond(id, clientID string, res proto.HostResult) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	w, ok := s.pending[id]
	if !ok || w.clientID != clientID {
		return false
	}
	delete(s.pending, id)
	w.answer <- res
	return true
}

func (s *hostCallSet) isPending(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.pending[id]
	return ok
}

// ClientCallPending reports whether the agent still waits for a client to
// answer a terminal or host call.
func (b *Backend) ClientCallPending(workspaceID, callID string) bool {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return false
	}
	return ws.hostCalls().isPending(callID) || ws.App != nil && ws.Terminal != nil && ws.Terminal.Pending(callID)
}

// dropClient fails the calls waiting on a client that went away.
func (s *hostCallSet) dropClient(clientID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, w := range s.pending {
		if w.clientID == clientID {
			delete(s.pending, id)
			close(w.answer)
		}
	}
}

// hostCalls returns the workspace's host calls, creating them on first use.
func (ws *Workspace) hostCalls() *hostCallSet {
	ws.hostCallsOnce.Do(func() { ws.hostCallSet = &hostCallSet{} })
	return ws.hostCallSet
}
