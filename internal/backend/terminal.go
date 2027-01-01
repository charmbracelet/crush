package backend

import (
	"context"

	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/redact"
	"github.com/charmbracelet/crush/internal/shell"
	"github.com/charmbracelet/crush/internal/terminal"
)

// RespondTerminal resolves a terminal call the agent forwarded to
// clientID with the result of running it on the client's machine. The
// returned bool reports whether such a call was waiting.
func (b *Backend) RespondTerminal(workspaceID, clientID string, req proto.TerminalResult) (bool, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return false, err
	}
	if ws.App == nil || ws.Terminal == nil {
		return false, nil
	}
	return ws.Terminal.Respond(req.CallID, clientID, terminal.Result{
		Content:  req.Content,
		Metadata: req.Metadata,
		IsError:  req.IsError,
	}), nil
}

// RecordShellCommand stores a shell command the user ran on the client's
// machine as a message in the session, the way commands run here are.
func (b *Backend) RecordShellCommand(ctx context.Context, workspaceID, sessionID string, req proto.ShellCommandRecord) error {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return err
	}
	if ws.App == nil || ws.Messages == nil {
		return nil
	}
	var dataDir string
	if ws.Cfg != nil {
		opts := ws.Cfg.Config().Options
		dataDir = opts.DataDirectory
		ctx = redact.WithEnabled(ctx, opts.SecretsRedacted())
	}
	return shell.PersistOutput(ctx, ws.Messages, sessionID, req.Command, req.Output, req.ExitCode, dataDir)
}

// AttachTerminalHost records that an event stream of clientID comes from a
// TUI that can open the agent's interactive terminals. Only such clients
// are routed terminal calls.
func (b *Backend) AttachTerminalHost(workspaceID, clientID string) {
	b.addTerminalStreams(workspaceID, clientID, 1)
}

// DetachTerminalHost undoes [Backend.AttachTerminalHost] when the stream
// ends.
func (b *Backend) DetachTerminalHost(workspaceID, clientID string) {
	b.addTerminalStreams(workspaceID, clientID, -1)
}

func (b *Backend) addTerminalStreams(workspaceID, clientID string, delta int) {
	ws, ok := b.workspaces.Get(workspaceID)
	if !ok {
		return
	}
	ws.clientsMu.Lock()
	defer ws.clientsMu.Unlock()
	if cs, ok := ws.clients[clientID]; ok {
		cs.terminalStreams = max(cs.terminalStreams+delta, 0)
		cs.tui = true
	}
}

// recheckSignIns ends the calls that wait for a sign-in nobody is left to ask
// for. It must not be called with clientsMu held.
func (ws *Workspace) recheckSignIns() {
	if ws.App != nil && ws.MCPManager != nil {
		ws.MCPManager.RecheckSignIns()
	}
}

// AttachTerminalViewer records that an event stream of clientID comes from
// a client that shows terminals but cannot run them. While one is attached,
// the server runs the agent's terminals itself when no TUI can.
func (b *Backend) AttachTerminalViewer(workspaceID, clientID string) {
	b.addViewStreams(workspaceID, clientID, 1)
}

// DetachTerminalViewer undoes [Backend.AttachTerminalViewer] when the
// stream ends.
func (b *Backend) DetachTerminalViewer(workspaceID, clientID string) {
	b.addViewStreams(workspaceID, clientID, -1)
}

func (b *Backend) addViewStreams(workspaceID, clientID string, delta int) {
	ws, ok := b.workspaces.Get(workspaceID)
	if !ok {
		return
	}
	ws.clientsMu.Lock()
	defer ws.clientsMu.Unlock()
	if cs, ok := ws.clients[clientID]; ok {
		cs.viewStreams = max(cs.viewStreams+delta, 0)
	}
	ws.updateTerminalViewersLocked()
}

// updateTerminalViewersLocked lets the agent's terminals open in this process
// while a viewer can show them. It is called with clientsMu held.
func (ws *Workspace) updateTerminalViewersLocked() {
	if ws.App != nil && ws.Terminal != nil {
		ws.Terminal.SetAvailable(ws.hasTerminalViewerLocked())
	}
}

func (ws *Workspace) hasTerminalViewerLocked() bool {
	for _, cs := range ws.clients {
		if cs.streams > 0 && cs.viewStreams > 0 {
			return true
		}
	}
	return false
}

// runsTerminalsOf reports whether a terminal of the chat session that its
// agent may see is still running here.
func (ws *Workspace) runsTerminalsOf(sessionID string) bool {
	ws.terminalsMu.Lock()
	defer ws.terminalsMu.Unlock()
	for _, t := range ws.terminals {
		if p := t.proto(); p.SessionID == sessionID && !p.Exited && !p.Private {
			return true
		}
	}
	return false
}

// hasPromptClient reports whether a TUI, the only client that answers ssh and gpg prompts, is attached.
func (ws *Workspace) hasPromptClient() bool {
	ws.clientsMu.Lock()
	defer ws.clientsMu.Unlock()
	for _, cs := range ws.clients {
		if cs.terminalStreams > 0 {
			return true
		}
	}
	return false
}

// hasTUI reports whether a TUI is attached, or may be back within its grace.
func (ws *Workspace) hasTUI() bool {
	ws.clientsMu.Lock()
	defer ws.clientsMu.Unlock()
	for _, cs := range ws.clients {
		if cs.tui {
			return true
		}
	}
	return false
}

// terminalClient picks the client whose machine runs the agent's terminal
// calls for a chat session: the one that served the session last while it
// stays connected, since the terminals it started only exist there, or
// else a client viewing the session. Only TUIs qualify: an API client that
// follows the session, such as an editor plugin, would never answer. Ties
// go to the lowest client ID so the pick is stable.
//
// When no TUI can, the server runs the calls itself ([terminal.Here]) for
// the clients that show terminals but cannot run them. It also does so for a
// session whose terminal it still runs, be it the agent's or one the user
// opened, or while such a client is attached. A session whose commands run in
// an editor's terminals stays in that editor: the agent is refused, and turns
// to bash, which runs there.
func (ws *Workspace) terminalClient(sessionID, preferred string) (string, error) {
	if ws.runsTerminalsOf(sessionID) {
		return terminal.Here, nil
	}
	ws.clientsMu.Lock()
	defer ws.clientsMu.Unlock()
	if cs, ok := ws.clients[preferred]; ok && runsTerminals(cs) {
		return preferred, nil
	}
	var picked string
	for id, cs := range ws.clients {
		if runsTerminals(cs) && cs.currentSessionID == sessionID && (picked == "" || id < picked) {
			picked = id
		}
	}
	if picked != "" {
		return picked, nil
	}
	if ws.hasTerminalViewerLocked() && !runsInEditor(sessionID) {
		return terminal.Here, nil
	}
	return "", terminal.ErrUnavailable
}

// runsInEditor reports whether an editor runs the session's commands in its
// own terminals.
func runsInEditor(sessionID string) bool {
	host := tools.HostOf(sessionID)
	return host != nil && host.Can(tools.HostRun)
}

// runsTerminals reports whether a client runs the agent's terminals on its
// machine: a TUI that did not ask the server to run them for it.
func runsTerminals(cs *clientState) bool {
	return cs.terminalStreams > 0 && cs.viewStreams == 0
}
