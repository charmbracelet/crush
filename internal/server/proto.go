package server

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/charmbracelet/crush/internal/agent"
	"github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/backend"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/lua"
	mcpoauth "github.com/charmbracelet/crush/internal/oauth/mcp"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/shell"
	"github.com/charmbracelet/crush/internal/skills"
	"github.com/google/uuid"
)

type controllerV1 struct {
	backend *backend.Backend
	server  *Server
}

// handleGetHealth checks server health. A server that has committed to
// shutting down answers 503: it takes no new workspaces, so a readiness
// probe must not mistake it for a live server.
func (c *controllerV1) handleGetHealth(w http.ResponseWriter, _ *http.Request) {
	if c.backend.Closing() {
		jsonError(w, http.StatusServiceUnavailable, backend.ErrServerShuttingDown.Error())
		return
	}
	w.WriteHeader(http.StatusOK)
}

// handleGetVersion returns server version information.
func (c *controllerV1) handleGetVersion(w http.ResponseWriter, _ *http.Request) {
	jsonEncode(w, c.backend.VersionInfo())
}

// handlePostControl sends a control command to the server.
func (c *controllerV1) handlePostControl(w http.ResponseWriter, r *http.Request) {
	req, ok := decodeJSON[proto.ServerControl](c, w, r)
	if !ok {
		return
	}

	switch req.Command {
	case proto.ServerControlShutdown, proto.ServerControlShutdownIfIdle:
		// Both spellings are conditional. Only the backend can rule on
		// idleness without racing a session that arrives between a
		// client's own check and its request, and guarding the plain
		// command too means clients predating the check cannot take live
		// sessions down either.
		if !c.backend.ShutdownIfIdle() {
			c.handleError(w, r, backend.ErrServerNotIdle)
			return
		}
	default:
		c.server.logError(r, "Unknown command", "command", req.Command)
		jsonError(w, http.StatusBadRequest, "unknown command")
		return
	}
}

// handleGetWorkspaces lists all workspaces.
func (c *controllerV1) handleGetWorkspaces(w http.ResponseWriter, _ *http.Request) {
	jsonEncode(w, c.backend.ListWorkspaces())
}

// handleGetProjects lists the projects Crush was used in.
func (c *controllerV1) handleGetProjects(w http.ResponseWriter, r *http.Request) {
	projects, err := c.backend.ListProjects()
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, projects)
}

// handleGetWorkspace returns a single workspace by ID.
func (c *controllerV1) handleGetWorkspace(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	ws, err := c.backend.GetWorkspaceProto(id)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, ws)
}

// handlePostWorkspaces creates a new workspace.
func (c *controllerV1) handlePostWorkspaces(w http.ResponseWriter, r *http.Request) {
	args, ok := decodeJSON[proto.Workspace](c, w, r)
	if !ok {
		return
	}

	_, result, err := c.backend.CreateWorkspace(args)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, result)
}

// requireClientID reads the client_id query parameter and validates it
// as a UUID. On failure it writes a 400 and returns false.
func (c *controllerV1) requireClientID(w http.ResponseWriter, r *http.Request) (string, bool) {
	cid := r.URL.Query().Get("client_id")
	if cid == "" {
		c.server.logError(r, "Missing client_id query parameter")
		jsonError(w, http.StatusBadRequest, "client_id is required")
		return "", false
	}
	if _, err := uuid.Parse(cid); err != nil {
		c.server.logError(r, "Invalid client_id", "error", err)
		jsonError(w, http.StatusBadRequest, "client_id is not a valid UUID")
		return "", false
	}
	return cid, true
}

// handlePostWorkspaceCurrentSession records the calling client's
// current session selection for the workspace. An empty session_id
// clears the entry (e.g. the client is on the landing screen).
func (c *controllerV1) handlePostWorkspaceCurrentSession(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	clientID, ok := c.requireClientID(w, r)
	if !ok {
		return
	}
	req, ok := decodeJSON[proto.CurrentSession](c, w, r)
	if !ok {
		return
	}
	if err := c.backend.SetCurrentSession(r.Context(), id, clientID, req.SessionID); err != nil {
		c.handleError(w, r, err)
		return
	}
}

// handleGetWorkspaceHostContext returns what the host application has in
// view.
func (c *controllerV1) handleGetWorkspaceHostContext(w http.ResponseWriter, r *http.Request) {
	hc, err := c.backend.GetHostContext(r.PathValue("id"))
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, hc)
}

// handlePostWorkspaceHostContext records what the host application has in
// view.
func (c *controllerV1) handlePostWorkspaceHostContext(w http.ResponseWriter, r *http.Request) {
	hc, ok := decodeOptionalJSON[proto.HostContext](c, w, r)
	if !ok {
		return
	}
	if err := c.backend.SetHostContext(r.PathValue("id"), hc); err != nil {
		c.handleError(w, r, err)
	}
}

// handleDeleteClient retires a client, releasing every claim it holds.
func (c *controllerV1) handleDeleteClient(w http.ResponseWriter, r *http.Request) {
	if err := c.backend.RetireClient(r.PathValue("client_id")); err != nil {
		c.handleError(w, r, err)
		return
	}
}

