package sdk

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"path/filepath"
	"sync"
	"time"
)

// subscriberBuffer is how many events a subscriber may fall behind before
// its channel is closed.
const subscriberBuffer = 1024

// agentReadyTimeout bounds how long [Workspace.Send] waits for the agent.
var agentReadyTimeout = 30 * time.Second

// WorkspaceOptions configures a workspace the server does not host yet.
// When another client already has the project open, the server keeps the
// options it was opened with.
type WorkspaceOptions struct {
	// PermissionMode is how the agent's tool requests are handled. Empty
	// means the mode the project's config sets, [PermissionModeNormal] by
	// default.
	PermissionMode PermissionMode
	// DataDir is where the workspace keeps its database. Empty means
	// .crush in the project.
	DataDir string
	// Env is added to the server's environment for this workspace's tools
	// and providers, such as API keys. Use os.Environ() to pass your own.
	Env []string
	// Debug enables debug logging for the workspace.
	Debug bool
	// Interactive gives the agent the tools that need a person, such as
	// asking questions, and starts it in the project's default mode, which
	// may be planning. Leave it off unless the application answers
	// [QuestionEvent].
	Interactive bool
}

// Workspace is a project directory hosted by the server. It is safe for
// concurrent use.
//
// A Workspace keeps an event stream open for as long as it is open, which
// tells the server the client is still there, and reconnects it if it
// drops.
type Workspace struct {
	c           *Client
	id          string
	path        string
	interactive bool
	holds       bool // Whether Close must release the Client's hold.

	stop context.CancelFunc // Ends the event stream.
	done chan struct{}      // Closed once the event stream has ended.

	mu     sync.Mutex
	closed bool
	err    error // Why the event stream ended for good.
	subs   map[*subscriber]struct{}
	up     chan struct{} // Closed while the event stream is connected.
	// early holds the events of the stream connection that arrived before
	// its first subscriber, who gets them, and fresh whether that
	// subscriber has yet to come.
	early   []Event
	fresh   bool
	viewing string // Session reported with ViewSession.
}

type subscriber struct {
	in chan Event // Sent to and closed with Workspace.mu held.
}

// OpenWorkspace opens the project at path, which is made absolute, on the
// server. If the server already hosts it, for this or another client, the
// Workspace joins it.
//
// The server may keep hosting the project after [Workspace.Close], for
// other clients or until it shuts down.
func (c *Client) OpenWorkspace(ctx context.Context, path string, opts WorkspaceOptions) (*Workspace, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("crush: invalid workspace path: %w", err)
	}
	req := struct {
		Path           string         `json:"path"`
		ClientID       string         `json:"client_id"`
		PermissionMode PermissionMode `json:"permission_mode,omitempty"`
		DataDir        string         `json:"data_dir,omitempty"`
		Debug          bool           `json:"debug,omitempty"`
		Env            []string       `json:"env,omitempty"`
	}{abs, c.id, opts.PermissionMode, opts.DataDir, opts.Debug, opts.Env}
	var created WorkspaceInfo
	if err := c.do(ctx, http.MethodPost, "/workspaces", nil, req, &created); err != nil {
		return nil, err
	}
	return c.follow(ctx, created, opts.Interactive, true)
}

// AttachWorkspace follows a workspace the server already hosts, such as
// one a Crush TUI opened, by its ID (see [Client.Workspaces]). Unlike
// [Client.OpenWorkspace] it never creates one and does not keep it open:
// the workspace closes when the clients that opened it are done, and the
// Workspace then stops with an error matching [ErrNotFound].
func (c *Client) AttachWorkspace(ctx context.Context, id string) (*Workspace, error) {
	var info WorkspaceInfo
	if err := c.do(ctx, http.MethodGet, "/workspaces/"+url.PathEscape(id), nil, nil, &info); err != nil {
		return nil, err
	}
	return c.follow(ctx, info, false, false)
}

