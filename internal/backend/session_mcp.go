package backend

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"

	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/proto"
)

// SetSessionMCP sets the MCP servers a front end added for one session of
// the workspace, keyed by the names the front end gave them, in place of
// the ones it set before. Sessions that add the same server share one copy
// of it, which stops once none of them uses it. The servers are never
// written to the user's config, and only the sessions that added them get
// their tools. An empty set releases the session's servers.
func (b *Backend) SetSessionMCP(workspaceID, sessionID string, servers map[string]config.MCPConfig) error {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return err
	}
	if err := ws.setSessionMCP(sessionID, servers); err != nil {
		return err
	}
	ws.disownIfClear(sessionID)
	return nil
}

func (ws *Workspace) setSessionMCP(sessionID string, servers map[string]config.MCPConfig) error {
	cfg := ws.Cfg
	if cfg == nil {
		return nil
	}
	want := make(map[string]config.MCPConfig, len(servers))
	for name, m := range servers {
		want[sessionMCPName(ws.ID, name, m)] = m
	}

	// A shared server must not stop for one session while it starts for
	// another.
	ws.sessionMCPMu.Lock()
	defer ws.sessionMCPMu.Unlock()
	for name, m := range cfg.Overrides().SessionMCP {
		if _, kept := want[name]; kept || !slices.Contains(m.Sessions, sessionID) {
			continue
		}
		if !cfg.RemoveSessionMCP(name, sessionID) {
			continue
		}
		if err := ws.MCPManager.DisableSingle(name); err != nil {
			slog.Warn("Failed to stop session MCP server", "name", name, "error", err)
		}
	}
	for name, m := range want {
		if !cfg.AddSessionMCP(name, sessionID, m) {
			continue
		}
		ws.runMu.Lock()
		if ws.closing {
			ws.runMu.Unlock()
			return ErrWorkspaceClosing
		}
		ws.runWG.Add(1)
		ws.runMu.Unlock()
		go func() {
			defer ws.runWG.Done()
			if err := ws.MCPManager.InitializeSingle(ws.ctx, name); err != nil {
				slog.Warn("Failed to start session MCP server", "name", name, "error", err)
			}
		}()
	}
	return nil
}

// sessionMCPName names an MCP server a front end added after what it runs,
// so the sessions that add the same server share it. The workspace is
// part of the name too: MCP clients are shared by name across the
// process, and the last session of one workspace must not stop another
// workspace's server.
func sessionMCPName(workspaceID, name string, m config.MCPConfig) string {
	data, _ := json.Marshal(m)
	sum := sha256.Sum256(append([]byte(workspaceID+"\x00"), data...))
	return fmt.Sprintf("%s-%x", name, sum[:4])
}

// ListSessionMCPPrompts is [Backend.ListMCPPrompts] for one session: the
// prompts of MCP servers front ends added only for other sessions are left
// out.
func (b *Backend) ListSessionMCPPrompts(workspaceID, sessionID string) ([]proto.MCPPrompt, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}
	prompts, err := b.ListMCPPrompts(workspaceID)
	if err != nil {
		return nil, err
	}
	owners := ws.Cfg.Overrides().SessionMCP
	return slices.DeleteFunc(prompts, func(p proto.MCPPrompt) bool {
		o, ok := owners[p.ClientID]
		return ok && !slices.Contains(o.Sessions, sessionID)
	}), nil
}

// SetSessionContext sets what a front end set for one session of the
// workspace, in place of what it set before: directories its tools read
// without asking, and instructions for its system prompt. The zero value
// clears it. It is never written to the user's config.
func (b *Backend) SetSessionContext(workspaceID, sessionID string, c config.SessionContext) error {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return err
	}
	for _, root := range c.Roots {
		if !filepath.IsAbs(root) {
			return fmt.Errorf("%w: %q is not an absolute path", ErrInvalidSessionContext, root)
		}
	}
	ws.Cfg.SetSessionContext(sessionID, c)
	ws.disownIfClear(sessionID)
	return nil
}

// OwnSession records that clientID set up a session: when the client goes,
// even without saying so, the MCP servers, context and tool host it set for
// the session are released and the runs it started there are cancelled. The
// session is the client's until it has undone all it set.
func (b *Backend) OwnSession(workspaceID, sessionID, clientID string) error {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return err
	}
	if _, err := validateClientID(clientID); err != nil {
		return err
	}
	ws.ownSession(sessionID, clientID)
	return nil
}

func (ws *Workspace) ownSession(sessionID, clientID string) {
	ws.ownersMu.Lock()
	defer ws.ownersMu.Unlock()
	if ws.owners == nil {
		ws.owners = make(map[string]string)
	}
	ws.owners[sessionID] = clientID
}

// disownIfClear forgets who set up a session once nothing they set is left,
// as when the client closed it.
func (ws *Workspace) disownIfClear(sessionID string) {
	if _, hosted := tools.HostOf(sessionID).(*hostProxy); hosted {
		return
	}
	if ws.Cfg != nil {
		if _, ok := ws.Cfg.SessionContextOf(sessionID); ok {
			return
		}
		for _, m := range ws.Cfg.Overrides().SessionMCP {
			if slices.Contains(m.Sessions, sessionID) {
				return
			}
		}
	}
	ws.ownersMu.Lock()
	defer ws.ownersMu.Unlock()
	delete(ws.owners, sessionID)
}

// disown forgets the sessions clientID set up, and returns them.
func (ws *Workspace) disown(clientID string) []string {
	ws.ownersMu.Lock()
	defer ws.ownersMu.Unlock()
	var sessions []string
	for sid, owner := range ws.owners {
		if owner == clientID {
			sessions = append(sessions, sid)
			delete(ws.owners, sid)
		}
	}
	return sessions
}

// releaseSessions undoes what a client that went away set up for its
// sessions, and cancels the runs it started in them. Other clients' runs
// there go on.
func (ws *Workspace) releaseSessions(clientID string, sessions []string) {
	for _, sid := range sessions {
		// Take back what the client lent the session before its runs are
		// cancelled: the prompts others have waiting start right then, while
		// its MCP servers can take seconds to stop.
		if _, ok := tools.HostOf(sid).(*hostProxy); ok {
			tools.SetHost(sid, nil)
		}
		if ws.Cfg != nil {
			ws.Cfg.SetSessionContext(sid, config.SessionContext{})
		}
		if coord := ws.Coordinator(); coord != nil {
			coord.CancelClient(sid, clientID)
		}
		if err := ws.setSessionMCP(sid, nil); err != nil {
			slog.Warn("Failed to stop the MCP servers of a departed client", "session", sid, "error", err)
		}
	}
}