// handleDeleteWorkspaces deletes a workspace.
func (c *controllerV1) handleDeleteWorkspaces(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	clientID, ok := c.requireClientID(w, r)
	if !ok {
		return
	}
	if err := c.backend.DeleteWorkspace(id, clientID); err != nil {
		c.handleError(w, r, err)
		return
	}
}

// handleGetWorkspaceConfig returns workspace configuration.
func (c *controllerV1) handleGetWorkspaceConfig(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	cfg, err := c.backend.GetWorkspaceConfig(id)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, cfg)
}

// handleGetWorkspaceProviders lists available providers for a workspace.
func (c *controllerV1) handleGetWorkspaceProviders(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	providers, err := c.backend.GetWorkspaceProviders(id)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, providers)
}

// lastEventIDQuery is the query parameter that resumes an event stream,
// for clients that cannot set the Last-Event-ID header.
const lastEventIDQuery = "last_event_id"

// handleGetWorkspaceEvents streams workspace events as Server-Sent Events.
//
// Every workspace event, client session changes included, carries an SSE
// id ("<epoch>-<seq>", see [backend.SequencedEvent]). A client that
// reconnects with the last id it saw, in the Last-Event-ID header or the
// last_event_id query parameter, first gets the events it missed, then
// live ones. When they cannot be replayed it gets a resync event instead,
// and re-reads its state. A client that connects anew gets the notices of
// plugins that came while no client was connected.
//
// The stream is written in this order: resync (if any), replayed events,
// the host theme and client session snapshots, the prompts that wait for an
// answer, for a new client the plugins that did not load, then live events.
// The snapshots are current state rather than workspace events, so they carry
// no id and do not move the client's resume point; they follow the replay so
// an older replayed theme or session cannot override the current one.
func (c *controllerV1) handleGetWorkspaceEvents(w http.ResponseWriter, r *http.Request) {
	flusher := http.NewResponseController(w)
	id := r.PathValue("id")
	clientID, ok := c.requireClientID(w, r)
	if !ok {
		return
	}
	lastEventID := r.Header.Get("Last-Event-ID")
	if lastEventID == "" {
		lastEventID = r.URL.Query().Get(lastEventIDQuery)
	}
	// Subscribe to the workspace events BEFORE attaching the client.
	// AttachClient bumps the stream count that observers use to
	// detect a live subscriber; subscribing first guarantees that
	// once a client appears attached, any published event is
	// delivered rather than dropped on a not-yet-registered stream.
	stream, err := c.backend.SubscribeEventStream(r.Context(), id, lastEventID)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	if err := c.backend.AttachClient(id, clientID); err != nil {
		c.handleError(w, r, err)
		return
	}
	defer c.backend.DetachClient(id, clientID)
	// A client that says which session it views is scoped to it before it is
	// sent anything, so it never gets the prompts of other sessions.
	if r.URL.Query().Has("session_id") {
		if err := c.backend.SetCurrentSessionOnAttach(id, clientID, r.URL.Query().Get("session_id")); err != nil {
			c.handleError(w, r, err)
			return
		}
	}
	// Only a TUI can open the agent's terminals, and it says so here.
	if r.URL.Query().Get("terminal_host") == "1" {
		c.backend.AttachTerminalHost(id, clientID)
		defer c.backend.DetachTerminalHost(id, clientID)
	}
	// A client that shows terminals but cannot run them asks the server
	// to run them.
	if r.URL.Query().Get("terminal_view") == "1" {
		c.backend.AttachTerminalViewer(id, clientID)
		defer c.backend.DetachTerminalViewer(id, clientID)
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	// Flush headers immediately so clients see the 200 response
	// before any events arrive. Without this, a quiet workspace
	// keeps the client's SubscribeEvents call blocked on the
	// initial RoundTrip.
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	// Once events were dropped for this client the stream ends anyway, so
	// fail a write that is blocked on a client that stopped reading.
	// Otherwise the loop below never gets to see the overflow, and the
	// subscription stays attached for as long as the client is stalled.
	stopUnblock := unblockWritesOnOverflow(flusher, stream.Overflow)
	defer stopUnblock()
	writeFailed := func(err error) {
		select {
		case <-stream.Overflow:
			slog.Warn("Closing event stream of a client that fell behind",
				"workspace", id, "client_id", clientID)
		default:
			c.server.logDebug(r, "Stopping event stream", "error", err)
		}
	}

	if stream.Resync != "" {
		c.server.logDebug(r, "Event stream cannot resume; sending resync",
			"last_event_id", lastEventID, "reason", stream.Resync)
		if err := c.writeResync(w, r, flusher, stream.Resync, stream.ResyncID); err != nil {
			writeFailed(err)
			return
		}
	}
	// lastSeq guards the replay/live boundary. The backend already
	// guarantees live events follow the replay, so this only drops what
	// would be a duplicate if that ever changed.
	var lastSeq uint64
	for _, ev := range stream.Replay {
		lastSeq = ev.Seq
		if err := c.writeSequenced(w, r, flusher, id, clientID, ev); err != nil {
			writeFailed(err)
			return
		}
	}

	if err := c.replayHostTheme(w, r, flusher, id); err != nil {
		writeFailed(err)
		return
	}
	if err := c.replayLSPHost(w, r, flusher, id); err != nil {
		writeFailed(err)
		return
	}
	if err := c.replayClientSessions(w, r, flusher, id); err != nil {
		writeFailed(err)
		return
	}
	if err := c.replayPendingPrompts(w, r, flusher, id, clientID); err != nil {
		writeFailed(err)
		return
	}
	// A client that resumes its stream knows already.
	if lastEventID == "" {
		if err := c.replayPluginFailure(w, r, flusher, id); err != nil {
			writeFailed(err)
			return
		}
	}

	heartbeat := time.NewTicker(eventsHeartbeat)
	defer heartbeat.Stop()
	for {
		select {
		case <-heartbeat.C:
			if err := writeHeartbeat(w, flusher); err != nil {
				writeFailed(err)
				return
			}
		case <-r.Context().Done():
			c.server.logDebug(r, "Stopping event stream")
			return
		case <-stream.Overflow:
			// The client stopped keeping up (a suspended or wedged
			// terminal) and its queue filled, so events were dropped
			// for it, possibly a permission request or a run's
			// completion. End the stream rather than leave a silent
			// gap. A client that resumes from its last event id gets
			// what it missed replayed, or a resync. A client with a
			// reconnect loop (the TUI) re-reports its session, which
			// re-delivers pending permission and question prompts, and
			// reloads what it shows. `crush run` has no reconnect loop
			// and treats the closed stream as a failed run.
			slog.Warn("Closing event stream of a client that fell behind",
				"workspace", id, "client_id", clientID)
			return
		case ev, ok := <-stream.Events:
			if !ok {
				return
			}
			if ev.Seq <= lastSeq {
				continue
			}
			lastSeq = ev.Seq
			if err := c.writeSequenced(w, r, flusher, id, clientID, ev); err != nil {
				writeFailed(err)
				return
			}
		}
	}
}

// unblockWritesOnOverflow expires the stream's write deadline as soon as
// overflow closes, so that a write blocked on a client that stopped
// reading fails instead of hanging until the client resumes. A stream
// that never overflows keeps writing without a deadline, so a client that
// only pauses loses nothing. The returned func stops the watcher and waits
// for it; it must run before the handler returns, since the response may
// not be used after that.
func unblockWritesOnOverflow(flusher *http.ResponseController, overflow <-chan struct{}) func() {
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		select {
		case <-overflow:
			// A writer that cannot take a deadline is left as it is; the
			// handler still ends the stream once its write returns.
			_ = flusher.SetWriteDeadline(time.Now())
		case <-done:
		}
	})
	return func() {
		close(done)
		wg.Wait()
	}
}

