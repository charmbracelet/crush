package acp

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"
	"unicode"

	acp "github.com/coder/acp-go-sdk"
	"github.com/google/uuid"

	"github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/stringext"
)

// signInRetry is how long to wait before trying something again.
const signInRetry = 500 * time.Millisecond

// signInReads is how often to try to read which sign-ins are pending.
const signInReads = 5

var errDeclined = errors.New("the user declined to sign in")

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
	servers, _ := a.pendingSignIns(w)
	for _, server := range servers {
		a.mcpSignIn(w, server.Name)
	}
}

// mcpSignIn asks the user to sign in to an MCP server, once at a time. If that
// is under way, it looks again at who waits for it.
func (a *agent) mcpSignIn(w *workspace, name string) {
	if !a.opensLinks() {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if changed := w.signIns[name]; changed != nil {
		signal(changed)
		return
	}
	if w.signIns == nil {
		w.signIns = make(map[string]chan struct{})
	}
	changed := make(chan struct{}, 1)
	w.signIns[name] = changed
	a.goSafe("mcp sign-in", func() {
		for {
			server, ok := a.pendingSignIn(w, name)
			if !ok && len(a.sessionsOf(w)) > 0 {
				a.pause()
				signal(changed) // A call may wait, and nobody else would ask.
			}
			if server != nil && !w.declinedSignIn(*server) {
				err := a.askSignIn(w, *server, changed)
				if errors.Is(err, mcp.ErrAuthInProgress) {
					a.pause()
					signal(changed)
				} else if err != nil {
					slog.Warn("Failed to sign in to an MCP server", "mcp", name, "error", err)
				}
			}
			w.mu.Lock()
			if a.ctx.Err() != nil || len(changed) == 0 {
				delete(w.signIns, name)
				w.mu.Unlock()
				return
			}
			<-changed
			w.mu.Unlock()
		}
	})
}

// recheckSignIns has the sign-ins under way look again at who waits for them.
func (w *workspace) recheckSignIns() {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, changed := range w.signIns {
		signal(changed)
	}
}

// declinedSignIn reports whether the user declined this very request.
func (w *workspace) declinedSignIn(server mcp.PendingAuthServer) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return server.ID != "" && w.declined[server.Name] == server.ID
}

func signal(changed chan<- struct{}) {
	select {
	case changed <- struct{}{}:
	default:
	}
}

// pause waits for a moment before something is tried again.
func (a *agent) pause() {
	select {
	case <-time.After(signInRetry):
	case <-a.ctx.Done():
	}
}

// pendingSignIns returns the MCP servers to sign in to, or false if it cannot
// tell. Nobody would ask for calls that wait then, so it tries a few times.
func (a *agent) pendingSignIns(w *workspace) ([]mcp.PendingAuthServer, bool) {
	for try := 1; ; try++ {
		servers, err := w.p.MCPPendingAuth(a.ctx)
		if err == nil {
			return servers, true
		}
		if try == signInReads || a.ctx.Err() != nil {
			slog.Warn("Failed to list the MCP servers to sign in to", "error", err)
			return nil, false
		}
		a.pause()
	}
}

// pendingSignIn returns why to sign in to an MCP server, or nil if not to. It
// returns false if it cannot tell.
func (a *agent) pendingSignIn(w *workspace, name string) (*mcp.PendingAuthServer, bool) {
	servers, ok := a.pendingSignIns(w)
	i := slices.IndexFunc(servers, func(s mcp.PendingAuthServer) bool { return s.Name == name })
	if i < 0 {
		return nil, ok
	}
	return &servers[i], ok
}

// askSignIn starts the sign-in to an MCP server and has the client send the
// user to its link, telling the client once it is done. A sign-in that fails
// ends the calls that wait for it. One that no longer fits what waits for it is
// left for the next round, or another client, to start anew.
func (a *agent) askSignIn(w *workspace, server mcp.PendingAuthServer, changed chan struct{}) error {
	s := a.signInSession(w, server, nil)
	if s == nil {
		return nil
	}
	if w.p.MCPAuthURL(a.ctx, server.Name) != "" {
		return mcp.ErrAuthInProgress // Its link is not this one's to show.
	}
	ctx, cancel := context.WithCancel(a.ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- w.p.MCPAuthenticate(ctx, server.Name) }()
	first := len(server.Scopes) == 0 // No call waits for a first sign-in.
	decline := func(release bool) {
		if first {
			cancel()
			return
		}
		req := proto.MCPDeclineAuthRequest{Name: server.Name, ID: server.ID, Release: release}
		if err := w.p.MCPDeclineAuth(a.ctx, req); err != nil {
			slog.Warn("Failed to decline an MCP sign-in", "mcp", server.Name, "error", err)
			cancel()
		}
	}
	id := acp.ElicitationId(uuid.NewString())
	finish := func(err error) error {
		if err == nil {
			return a.conn.CompleteElicitation(a.ctx, acp.CompleteElicitationNotification{ElicitationId: id})
		}
		if !errors.Is(err, mcp.ErrAuthInProgress) {
			decline(false)
		}
		return err
	}

	link, err := waitForLink(ctx, w, server.Name, done)
	if err != nil {
		return finish(err)
	}
	// The prompt goes once the sign-in is over, however it ended.
	prompt, withdraw := context.WithCancel(ctx)
	defer withdraw()
	var answer chan error
	for {
		fits, over := a.stillFits(w, server, s)
		if over {
			signal(changed) // It may be the next request that changed.
			return finish(<-done)
		}
		if !fits {
			withdraw()
			if answer != nil {
				<-answer
			}
			decline(true)
			if err := <-done; err == nil {
				return finish(nil)
			}
			if first {
				return a.askAgain(w, server, changed)
			}
			signal(changed)
			return nil
		}
		if answer == nil {
			answer = make(chan error, 1)
			go func() { answer <- a.showLink(prompt, s, id, link, signInMessage(server)) }()
		}
		select {
		case err := <-done:
			return finish(err)
		case err := <-answer:
			if err == nil {
				return finish(<-done)
			}
			if errors.Is(err, errDeclined) {
				w.mu.Lock()
				w.declined[server.Name] = server.ID
				w.mu.Unlock()
			}
			decline(false)
			cancel()
			<-done
			return err
		case <-changed:
		}
	}
}