// Workspaces lists the workspaces the server hosts.
func (c *Client) Workspaces(ctx context.Context) ([]WorkspaceInfo, error) {
	rsp, err := c.send(ctx, http.MethodGet, "/workspaces", nil, nil)
	if err != nil {
		return nil, err
	}
	defer rsp.Body.Close()
	// Each entry carries its workspace's whole config, often hundreds of
	// KB, so the list is decoded one entry at a time rather than whole.
	dec := json.NewDecoder(rsp.Body)
	fail := func(err error) ([]WorkspaceInfo, error) {
		return nil, fmt.Errorf("crush: decode GET /workspaces response: %w", err)
	}
	if tok, err := dec.Token(); err != nil || tok == nil {
		return nil, err // A null list is an empty one.
	}
	var list []WorkspaceInfo
	for dec.More() {
		var info WorkspaceInfo
		if err := dec.Decode(&info); err != nil {
			return fail(err)
		}
		list = append(list, info)
	}
	if _, err := dec.Token(); err != nil {
		return fail(err)
	}
	return list, nil
}

// WorkspaceInfo describes a workspace the server hosts.
type WorkspaceInfo struct {
	ID             string         `json:"id"`
	Path           string         `json:"path"`
	PermissionMode PermissionMode `json:"permission_mode"`
}

// follow opens the event stream of a workspace and returns it. holds
// reports whether the Client holds the workspace open, and so releases it
// on close.
func (c *Client) follow(ctx context.Context, info WorkspaceInfo, interactive, holds bool) (*Workspace, error) {
	streamCtx, stop := context.WithCancel(context.Background())
	w := &Workspace{
		c:           c,
		id:          info.ID,
		path:        info.Path,
		interactive: interactive,
		holds:       holds,
		stop:        stop,
		done:        make(chan struct{}),
		subs:        make(map[*subscriber]struct{}),
		up:          make(chan struct{}),
		fresh:       true,
	}
	close(w.up)
	// The stream outlives ctx, which only bounds opening it.
	unbind := context.AfterFunc(ctx, stop)
	rsp, err := w.openStream(streamCtx)
	if !unbind() && err == nil {
		rsp.Body.Close()
		err = ctx.Err()
	}
	if err == nil {
		c.mu.Lock()
		if c.closed {
			err = ErrClosed
		} else {
			c.workspaces[w] = struct{}{}
		}
		c.mu.Unlock()
	}
	if err != nil {
		stop()
		if rsp != nil {
			rsp.Body.Close()
		}
		_ = w.release()
		return nil, err
	}
	go w.stream(streamCtx, rsp)
	return w, nil
}

// ID returns the server's ID for the workspace.
func (w *Workspace) ID() string { return w.id }

// Path returns the project's absolute path.
func (w *Workspace) Path() string { return w.path }

// Close closes the event stream and releases the Client's hold on the
// workspace. Event channels close. Closing a closed Workspace does nothing.
func (w *Workspace) Close() error {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return nil
	}
	w.closed = true
	w.mu.Unlock()

	w.stop()
	<-w.done
	w.c.mu.Lock()
	delete(w.c.workspaces, w)
	w.c.mu.Unlock()
	return w.release()
}