// encodeEvent is the backend's [backend.EventEncoder] for client event
// streams: the SSE data payload of an event, encoded once when the event
// is sequenced, and the session it is scoped to.
func encodeEvent(ev any) (backend.EncodedEvent, bool) {
	wrapped := wrapEvent(ev)
	if wrapped == nil {
		return backend.EncodedEvent{}, false
	}
	data, err := json.Marshal(wrapped)
	if err != nil {
		slog.Error("Failed to marshal event", "error", err)
		return backend.EncodedEvent{}, false
	}
	sessionID, _ := sessionScopedEventID(ev)
	clientID, _ := eventClientID(ev)
	_, notice := ev.(pubsub.Event[lua.Notify])
	return backend.EncodedEvent{Data: data, SessionID: sessionID, ClientID: clientID, CallID: eventCallID(ev), Notice: notice}, true
}

// writeSequenced writes a sequenced event, with its id, if it is for this
// client. A filtered event is skipped entirely, so the client's resume
// point stays on the last event it got, which is equivalent: resuming
// replays only the events after it, and filters the skipped one again.
// It returns an error when the stream can no longer be written to, in
// which case the caller ends the stream.
func (c *controllerV1) writeSequenced(w http.ResponseWriter, r *http.Request, flusher *http.ResponseController, workspaceID, clientID string, ev backend.SequencedEvent) error {
	if ev.ClientID != "" && ev.ClientID != clientID {
		return nil
	}
	// A call given up on while the client was away must not run late.
	if ev.CallID != "" && !c.backend.ClientCallPending(workspaceID, ev.CallID) {
		return nil
	}
	if !c.deliverScoped(r.Context(), workspaceID, clientID, ev.SessionID) {
		return nil
	}
	return writeSSE(w, flusher, ev.ID, ev.Data)
}

// writeEvent wraps an event in its SSE envelope and writes it to the
// stream without an id. Events with no wire form are skipped. It returns
// an error when the stream can no longer be written to, in which case the
// caller ends the stream.
func (c *controllerV1) writeEvent(w http.ResponseWriter, r *http.Request, flusher *http.ResponseController, ev any) error {
	wrapped := wrapEvent(ev)
	if wrapped == nil {
		return nil
	}
	return c.writeEnvelope(w, r, flusher, "", wrapped)
}