// askAgain starts a first sign-in over, which is no request that stays pending
// for the next round to find.
func (a *agent) askAgain(w *workspace, server mcp.PendingAuthServer, changed chan struct{}) error {
	for {
		a.pause() // The server may still be ending the last one.
		if err := a.askSignIn(w, server, changed); !errors.Is(err, mcp.ErrAuthInProgress) || a.ctx.Err() != nil {
			return err
		}
	}
}

// stillFits reports whether a sign-in started for server may go on being asked
// for in s, or is over.
func (a *agent) stillFits(w *workspace, server mcp.PendingAuthServer, s *session) (fits, over bool) {
	now := &server
	if len(server.Scopes) > 0 { // A first sign-in is not listed while it goes on.
		var ok bool
		if now, ok = a.pendingSignIn(w, server.Name); !ok {
			return true, false
		}
	}
	if now == nil || now.ID != server.ID {
		return false, true
	}
	// Its link asks for these, so they must all still be needed.
	needed := func(scope string) bool { return slices.Contains(now.Scopes, scope) }
	return a.signInSession(w, *now, s) == s && !slices.ContainsFunc(server.Scopes, func(scope string) bool { return !needed(scope) }), false
}

// showLink has the client ask the user in s to follow a link.
func (a *agent) showLink(ctx context.Context, s *session, id acp.ElicitationId, link, message string) error {
	resp, err := a.conn.CreateElicitation(ctx, acp.CreateElicitationRequest{Url: &acp.CreateElicitationUrl{
		ElicitationId: id,
		Mode:          "url",
		Message:       message,
		Url:           link,
		Session:       &acp.ElicitationSessionScope{SessionId: acp.SessionId(s.id)},
	}})
	if err == nil && resp.Accept == nil {
		return errDeclined
	}
	return err
}

// signInSession picks the open session to ask in: current while it will do,
// one whose call waits for the sign-in, or any if it is not for a call. It
// returns nil if the calls are not of sessions open here, which are for other
// front ends to ask about, or do not wait.
func (a *agent) signInSession(w *workspace, server mcp.PendingAuthServer, current *session) *session {
	open := a.sessionsOf(w)
	if len(server.Sessions) > 0 || len(server.Callers) > 0 {
		open = slices.DeleteFunc(open, func(s *session) bool { return !slices.Contains(server.Sessions, s.id) })
		slices.SortFunc(open, func(a, b *session) int {
			return slices.Index(server.Sessions, a.id) - slices.Index(server.Sessions, b.id)
		})
	}
	if slices.Contains(open, current) {
		return current
	}
	if len(open) == 0 {
		return nil
	}
	return open[0]
}

// signInMessage tells the user why to sign in to an MCP server.
func signInMessage(server mcp.PendingAuthServer) string {
	if len(server.Scopes) == 0 {
		return fmt.Sprintf("Sign in to the %s MCP server", oneLine(server.Name))
	}
	who := stringext.PrettyName(oneLine(server.Name))
	if n := len(server.Callers); n > 0 {
		caller := oneLine(server.Callers[0])
		if !strings.Contains(caller, "://") { // Not the URI of a resource.
			caller = stringext.PrettyName(caller)
		}
		who += " → " + caller
		if n > 1 {
			who += fmt.Sprintf(" and %d more", n-1)
		}
	}
	return who + " would like to reauthorize with these added scopes: " + oneLine(strings.Join(server.Scopes, ", "))
}

// oneLine drops what a server could use to disguise text it supplied: line
// breaks, control characters and invisible ones that reorder text.
func oneLine(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r):
			return ' '
		case !unicode.IsPrint(r):
			return -1
		}
		return r
	}, s)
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
