package backend

import (
	"context"
	"log/slog"
	"sort"

	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/session"
)

// channelSessionStore is the slice of session.Service the channel router
// needs to pick or create a target session. Narrowed so tests can fake it
// without implementing the full service.
type channelSessionStore interface {
	Create(ctx context.Context, title string) (session.Session, error)
	Get(ctx context.Context, id string) (session.Session, error)
	List(ctx context.Context) ([]session.Session, error)
}

// startChannelRouter injects ws's channel pushes, in order, into one of its sessions; the server routes so each push lands once.
func (b *Backend) startChannelRouter(ws *Workspace) {
	events := ws.ChannelEvents(ws.ctx)
	go func() {
		for ev := range events {
			if ev.Payload.ChannelMessage == "" {
				continue
			}
			b.injectChannelMessage(ws, ev.Payload.Name, ev.Payload.ChannelMessage)
		}
	}()
}

// injectChannelMessage runs one rendered <channel> element as an agent
// turn in ws. The coder agent is initialized on demand so a headless
// server (where no client has called InitCoderAgent yet) can still
// process pushes; the non-interactive variant is used because there is
// nobody attached to answer the question tool. The channel binding is
// carried through dispatchRun's internal argument, not the wire
// message, so no client can claim it for its own turns. Failures are
// logged and the push is dropped for this workspace; there is no
// caller to return an error to.
func (b *Backend) injectChannelMessage(ws *Workspace, serverName, content string) {
	if _, err := ws.initAgent(ws.ctx, b, false, false); err != nil {
		slog.Warn("Channel message dropped: coder agent init failed",
			"workspace", ws.ID, "server", serverName, "error", err)
		return
	}
	sessionID, err := channelTargetSession(ws.ctx, serverName, ws.viewedSessions(), ws.Sessions)
	if err != nil {
		slog.Warn("Channel message dropped: no target session",
			"workspace", ws.ID, "server", serverName, "error", err)
		return
	}
	if err := b.dispatchRun(ws, proto.AgentMessage{
		SessionID: sessionID,
		Prompt:    content,
	}, serverName); err != nil {
		slog.Warn("Channel message dropped: dispatch failed",
			"workspace", ws.ID, "server", serverName, "session", sessionID, "error", err)
	}
}

// channelTargetSession picks the session a channel push should land in,
// mirroring the in-process TUI semantics ("route into the session you
// have open; start one if none is open") as closely as a multi-client
// server can:
//
//   - exactly one session is being viewed by attached clients: use it;
//   - several distinct sessions are viewed: use the most recently
//     updated of them (ties broken by smallest ID for determinism);
//   - none viewed (all clients on the landing screen, or no clients):
//     the most recent top-level session already bound to this channel
//     wins, so a push lands in the conversation it has been driving
//     rather than whatever unrelated session a local edit touched last;
//     otherwise the most recently updated top-level session, so
//     repeated pushes coalesce into one conversation, creating a
//     session only when the workspace has none.
//
// The fallback relies on session.Service.List returning only top-level
// sessions (no subagent sessions) ordered by updated_at DESC, so the
// first hit in the list is the most recently updated top-level session.
// The underlying query (ListSessions) enforces both: WHERE
// parent_session_id IS NULL ORDER BY updated_at DESC.
func channelTargetSession(ctx context.Context, channel string, viewed []string, sessions channelSessionStore) (string, error) {
	switch len(viewed) {
	case 0:
		existing, err := sessions.List(ctx)
		if err != nil {
			return "", err
		}
		for _, sess := range existing {
			if sess.Channel == channel {
				return sess.ID, nil
			}
		}
		if len(existing) > 0 {
			return existing[0].ID, nil
		}
		sess, err := sessions.Create(ctx, "New Session")
		if err != nil {
			return "", err
		}
		return sess.ID, nil
	case 1:
		return viewed[0], nil
	}

	best := ""
	var bestUpdated int64 = -1
	for _, id := range viewed {
		sess, err := sessions.Get(ctx, id)
		if err != nil {
			// A viewed session that cannot be loaded (e.g. deleted
			// while still selected client-side) is skipped rather
			// than failing the whole push.
			continue
		}
		if sess.UpdatedAt > bestUpdated || (sess.UpdatedAt == bestUpdated && sess.ID < best) {
			best = sess.ID
			bestUpdated = sess.UpdatedAt
		}
	}
	if best != "" {
		return best, nil
	}
	// Every viewed session failed to load; fall back to the no-viewed
	// path.
	return channelTargetSession(ctx, channel, nil, sessions)
}

// viewedSessions returns the distinct sessions currently being viewed by
// clients with at least one live SSE stream, sorted for determinism.
// Hold-only clients and clients on the landing screen do not contribute.
func (w *Workspace) viewedSessions() []string {
	w.clientsMu.Lock()
	set := make(map[string]struct{})
	for _, cs := range w.clients {
		if cs.streams > 0 && cs.currentSessionID != "" {
			set[cs.currentSessionID] = struct{}{}
		}
	}
	w.clientsMu.Unlock()

	out := make([]string, 0, len(set))
	for id := range set {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}