// writeResync writes a resync event, sent with the id of the latest
// workspace event so a client that reconnects before any live event
// arrives resumes from there rather than resyncing again.
func (c *controllerV1) writeResync(w http.ResponseWriter, r *http.Request, flusher *http.ResponseController, reason proto.ResyncReason, eventID string) error {
	wrapped := envelope(pubsub.PayloadTypeResync, proto.Resync{Reason: reason, LastEventID: eventID})
	if wrapped == nil {
		return nil
	}
	return c.writeEnvelope(w, r, flusher, eventID, wrapped)
}

func (c *controllerV1) writeEnvelope(w http.ResponseWriter, r *http.Request, flusher *http.ResponseController, eventID string, wrapped *pubsub.Payload) error {
	data, err := json.Marshal(wrapped)
	if err != nil {
		c.server.logError(r, "Failed to marshal event", "error", err)
		return nil
	}
	return writeSSE(w, flusher, eventID, data)
}

// writeSSE writes one SSE event, with an id line unless eventID is empty.
func writeSSE(w http.ResponseWriter, flusher *http.ResponseController, eventID string, data []byte) error {
	if eventID != "" {
		if _, err := fmt.Fprintf(w, "id: %s\n", eventID); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintf(w, "data: %s\n\n", data); err != nil {
		return err
	}
	if err := flusher.Flush(); err != nil && !errors.Is(err, http.ErrNotSupported) {
		return err
	}
	return nil
}

// eventsHeartbeat is how often an event stream sends a comment line. Clients
// take a few missed beats for a dead connection, so it stays well under a
// minute, and under the idle timeouts of common proxies.
const eventsHeartbeat = 15 * time.Second

// writeHeartbeat writes an SSE comment, which clients ignore. It keeps a
// quiet stream from looking like a dead connection to the client and to any
// proxy between them.
func writeHeartbeat(w http.ResponseWriter, flusher *http.ResponseController) error {
	if _, err := io.WriteString(w, ": ping\n\n"); err != nil {
		return err
	}
	if err := flusher.Flush(); err != nil && !errors.Is(err, http.ErrNotSupported) {
		return err
	}
	return nil
}

// handleGetWorkspaceLSPs lists LSP clients for a workspace.
func (c *controllerV1) handleGetWorkspaceLSPs(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	states, err := c.backend.GetLSPStates(id)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	result := make(map[string]proto.LSPClientInfo, len(states))
	for k, v := range states {
		result[k] = proto.LSPClientInfo{
			Name:        v.Name,
			State:       v.State,
			Error:       v.Error,
			ConnectedAt: v.ConnectedAt,
		}
	}
	jsonEncode(w, result)
}

// handleGetWorkspaceLSPDiagnostics returns diagnostics for an LSP client.
func (c *controllerV1) handleGetWorkspaceLSPDiagnostics(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	lspName := r.PathValue("lsp")
	diagnostics, err := c.backend.GetLSPDiagnostics(id, lspName)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, diagnostics)
}

// handleGetWorkspaceLSPDiagnosticCounts returns the number of diagnostics
// an LSP client reports, by severity.
func (c *controllerV1) handleGetWorkspaceLSPDiagnosticCounts(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	lspName := r.PathValue("lsp")
	counts, err := c.backend.GetLSPDiagnosticCounts(id, lspName)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, proto.LSPDiagnosticCounts{
		Error:       counts.Error,
		Warning:     counts.Warning,
		Information: counts.Information,
		Hint:        counts.Hint,
	})
}

// handleGetWorkspaceSessions lists sessions for a workspace.
func (c *controllerV1) handleGetWorkspaceSessions(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sessions, err := c.backend.ListSessions(r.Context(), id)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	ws, _ := c.backend.GetWorkspace(id)
	result := make([]proto.Session, len(sessions))
	for i, s := range sessions {
		result[i] = sessionToProto(s)
		result[i].IsBusy = isSessionBusy(ws, s.ID)
		result[i].AttachedClients = attachedClients(ws, s.ID)
	}
	jsonEncode(w, result)
}

// handlePostWorkspaceSessions creates a new session in a workspace.
func (c *controllerV1) handlePostWorkspaceSessions(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	args, ok := decodeJSON[session.Session](c, w, r)
	if !ok {
		return
	}

	sess, err := c.backend.CreateSession(r.Context(), id, args.Title)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	ws, _ := c.backend.GetWorkspace(id)
	out := sessionToProto(sess)
	out.IsBusy = isSessionBusy(ws, sess.ID)
	out.AttachedClients = attachedClients(ws, sess.ID)
	jsonEncode(w, out)
}

// handleGetWorkspaceSession returns a single session.
func (c *controllerV1) handleGetWorkspaceSession(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sid := r.PathValue("sid")
	sess, err := c.backend.GetSession(r.Context(), id, sid)
	if errors.Is(err, sql.ErrNoRows) {
		jsonError(w, http.StatusNotFound, "session not found")
		return
	}
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	ws, _ := c.backend.GetWorkspace(id)
	out := sessionToProto(sess)
	out.IsBusy = isSessionBusy(ws, sess.ID)
	out.AttachedClients = attachedClients(ws, sess.ID)
	jsonEncode(w, out)
}