func (w *Workspace) release() error {
	if !w.holds {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	q := url.Values{"client_id": {w.c.id}}
	err := w.c.do(ctx, http.MethodDelete, w.route(""), q, nil, nil)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}

// Events streams what happens in the workspace until ctx ends. Cancel ctx
// once you stop reading.
//
// The channel also closes when the connection to the server drops or the
// subscriber falls more than 1024 events behind, since events are lost
// then. Re-read the state you show and call Events again; the Workspace
// reconnects on its own.
//
// Permission requests and questions only arrive for the session set with
// [Workspace.ViewSession], or for every session until one is set.
//
// While the Workspace is reconnecting, Events waits for the stream to be
// back, so that a subscription never starts in the middle of a gap. The
// first subscription after the stream opens or reconnects also gets what
// arrived before it, such as the session each client views and the host
// theme, which the server sends as the stream opens.
func (w *Workspace) Events(ctx context.Context) (<-chan Event, error) {
	s := &subscriber{in: make(chan Event, subscriberBuffer)}
	for {
		w.mu.Lock()
		switch {
		case w.closed:
			w.mu.Unlock()
			return nil, ErrClosed
		case w.err != nil:
			w.mu.Unlock()
			return nil, w.err
		}
		up := w.up
		select {
		case <-up:
			w.subs[s] = struct{}{}
			if w.fresh {
				for _, ev := range w.early {
					s.in <- ev
				}
				w.early, w.fresh = nil, false
			}
			w.mu.Unlock()
		default:
			w.mu.Unlock()
			select {
			case <-up:
			case <-w.done:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			continue
		}
		break
	}

	out := make(chan Event)
	go func() {
		defer close(out)
		defer w.unsubscribe(s)
		for {
			select {
			case ev, ok := <-s.in:
				if !ok {
					return
				}
				select {
				case out <- ev:
				case <-ctx.Done():
					return
				}
			case <-ctx.Done():
				return
			}
		}
	}()
	return out, nil
}

// ViewSession tells the server which session this Client is showing, or
// none for "". Only that session's permission requests and questions are
// then delivered to it, and a run in it is not cancelled when another
// client stops viewing it. [Workspace.Prompt] calls it for its session.
//
// A Client views one session at a time in a workspace. To answer prompts in
// several sessions at once, use a Client for each.
//
// Servers without the feature deliver every session's requests; there it
// does nothing.
func (w *Workspace) ViewSession(ctx context.Context, sessionID string) error {
	w.mu.Lock()
	w.viewing = sessionID
	w.mu.Unlock()
	return w.reportViewing(ctx, sessionID)
}

func (w *Workspace) reportViewing(ctx context.Context, sessionID string) error {
	q := url.Values{"client_id": {w.c.id}}
	body := map[string]string{"session_id": sessionID}
	return w.c.optional(ctx, "view session", http.MethodPost, w.route("/current-session"), q, body, nil)
}

// NewSession starts a session with the given title. The agent retitles it
// after the first prompt if the title is empty.
func (w *Workspace) NewSession(ctx context.Context, title string) (Session, error) {
	var s Session
	err := w.c.do(ctx, http.MethodPost, w.route("/sessions"), nil, map[string]string{"title": title}, &s)
	return s, err
}

// Session returns the session with the given ID.
func (w *Workspace) Session(ctx context.Context, id string) (Session, error) {
	var s Session
	err := w.c.do(ctx, http.MethodGet, w.route("/sessions/"+url.PathEscape(id)), nil, nil, &s)
	return s, err
}

// Sessions returns the workspace's sessions, most recently updated first.
func (w *Workspace) Sessions(ctx context.Context) ([]Session, error) {
	var s []Session
	err := w.c.do(ctx, http.MethodGet, w.route("/sessions"), nil, nil, &s)
	return s, err
}

// DeleteSession deletes a session and its messages.
func (w *Workspace) DeleteSession(ctx context.Context, id string) error {
	return w.c.do(ctx, http.MethodDelete, w.route("/sessions/"+url.PathEscape(id)), nil, nil, nil)
}

// Messages returns a session's messages, oldest first.
func (w *Workspace) Messages(ctx context.Context, sessionID string) ([]Message, error) {
	var m []Message
	err := w.c.do(ctx, http.MethodGet, w.route("/sessions/"+url.PathEscape(sessionID)+"/messages"), nil, nil, &m)
	return m, err
}

// Agent returns the state of the workspace's agent.
func (w *Workspace) Agent(ctx context.Context) (AgentInfo, error) {
	var info struct {
		IsBusy   bool `json:"is_busy"`
		IsReady  bool `json:"is_ready"`
		ModelCfg struct {
			Model    string `json:"model"`
			Provider string `json:"provider"`
		} `json:"model_cfg"`
		MainAgent string `json:"main_agent"`
	}
	if err := w.c.do(ctx, http.MethodGet, w.route("/agent"), nil, nil, &info); err != nil {
		return AgentInfo{}, err
	}
	return AgentInfo{
		Ready:     info.IsReady,
		Busy:      info.IsBusy,
		Model:     info.ModelCfg.Model,
		Provider:  info.ModelCfg.Provider,
		MainAgent: info.MainAgent,
	}, nil
}

// Send sends a prompt to a session and returns at once with the run's ID,
// which the run's [RunCompleteEvent] carries. Follow the run with
// [Workspace.Events]. A prompt for a busy session waits in its queue.
//
// Send first starts the agent if needed and waits up to 30 seconds for it
// to be ready, returning [ErrAgentNotReady] if it is not.
func (w *Workspace) Send(ctx context.Context, sessionID, prompt string, attachments ...Attachment) (runID string, err error) {
	if err := w.waitReady(ctx); err != nil {
		return "", err
	}
	runID = newID()
	body := struct {
		SessionID   string       `json:"session_id"`
		RunID       string       `json:"run_id"`
		Prompt      string       `json:"prompt"`
		Attachments []Attachment `json:"attachments,omitempty"`
	}{sessionID, runID, prompt, attachments}
	if err := w.c.do(ctx, http.MethodPost, w.route("/agent"), nil, body, nil); err != nil {
		return "", err
	}
	return runID, nil
}

// Prompt sends a prompt to a session and waits for the run to finish,
// returning the agent's final reply. If ctx ends first, Prompt cancels
// the run. A cancelled run returns [ErrRunCancelled].
//
// Unless the workspace uses [PermissionModeYolo] or the session is
// auto-approved, answer [PermissionEvent] from [Workspace.Events], or the
// run waits for it. In a workspace not opened as Interactive, Prompt
// dismisses the agent's questions in its session, as nobody is there to
// answer them; that can happen when a TUI shares the agent. Prompt also
// makes the session the one this Client views (see [Workspace.ViewSession]),
// so run concurrent Prompts in different sessions from different Clients.
func (w *Workspace) Prompt(ctx context.Context, sessionID, prompt string, attachments ...Attachment) (string, error) {
	sub, unsubscribe := context.WithCancel(context.WithoutCancel(ctx))
	defer unsubscribe()
	// Subscribe before sending so the run's completion cannot be missed.
	events, err := w.Events(sub)
	if err != nil {
		return "", err
	}
	// Best effort, like `crush run`: the run works without it, and the
	// session is reported again if the stream reconnects.
	if err := w.ViewSession(ctx, sessionID); err != nil {
		slog.Debug("Crush SDK: failed to report the viewed session", "session_id", sessionID, "error", err)
	}
	runID, err := w.Send(ctx, sessionID, prompt, attachments...)
	if err != nil {
		return "", err
	}
	for {
		select {
		case <-ctx.Done():
			// The run belongs to the workspace, not to this call, so it
			// would go on without anyone waiting for it.
			cancelCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			_ = w.Cancel(cancelCtx, sessionID)
			return "", ctx.Err()
		case ev, ok := <-events:
			if !ok {
				return "", ErrStreamClosed
			}
			switch e := ev.(type) {
			case RunCompleteEvent:
				if !ownsRun(e.RunID, e.SessionID, runID, sessionID) {
					continue
				}
				switch {
				case e.Cancelled:
					return e.Text, ErrRunCancelled
				case e.Error != "":
					return "", fmt.Errorf("crush: run failed: %s", e.Error)
				}
				return e.Text, nil
			case AgentErrorEvent:
				if ownsRun(e.RunID, e.SessionID, runID, sessionID) {
					return "", fmt.Errorf("crush: agent error: %s", e.Message)
				}
			case QuestionEvent:
				if !w.interactive && e.Request.SessionID == sessionID {
					if err := w.CancelQuestion(ctx, e.Request.ID); err != nil {
						slog.Debug("Crush SDK: failed to dismiss a question", "id", e.Request.ID, "error", err)
					}
				}
			}
		}
	}
}

// ownsRun reports whether an event for run eventRun in session eventSession
// belongs to the run runID in sessionID. Servers that do not echo run IDs
// leave them empty; their events are matched by session instead.
func ownsRun(eventRun, eventSession, runID, sessionID string) bool {
	if eventRun == "" {
		return eventSession == sessionID
	}
	return eventRun == runID
}

// Cancel stops the session's current run and drops its queued prompts.
func (w *Workspace) Cancel(ctx context.Context, sessionID string) error {
	return w.c.do(ctx, http.MethodPost, w.route("/agent/sessions/"+url.PathEscape(sessionID)+"/cancel"), nil, nil, nil)
}

// AnswerPermission answers a permission request. Answering a request that
// another client already answered is not an error.
func (w *Workspace) AnswerPermission(ctx context.Context, req PermissionRequest, decision PermissionDecision) error {
	// Send back the request as it arrived, with any fields a newer server
	// added that this SDK does not know.
	perm := req.raw
	if perm == nil {
		var err error
		if perm, err = json.Marshal(req); err != nil {
			return fmt.Errorf("crush: encode permission request: %w", err)
		}
	}
	body := struct {
		Permission json.RawMessage    `json:"permission"`
		Action     PermissionDecision `json:"action"`
	}{perm, decision}
	return w.c.do(ctx, http.MethodPost, w.route("/permissions/grant"), nil, body, nil)
}

// AutoApprove allows every permission request the session makes from now
// on, for as long as the server hosts the workspace. Servers without the
// feature keep asking; there it does nothing, so answer
// [PermissionEvent] or use [PermissionModeYolo] to be safe.
func (w *Workspace) AutoApprove(ctx context.Context, sessionID string) error {
	return w.c.optional(ctx, "auto-approve session", http.MethodPost, w.route("/sessions/"+url.PathEscape(sessionID)+"/auto-approve"), nil, nil, nil)
}

// SetPermissionMode changes how the workspace handles permission requests,
// for every client of it.
func (w *Workspace) SetPermissionMode(ctx context.Context, mode PermissionMode) error {
	return w.c.do(ctx, http.MethodPost, w.route("/permissions/mode"), nil, map[string]PermissionMode{"mode": mode}, nil)
}

// AnswerQuestion answers the questions of a [QuestionRequest] by its ID.
func (w *Workspace) AnswerQuestion(ctx context.Context, requestID string, answers []QuestionAnswer) error {
	body := struct {
		RequestID string           `json:"batch_request_id"`
		Answers   []QuestionAnswer `json:"responses"`
	}{requestID, answers}
	return w.c.do(ctx, http.MethodPost, w.route("/questions/answer"), nil, body, nil)
}

// CancelQuestion dismisses a [QuestionRequest] unanswered, which ends the
// agent's turn.
func (w *Workspace) CancelQuestion(ctx context.Context, requestID string) error {
	body := map[string]string{"batch_request_id": requestID}
	return w.c.do(ctx, http.MethodPost, w.route("/questions/cancel"), nil, body, nil)
}

// SetHostContext tells the agent what the host application has in view.
// The zero HostContext clears it. It fails until the agent is ready (see
// [Workspace.Agent]). Servers without the feature ignore it.
func (w *Workspace) SetHostContext(ctx context.Context, hc HostContext) error {
	return w.c.optional(ctx, "host context", http.MethodPost, w.route("/host-context"), nil, hc, nil)
}

// Info returns the workspace's ID, path and permission mode.
func (w *Workspace) Info(ctx context.Context) (WorkspaceInfo, error) {
	var info WorkspaceInfo
	err := w.c.do(ctx, http.MethodGet, w.route(""), nil, nil, &info)
	return info, err
}

// Config decodes the workspace's resolved configuration, in the shape of
// crush.json, into out. Decode only the fields you need: the rest of the
// shape changes between Crush versions.
func (w *Workspace) Config(ctx context.Context, out any) error {
	return w.c.do(ctx, http.MethodGet, w.route("/config"), nil, nil, out)
}

// AddNote keeps text for the session's next prompt, which the agent reads
// with it, such as why the user turned down an edit. It starts no run and
// is not shown in the chat. Like [Workspace.SetHostContext] it fails until
// the agent is ready. Servers without the feature drop the note.
func (w *Workspace) AddNote(ctx context.Context, sessionID, text string) error {
	return w.c.optional(ctx, "session notes", http.MethodPost,
		w.route("/agent/sessions/"+url.PathEscape(sessionID)+"/notes"), nil, map[string]string{"text": text}, nil)
}

// SetTheme gives every client of the workspace the host application's
// theme, or takes it back with nil. Servers without the feature keep their
// own theme.
func (w *Workspace) SetTheme(ctx context.Context, theme *HostTheme) error {
	q := url.Values{"client_id": {w.c.id}}
	body := struct {
		Theme *HostTheme `json:"theme"`
	}{theme}
	return w.c.optional(ctx, "host theme", http.MethodPost, w.route("/theme"), q, body, nil)
}

// route returns the API path of p within the workspace.
func (w *Workspace) route(p string) string {
	return "/workspaces/" + url.PathEscape(w.id) + p
}

// waitReady starts the agent if it is not running and polls it until it
// is ready, for up to agentReadyTimeout.
func (w *Workspace) waitReady(ctx context.Context) error {
	info, err := w.Agent(ctx)
	if err == nil && info.Ready {
		return nil
	}
	// The server builds the agent once a client asks for it. Asking again
	// is harmless.
	body := map[string]bool{"interactive": w.interactive}
	if err := w.c.optional(ctx, "agent init", http.MethodPost, w.route("/agent/init"), nil, body, nil); err != nil {
		if errors.Is(err, ErrNotFound) {
			return err
		}
		return fmt.Errorf("%w: %w", ErrAgentNotReady, err)
	}
	deadline := time.Now().Add(agentReadyTimeout)
	for {
		info, err := w.Agent(ctx)
		switch {
		case err == nil && info.Ready:
			return nil
		case errors.Is(err, ErrNotFound):
			return err
		case time.Now().After(deadline):
			if err != nil {
				return fmt.Errorf("%w: %w", ErrAgentNotReady, err)
			}
			return ErrAgentNotReady
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
}

func (w *Workspace) openStream(ctx context.Context) (*http.Response, error) {
	q := url.Values{"client_id": {w.c.id}}
	return w.c.send(ctx, http.MethodGet, w.route("/events"), q, nil)
}

// stream reads the event stream until ctx ends, reconnecting whenever it
// drops. It gives up for good once the workspace is gone.
func (w *Workspace) stream(ctx context.Context, rsp *http.Response) {
	defer close(w.done)
	var backoff time.Duration
	for {
		if rsp != nil {
			w.read(rsp.Body)
			rsp.Body.Close()
		}
		// Events are lost until the stream is back, so end every
		// subscription rather than leave a silent gap.
		w.endSubscribers()

		backoff = min(max(2*backoff, 250*time.Millisecond), 5*time.Second)
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		var err error
		rsp, err = w.openStream(ctx)
		switch {
		case errors.Is(err, ErrNotFound):
			w.mu.Lock()
			w.err = fmt.Errorf("crush: workspace %s is gone: %w", w.id, err)
			w.mu.Unlock()
			return
		case err != nil:
			rsp = nil
			continue
		}
		backoff = 0
		w.mu.Lock()
		viewing := w.viewing
		w.mu.Unlock()
		if viewing != "" {
			_ = w.reportViewing(ctx, viewing)
		}
		// Nothing is read until the next turn of the loop, so subscribers
		// that join from here on see every event of this connection.
		w.mu.Lock()
		close(w.up)
		w.mu.Unlock()
	}
}

// read dispatches the events of one stream connection until it ends. The
// server writes each event as a "data: <json>" line.
func (w *Workspace) read(body io.Reader) {
	r := bufio.NewReader(body)
	for {
		line, err := r.ReadBytes('\n')
		if err != nil {
			return
		}
		data, ok := bytes.CutPrefix(bytes.TrimSpace(line), []byte("data:"))
		if !ok {
			continue
		}
		ev, err := decodeEvent(bytes.TrimSpace(data))
		if err != nil {
			slog.Debug("Crush SDK: skipping an event that failed to decode", "error", err)
			continue
		}
		w.dispatch(ev)
	}
}

func (w *Workspace) dispatch(ev Event) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.fresh && len(w.early) < subscriberBuffer {
		w.early = append(w.early, ev)
	}
	for s := range w.subs {
		select {
		case s.in <- ev:
		default:
			// The subscriber fell too far behind.
			delete(w.subs, s)
			close(s.in)
		}
	}
}

// endSubscribers ends every subscription and marks the stream as down.
func (w *Workspace) endSubscribers() {
	w.mu.Lock()
	defer w.mu.Unlock()
	for s := range w.subs {
		close(s.in)
	}
	clear(w.subs)
	w.early, w.fresh = nil, true
	select {
	case <-w.up:
		w.up = make(chan struct{})
	default:
	}
}

func (w *Workspace) unsubscribe(s *subscriber) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if _, ok := w.subs[s]; ok {
		delete(w.subs, s)
		close(s.in)
	}
}
