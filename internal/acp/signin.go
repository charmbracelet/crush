package acp

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"github.com/google/uuid"
)

// opensLinks reports that the client can send the user to a link, which
// Crush uses to sign in to MCP servers.
func (a *agent) opensLinks() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.caps.Elicitation != nil && a.caps.Elicitation.Url != nil
}

// mcpSignIns asks the user to sign in to the project's MCP servers that
// need it, in a client that opens links.
func (a *agent) mcpSignIns(w *workspace) {
	if !a.opensLinks() {
		return
	}
	names, err := w.p.MCPPendingAuth(a.ctx)
	if err != nil {
		slog.Warn("Failed to list the MCP servers to sign in to", "error", err)
		return
	}
	for _, name := range names {
		a.mcpSignIn(w, name)
	}
}

// mcpSignIn starts the sign-in to an MCP server and has the client send
// the user to its link, in a session of the project, telling the client
// once it is done. Declining the link stops the sign-in. Each server is
// signed in to once at a time.
func (a *agent) mcpSignIn(w *workspace, name string) {
	if !a.opensLinks() {
		return
	}
	sessions := a.sessionsOf(w)
	if len(sessions) == 0 {
		// The first session that opens asks.
		return
	}
	w.mu.Lock()
	if w.signingIn == nil {
		w.signingIn = make(map[string]bool)
	}
	if w.signingIn[name] {
		w.mu.Unlock()
		return
	}
	w.signingIn[name] = true
	w.mu.Unlock()
	s := sessions[0]
	a.goSafe("mcp sign-in", func() {
		defer func() {
			w.mu.Lock()
			delete(w.signingIn, name)
			w.mu.Unlock()
		}()
		ctx, cancel := context.WithCancel(a.ctx)
		defer cancel()
		done := make(chan error, 1)
		go func() { done <- w.p.MCPAuthenticate(ctx, name) }()

		link, err := waitForLink(ctx, w, name, done)
		if err != nil {
			slog.Warn("Failed to start signing in to an MCP server", "mcp", name, "error", err)
			return
		}
		id := acp.ElicitationId(uuid.NewString())
		resp, err := a.conn.CreateElicitation(ctx, acp.CreateElicitationRequest{Url: &acp.CreateElicitationUrl{
			ElicitationId: id,
			Mode:          "url",
			Message:       fmt.Sprintf("Sign in to the %s MCP server", name),
			Url:           link,
			Session:       &acp.ElicitationSessionScope{SessionId: acp.SessionId(s.id)},
		}})
		if err != nil || resp.Accept == nil {
			cancel()
			<-done
			return
		}
		if err := <-done; err != nil {
			slog.Warn("Failed to sign in to an MCP server", "mcp", name, "error", err)
			return
		}
		if err := a.conn.CompleteElicitation(a.ctx, acp.CompleteElicitationNotification{ElicitationId: id}); err != nil {
			slog.Warn("Failed to tell the client a sign-in finished", "mcp", name, "error", err)
		}
	})
}

// waitForLink waits for the link of a sign-in that has started.
func waitForLink(ctx context.Context, w *workspace, name string, done <-chan error) (string, error) {
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		if link := w.p.MCPAuthURL(ctx, name); link != "" {
			return link, nil
		}
		select {
		case err := <-done:
			if err == nil {
				err = fmt.Errorf("the sign-in ended before it had a link")
			}
			return "", err
		case <-ctx.Done():
			return "", ctx.Err()
		case <-tick.C:
		}
	}
}