// handleGetWorkspaceSessionHistory returns the history for a session.
func (c *controllerV1) handleGetWorkspaceSessionHistory(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sid := r.PathValue("sid")
	history, err := c.backend.ListSessionHistory(r.Context(), id, sid)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	files := make([]proto.File, len(history))
	for i, f := range history {
		files[i] = fileToProto(f)
	}
	jsonEncode(w, files)
}

// handleGetWorkspaceSessionMessages returns all messages for a session.
func (c *controllerV1) handleGetWorkspaceSessionMessages(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sid := r.PathValue("sid")
	messages, err := c.backend.ListSessionMessages(r.Context(), id, sid)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, messagesToProto(messages))
}

// handlePutWorkspaceSession renames the session named by the path.
func (c *controllerV1) handlePutWorkspaceSession(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sid := r.PathValue("sid")

	req, ok := decodeJSON[proto.SessionRename](c, w, r)
	if !ok {
		return
	}
	if err := session.ValidateTitle(req.Title); err != nil {
		jsonError(w, http.StatusBadRequest, err.Error())
		return
	}

	saved, err := c.backend.RenameSession(r.Context(), id, sid, req.Title)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	ws, _ := c.backend.GetWorkspace(id)
	out := sessionToProto(saved)
	out.IsBusy = isSessionBusy(ws, saved.ID)
	out.AttachedClients = attachedClients(ws, saved.ID)
	jsonEncode(w, out)
}

// handleDeleteWorkspaceSession deletes a session.
func (c *controllerV1) handleDeleteWorkspaceSession(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sid := r.PathValue("sid")
	if err := c.backend.DeleteSession(r.Context(), id, sid); err != nil {
		c.handleError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// handleGetWorkspaceSessionUserMessages returns user messages for a session.
func (c *controllerV1) handleGetWorkspaceSessionUserMessages(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sid := r.PathValue("sid")
	messages, err := c.backend.ListUserMessages(r.Context(), id, sid)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, messagesToProto(messages))
}

// handleGetWorkspaceAllUserMessages returns all user messages across sessions.
func (c *controllerV1) handleGetWorkspaceAllUserMessages(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	messages, err := c.backend.ListAllUserMessages(r.Context(), id)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, messagesToProto(messages))
}

// handleGetWorkspaceSessionFileTrackerFiles lists files read in a session.
func (c *controllerV1) handleGetWorkspaceSessionFileTrackerFiles(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sid := r.PathValue("sid")
	files, err := c.backend.FileTrackerListReadFiles(r.Context(), id, sid)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, files)
}

// handlePostWorkspaceFileTrackerRead records a file read event.
func (c *controllerV1) handlePostWorkspaceFileTrackerRead(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	req, ok := decodeJSON[proto.FileTrackerReadRequest](c, w, r)
	if !ok {
		return
	}

	if err := c.backend.FileTrackerRecordRead(r.Context(), id, req.SessionID, req.Path); err != nil {
		c.handleError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// handleGetWorkspaceFileTrackerLastRead returns the last read time for a file.
func (c *controllerV1) handleGetWorkspaceFileTrackerLastRead(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sid := r.URL.Query().Get("session_id")
	path := r.URL.Query().Get("path")

	t, err := c.backend.FileTrackerLastReadTime(r.Context(), id, sid, path)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, t)
}

// handlePostWorkspaceLSPStart starts an LSP server for a path.
func (c *controllerV1) handlePostWorkspaceLSPStart(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	req, ok := decodeJSON[proto.LSPStartRequest](c, w, r)
	if !ok {
		return
	}

	if err := c.backend.LSPStart(r.Context(), id, req.Path); err != nil {
		c.handleError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// handlePostWorkspaceLSPStopAll stops all LSP servers.
func (c *controllerV1) handlePostWorkspaceLSPStopAll(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := c.backend.LSPStopAll(r.Context(), id); err != nil {
		c.handleError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// handleGetWorkspaceAgent returns agent info for a workspace.
func (c *controllerV1) handleGetWorkspaceAgent(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	info, err := c.backend.GetAgentInfo(id)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, info)
}

// handlePostWorkspaceAgent sends a message to the agent.
func (c *controllerV1) handlePostWorkspaceAgent(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	msg, ok := decodeJSON[proto.AgentMessage](c, w, r)
	if !ok {
		return
	}

	// The run's lifetime is detached from the prompting client's HTTP
	// request: SendMessage validates and accepts the prompt, dispatches
	// the run on a goroutine bound to the workspace context, and returns
	// immediately. A dropping its TCP connection (network blip, TUI
	// restart) or B canceling the session via the explicit cancel
	// endpoint can no longer tear down a turn that other subscribed
	// clients are still watching. Only the explicit cancel endpoint
	// should be able to end a run.
	if err := c.backend.SendMessage(id, msg); err != nil {
		c.handleError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

// handlePostWorkspaceAgentInit initializes the agent for a workspace.
func (c *controllerV1) handlePostWorkspaceAgentInit(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	req, ok := decodeOptionalJSON[proto.AgentInitRequest](c, w, r)
	if !ok {
		return
	}

	var err error
	if !req.Interactive && req.AskQuestions {
		err = c.backend.InitAskingAgent(r.Context(), id)
	} else {
		err = c.backend.InitAgent(r.Context(), id, req.Interactive)
	}
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// handlePostWorkspaceAgentUpdate updates the agent for a workspace.
func (c *controllerV1) handlePostWorkspaceAgentUpdate(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := c.backend.UpdateAgent(r.Context(), id); err != nil {
		c.handleError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// handlePostWorkspaceAgentMain switches the workspace's active agent
// (e.g. "coder" or "plan").
func (c *controllerV1) handlePostWorkspaceAgentMain(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	req, ok := decodeJSON[proto.AgentSetMainRequest](c, w, r)
	if !ok {
		return
	}

	if err := c.backend.SetMainAgent(id, req.AgentID); err != nil {
		c.handleError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// handlePostWorkspaceSessionModel pins a session to a model selection.
func (c *controllerV1) handlePostWorkspaceSessionModel(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sessionID := r.PathValue("sid")

	req, ok := decodeJSON[proto.AgentSetSessionModelRequest](c, w, r)
	if !ok {
		return
	}

	if err := c.backend.SetSessionModel(r.Context(), id, sessionID, req.Model); err != nil {
		c.handleError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// handlePostWorkspaceSessionSmallModel pins a session's small model.
func (c *controllerV1) handlePostWorkspaceSessionSmallModel(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sessionID := r.PathValue("sid")

	req, ok := decodeJSON[proto.AgentSetSessionModelRequest](c, w, r)
	if !ok {
		return
	}

	if err := c.backend.SetSessionSmallModel(r.Context(), id, sessionID, req.Model); err != nil {
		c.handleError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// handleGetWorkspaceAgentSession returns a specific agent session.
func (c *controllerV1) handleGetWorkspaceAgentSession(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sid := r.PathValue("sid")
	agentSession, err := c.backend.GetAgentSession(r.Context(), id, sid)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, agentSession)
}

// handlePostWorkspaceAgentSessionCancel cancels a running agent session.
func (c *controllerV1) handlePostWorkspaceAgentSessionCancel(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sid := r.PathValue("sid")
	var err error
	if clientID := r.URL.Query().Get("client_id"); clientID != "" {
		err = c.backend.CancelClientRuns(id, sid, clientID)
	} else {
		err = c.backend.CancelSession(id, sid)
	}
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// handleGetWorkspaceAgentSessionPromptQueued returns whether a queued prompt exists.
func (c *controllerV1) handleGetWorkspaceAgentSessionPromptQueued(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sid := r.PathValue("sid")
	queued, err := c.backend.QueuedPrompts(id, sid)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, queued)
}

// handleGetWorkspaceAgentSessionRunningJobs returns the number of running
// background shells for a session's tree.
func (c *controllerV1) handleGetWorkspaceAgentSessionRunningJobs(w http.ResponseWriter, r *http.Request) {
	running, err := c.backend.RunningBackgroundJobs(r.Context(), r.PathValue("id"), r.PathValue("sid"))
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, running)
}

// handlePostWorkspaceAgentSessionPromptClear clears the prompt queue for a session.
func (c *controllerV1) handlePostWorkspaceAgentSessionPromptClear(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sid := r.PathValue("sid")
	if err := c.backend.ClearQueue(id, sid); err != nil {
		c.handleError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// handlePostWorkspaceAgentSessionPromptCancel takes one prompt out of the
// session's queue and reports whether it was still queued.
func (c *controllerV1) handlePostWorkspaceAgentSessionPromptCancel(w http.ResponseWriter, r *http.Request) {
	var req proto.QueuedPromptCancel
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Nth < 0 {
		jsonError(w, http.StatusBadRequest, "failed to decode request")
		return
	}
	canceled, err := c.backend.CancelQueuedPrompt(r.PathValue("id"), r.PathValue("sid"), req.Prompt, req.Nth)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, canceled)
}

// handlePostWorkspaceAgentSessionNote keeps a note for the session's next prompt.
func (c *controllerV1) handlePostWorkspaceAgentSessionNote(w http.ResponseWriter, r *http.Request) {
	note, ok := decodeJSON[proto.SessionNote](c, w, r)
	if !ok {
		return
	}
	if note.Text == "" {
		jsonError(w, http.StatusBadRequest, "text is required")
		return
	}
	if err := c.backend.AddNote(r.Context(), r.PathValue("id"), r.PathValue("sid"), note.Text); err != nil {
		c.handleError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// handlePostWorkspaceAgentSessionSummarize summarizes a session.
func (c *controllerV1) handlePostWorkspaceAgentSessionSummarize(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sid := r.PathValue("sid")
	// The body is optional: clients that predate instructions, and clients
	// that simply want the default summarization, send nothing.
	req, ok := decodeOptionalJSON[proto.SessionSummarizeRequest](c, w, r)
	if !ok {
		return
	}
	if err := c.backend.SummarizeSession(r.Context(), id, sid, req.Instructions); err != nil {
		c.handleError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// handlePostWorkspaceAgentSessionSummarizePreview writes a checkpoint
// without adopting it.
func (c *controllerV1) handlePostWorkspaceAgentSessionSummarizePreview(w http.ResponseWriter, r *http.Request) {
	req, ok := decodeOptionalJSON[proto.SessionSummarizeRequest](c, w, r)
	if !ok {
		return
	}
	preview, err := c.backend.SummarizePreviewSession(r.Context(), r.PathValue("id"), r.PathValue("sid"), req.Instructions)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, proto.SummarizePreviewFromCompaction(preview))
}

// handlePostWorkspaceAgentSessionSummarizePreviewAccept adopts a previewed
// checkpoint.
func (c *controllerV1) handlePostWorkspaceAgentSessionSummarizePreviewAccept(w http.ResponseWriter, r *http.Request) {
	preview, ok := decodeJSON[proto.SummarizePreview](c, w, r)
	if !ok {
		return
	}
	if preview.CheckpointID == "" {
		jsonError(w, http.StatusBadRequest, "checkpoint_id is required")
		return
	}
	if err := c.backend.ConfirmSummarizeSession(r.Context(), r.PathValue("id"), r.PathValue("sid"), preview.Compaction()); err != nil {
		c.handleError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// handleDeleteWorkspaceAgentSessionSummarizePreview discards a previewed
// checkpoint.
func (c *controllerV1) handleDeleteWorkspaceAgentSessionSummarizePreview(w http.ResponseWriter, r *http.Request) {
	if err := c.backend.DiscardSummarizeSession(r.Context(), r.PathValue("id"), r.PathValue("sid"), r.PathValue("cid")); err != nil {
		c.handleError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// handleDeleteWorkspaceAgentSessionSummarize undoes a session compaction.
func (c *controllerV1) handleDeleteWorkspaceAgentSessionSummarize(w http.ResponseWriter, r *http.Request) {
	if err := c.backend.RestoreSummarizeSession(r.Context(), r.PathValue("id"), r.PathValue("sid")); err != nil {
		c.handleError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// handlePostWorkspaceAgentSessionShell runs a shell command in the workspace.
func (c *controllerV1) handlePostWorkspaceAgentSessionShell(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sid := r.PathValue("sid")

	req, ok := decodeJSON[proto.ShellCommandRequest](c, w, r)
	if !ok {
		return
	}
	req.SessionID = sid

	resp, err := c.backend.RunShellCommand(r.Context(), id, req)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, resp)
}

// handleGetWorkspaceAgentSessionPromptList returns the list of queued prompts.
func (c *controllerV1) handleGetWorkspaceAgentSessionPromptList(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sid := r.PathValue("sid")
	prompts, err := c.backend.QueuedPromptsList(id, sid)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	if prompts == nil {
		prompts = []string{}
	}
	jsonEncode(w, prompts)
}

// handleGetWorkspaceAgentDefaultSmallModel returns the default small model for a provider.
func (c *controllerV1) handleGetWorkspaceAgentDefaultSmallModel(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	providerID := r.URL.Query().Get("provider_id")
	model, err := c.backend.GetDefaultSmallModel(id, providerID)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, model)
}

// handlePostWorkspacePermissionsGrant grants a permission request.
func (c *controllerV1) handlePostWorkspacePermissionsGrant(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	req, ok := decodeJSON[proto.PermissionGrant](c, w, r)
	if !ok {
		return
	}

	resolved, err := c.backend.GrantPermission(id, req)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, proto.PermissionGrantResponse{Resolved: resolved})
}

// handlePostWorkspaceSessionAutoApprove auto-approves every permission
// request a session raises.
func (c *controllerV1) handlePostWorkspaceSessionAutoApprove(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sid := r.PathValue("sid")
	if err := c.backend.AutoApproveSession(r.Context(), id, sid); err != nil {
		c.handleError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// handlePostWorkspaceQuestionsAnswer submits answers for a batch question.
func (c *controllerV1) handlePostWorkspaceQuestionsAnswer(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	req, ok := decodeJSON[proto.QuestionAnswer](c, w, r)
	if !ok {
		return
	}

	resolved, err := c.backend.AnswerQuestion(id, req)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, proto.QuestionAnswerResponse{Resolved: resolved})
}

// handlePostWorkspaceQuestionsCancel cancels a pending question batch
// for a workspace.
func (c *controllerV1) handlePostWorkspaceQuestionsCancel(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	// Clients that predate batch IDs send no body.
	req, ok := decodeOptionalJSON[proto.QuestionCancel](c, w, r)
	if !ok {
		return
	}

	cancelled, err := c.backend.CancelQuestion(id, req.BatchRequestID)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, proto.QuestionAnswerResponse{Resolved: cancelled})
}

// handlePostWorkspacePermissionsMode sets the permission mode for a workspace.
func (c *controllerV1) handlePostWorkspacePermissionsMode(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	req, ok := decodeJSON[proto.PermissionSetModeRequest](c, w, r)
	if !ok {
		return
	}

	mode, err := proto.ProtoModeToPermission(req.Mode)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	if err := c.backend.SetPermissionMode(id, mode); err != nil {
		c.handleError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// handleError maps backend errors to HTTP status codes and writes the
// JSON error response.
//
// Runtime cancellation of an agent run no longer reaches here for the
// agent-prompt path: SendMessage is fire-and-forget (the handler returns
// 202 before the run starts) and Backend.runAgent swallows
// context.Canceled, surfacing the FinishReasonCanceled marker to SSE
// subscribers instead. The remaining callers pass synchronous backend
// errors, so context.Canceled gets no special case and would fall through
// to the default 500 like any other unexpected error.
func (c *controllerV1) handleError(w http.ResponseWriter, r *http.Request, err error) {
	status := http.StatusInternalServerError
	switch {
	case errors.Is(err, backend.ErrWorkspaceNotFound):
		status = http.StatusNotFound
	case errors.Is(err, backend.ErrLSPClientNotFound), errors.Is(err, session.ErrNotFound),
		errors.Is(err, backend.ErrTerminalNotFound):
		status = http.StatusNotFound
	case errors.Is(err, backend.ErrAgentHoldsKeyboard),
		errors.Is(err, shell.ErrInteractiveActive),
		errors.Is(err, shell.ErrInteractiveClosed):
		status = http.StatusConflict
	case errors.Is(err, backend.ErrInvalidTerminal):
		status = http.StatusBadRequest
	case errors.Is(err, mcp.ErrClientNotFound), errors.Is(err, agent.ErrSessionBusy):
		status = http.StatusConflict
	case errors.Is(err, mcpoauth.ErrNotWaiting):
		status = http.StatusConflict
	case errors.Is(err, mcpoauth.ErrOtherRedirect):
		status = http.StatusBadRequest
	case errors.Is(err, agent.ErrPreviewCanceled), errors.Is(err, agent.ErrPreviewDropped):
		status = http.StatusConflict
	case errors.Is(err, backend.ErrAgentNotInitialized):
		status = http.StatusBadRequest
	case errors.Is(err, agent.ErrEmptyPrompt),
		errors.Is(err, agent.ErrSessionMissing),
		errors.Is(err, agent.ErrMainAgentNotFound),
		errors.Is(err, skills.ErrSkillNotFound),
		errors.Is(err, backend.ErrInvalidModel),
		errors.Is(err, config.ErrNoLogin):
		status = http.StatusBadRequest
	case errors.Is(err, agent.ErrNoCompaction), errors.Is(err, agent.ErrNothingToCompact):
		// 400, not 409: undoing answers 409 while the session is busy, and
		// clients turn that into "wait and try again", which never helps a
		// session with nothing to undo or to compact.
		status = http.StatusBadRequest
	case errors.Is(err, backend.ErrAgentBusy):
		// Switching the main agent mid-run could strand the run's
		// queued prompts on the previous agent; mirror the TUI's
		// own busy guard for API callers.
		status = http.StatusConflict
	case errors.Is(err, backend.ErrPathRequired), errors.Is(err, backend.ErrInvalidPath):
		status = http.StatusBadRequest
	case errors.Is(err, backend.ErrInvalidPermissionAction),
		errors.Is(err, proto.ErrInvalidPermissionMode),
		errors.Is(err, config.ErrInvalidScope):
		status = http.StatusBadRequest
	case errors.Is(err, backend.ErrUnknownCommand):
		status = http.StatusBadRequest
	case errors.Is(err, backend.ErrInvalidClientID):
		status = http.StatusBadRequest
	case errors.Is(err, backend.ErrInvalidSessionContext):
		status = http.StatusBadRequest
	case errors.Is(err, backend.ErrInvalidTheme):
		// The message names every offending color (or the unknown base
		// theme), so a host can fix its theme mapping from the response.
		status = http.StatusBadRequest
	case errors.Is(err, backend.ErrInvalidLSPHost):
		status = http.StatusBadRequest
	case errors.Is(err, backend.ErrClientNoClaim):
		// 409 like ErrClientNotAttached, for the same reason: the
		// workspace exists, the caller is just not one of its clients.
		status = http.StatusConflict
	case errors.Is(err, backend.ErrClientNotAttached):
		// 409, not 404: the workspace exists, the caller just has no live
		// stream yet. A 404 here is indistinguishable from "workspace
		// gone" and would trip clients that treat 404 as the trigger for
		// workspace recovery.
		status = http.StatusConflict
	case errors.Is(err, backend.ErrWorkspaceClosing),
		errors.Is(err, backend.ErrServerNotIdle),
		errors.Is(err, backend.ErrClientRetired),
		errors.Is(err, backend.ErrPromptOverrideMismatch):
		status = http.StatusConflict
	case errors.Is(err, backend.ErrServerShuttingDown):
		// 503, not 409: the request is not wrong, this process is just
		// leaving. Clients retry against its replacement.
		status = http.StatusServiceUnavailable
	}
	c.server.logError(r, err.Error())
	jsonError(w, status, err.Error())
}

func jsonEncode(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func jsonError(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(proto.Error{Message: message})
}
