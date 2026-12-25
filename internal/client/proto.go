package client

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
	"slices"
	"strings"
	"time"

	"charm.land/catwalk/v3/pkg/catwalk"
	"charm.land/powernap/lsp/protocol"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/pubsub"
)

// ListWorkspaces retrieves all workspaces from the server.
func (c *Client) ListWorkspaces(ctx context.Context) ([]proto.Workspace, error) {
	rsp, err := c.get(ctx, "/workspaces", nil, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to list workspaces: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return nil, fmt.Errorf("failed to list workspaces: %w", err)
	}
	var workspaces []proto.Workspace
	if err := json.NewDecoder(rsp.Body).Decode(&workspaces); err != nil {
		return nil, fmt.Errorf("failed to decode workspaces: %w", err)
	}
	return workspaces, nil
}

// ListProjects retrieves the projects Crush was used in on the server's
// machine, the latest first. A server predating the route yields
// [ErrUnsupported].
func (c *Client) ListProjects(ctx context.Context) ([]proto.Project, error) {
	rsp, err := c.get(ctx, "/projects", nil, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to list projects: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkRouteStatus(rsp); err != nil {
		return nil, fmt.Errorf("failed to list projects: %w", err)
	}
	var projects []proto.Project
	if err := json.NewDecoder(rsp.Body).Decode(&projects); err != nil {
		return nil, fmt.Errorf("failed to decode projects: %w", err)
	}
	return projects, nil
}

// CreateWorkspace creates a new workspace on the server.
func (c *Client) CreateWorkspace(ctx context.Context, ws proto.Workspace) (*proto.Workspace, error) {
	ws.ClientID = c.clientID
	// The project's commands get this environment and have no use for the token.
	ws.Env = slices.DeleteFunc(slices.Clone(ws.Env), func(kv string) bool {
		return strings.HasPrefix(kv, config.ServerTokenEnv+"=")
	})
	rsp, err := c.post(ctx, "/workspaces", nil, jsonBody(ws), http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return nil, fmt.Errorf("failed to create workspace: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return nil, fmt.Errorf("failed to create workspace: %w", err)
	}
	var created proto.Workspace
	if err := json.NewDecoder(rsp.Body).Decode(&created); err != nil {
		return nil, fmt.Errorf("failed to decode workspace: %w", err)
	}
	return &created, nil
}

// GetWorkspace retrieves a workspace from the server.
func (c *Client) GetWorkspace(ctx context.Context, id string) (*proto.Workspace, error) {
	rsp, err := c.get(ctx, fmt.Sprintf("/workspaces/%s", id), nil, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get workspace: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return nil, fmt.Errorf("failed to get workspace: %w", err)
	}
	var ws proto.Workspace
	if err := json.NewDecoder(rsp.Body).Decode(&ws); err != nil {
		return nil, fmt.Errorf("failed to decode workspace: %w", err)
	}
	return &ws, nil
}

// DeleteWorkspace deletes a workspace on the server.
func (c *Client) DeleteWorkspace(ctx context.Context, id string) error {
	q := url.Values{"client_id": []string{c.clientID}}
	rsp, err := c.delete(ctx, fmt.Sprintf("/workspaces/%s", id), q, nil)
	if err != nil {
		return fmt.Errorf("failed to delete workspace: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return fmt.Errorf("failed to delete workspace: %w", err)
	}
	return nil
}

// SetCurrentSession reports the client's current-session selection
// for the named workspace. An empty sessionID clears the entry. The
// request carries the process-scoped client ID minted in [NewClient]
// as a query parameter so the server can route the update to the
// correct [clientState] entry.
func (c *Client) SetCurrentSession(ctx context.Context, workspaceID, sessionID string) error {
	q := url.Values{"client_id": []string{c.clientID}}
	rsp, err := c.post(
		ctx,
		fmt.Sprintf("/workspaces/%s/current-session", workspaceID),
		q,
		jsonBody(proto.CurrentSession{SessionID: sessionID}),
		http.Header{"Content-Type": []string{"application/json"}},
	)
	if err != nil {
		return fmt.Errorf("failed to set current session: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return fmt.Errorf("failed to set current session: %w", err)
	}
	return nil
}

// EventsOption configures an event subscription.
type EventsOption func(url.Values)

// HostTerminals marks the subscriber as a TUI that can open the agent's
// interactive terminals, so the server may route terminal calls to it.
func HostTerminals() EventsOption {
	return func(q url.Values) { q.Set("terminal_host", "1") }
}

// ViewingSession tells the server which session the subscriber views, "" for
// none, before it sends any prompt. Servers that predate this ignore it, so
// [Client.SetCurrentSession] must follow.
func ViewingSession(sessionID string) EventsOption {
	return func(q url.Values) { q.Set("session_id", sessionID) }
}

// SubscribeEvents subscribes to server-sent events for a workspace.
// It delivers decoded events only; see [Client.SubscribeEventStream] for
// event ids and resuming a dropped stream.
func (c *Client) SubscribeEvents(ctx context.Context, id string, opts ...EventsOption) (<-chan any, error) {
	stream, err := c.SubscribeEventStream(ctx, id, "", opts...)
	if err != nil {
		return nil, err
	}
	events := make(chan any, 100)
	go func() {
		defer close(events)
		for ev := range stream {
			if !sendEvent(ctx, events, ev.Payload) {
				return
			}
		}
	}()
	return events, nil
}

// StreamEvent is one event of a workspace event stream.
type StreamEvent struct {
	// ID is the event's SSE id, or empty for events that have none (the
	// host theme and client session snapshots sent on attach). A client
	// resumes a dropped stream from the last non-empty ID it saw.
	ID string
	// Payload is the decoded event, such as a
	// pubsub.Event[proto.Message], or a [proto.Resync] when the stream
	// could not resume: the caller must then re-read the state it shows.
	Payload any
}

// SubscribeEventStream subscribes to server-sent events for a workspace,
// with their ids. A non-empty lastEventID resumes after that event: the
// server first replays the events missed since, or sends a [proto.Resync]
// payload when it cannot. The channel closes when the stream ends.
func (c *Client) SubscribeEventStream(ctx context.Context, id, lastEventID string, opts ...EventsOption) (<-chan StreamEvent, error) {
	events := make(chan StreamEvent, 100)
	q := url.Values{"client_id": []string{c.clientID}}
	for _, opt := range opts {
		opt(q)
	}
	headers := http.Header{
		"Accept":        []string{"text/event-stream"},
		"Cache-Control": []string{"no-cache"},
		"Connection":    []string{"keep-alive"},
	}
	if lastEventID != "" {
		headers.Set("Last-Event-ID", lastEventID)
	}
	//nolint:bodyclose
	rsp, err := c.get(ctx, fmt.Sprintf("/workspaces/%s/events", id), q, headers)
	if err != nil {
		return nil, fmt.Errorf("failed to subscribe to events: %w", err)
	}

	if err := checkStatus(rsp); err != nil {
		rsp.Body.Close()
		return nil, fmt.Errorf("failed to subscribe to events: %w", err)
	}

	go func() {
		defer rsp.Body.Close()
		defer close(events)

		scr := bufio.NewReader(rsp.Body)
		// eventID is the id field of the event being read. Per the SSE
		// spec an id applies to the event it is part of, which ends at
		// a blank line.
		var eventID string
		for {
			line, err := scr.ReadBytes('\n')
			if err != nil {
				// Any read error ends the stream: a response body that
				// failed once keeps failing, so closing events is what
				// lets the caller reconnect.
				if ctx.Err() == nil && !errors.Is(err, io.EOF) {
					slog.Warn("Events stream ended", "error", err)
				}
				return
			}
			line = bytes.TrimSpace(line)
			// A comment line is the server's heartbeat.
			if bytes.HasPrefix(line, []byte(":")) {
				continue
			}
			if len(line) == 0 {
				eventID = ""
				continue
			}

			if v, ok := bytes.CutPrefix(line, []byte("id:")); ok {
				eventID = string(bytes.TrimSpace(v))
				continue
			}

			data, ok := bytes.CutPrefix(line, []byte("data:"))
			if !ok {
				slog.Warn("Invalid event format", "line", string(line))
				continue
			}

			data = bytes.TrimSpace(data)

			var p pubsub.Payload
			if err := json.Unmarshal(data, &p); err != nil {
				slog.Error("Unmarshaling event envelope", "error", err)
				continue
			}

			ev, ok := decodeEventPayload(p)
			if !ok {
				slog.Warn("Unknown event type", "type", p.Type)
				continue
			}
			if !sendStreamEvent(ctx, events, StreamEvent{ID: eventID, Payload: ev}) {
				return
			}
		}
	}()

	return events, nil
}

// decodeEventPayload decodes an SSE envelope into its typed event. It
// reports false for unknown payload types.
func decodeEventPayload(p pubsub.Payload) (any, bool) {
	switch p.Type {
	case pubsub.PayloadTypeLSPEvent:
		return decodeAs[pubsub.Event[proto.LSPEvent]](p.Payload)
	case pubsub.PayloadTypeToolProgress:
		return decodeAs[pubsub.Event[proto.ToolProgress]](p.Payload)
	case pubsub.PayloadTypeShellProgress:
		return decodeAs[pubsub.Event[proto.ShellProgress]](p.Payload)
	case pubsub.PayloadTypeMCPEvent:
		return decodeAs[pubsub.Event[proto.MCPEvent]](p.Payload)
	case pubsub.PayloadTypePermissionRequest:
		return decodeAs[pubsub.Event[proto.PermissionRequest]](p.Payload)
	case pubsub.PayloadTypePermissionNotification:
		return decodeAs[pubsub.Event[proto.PermissionNotification]](p.Payload)
	case pubsub.PayloadTypeQuestionRequest:
		return decodeAs[pubsub.Event[proto.QuestionRequest]](p.Payload)
	case pubsub.PayloadTypeQuestionNotification:
		return decodeAs[pubsub.Event[proto.QuestionNotification]](p.Payload)
	case pubsub.PayloadTypePinentryPromptRequest:
		return decodeAs[pubsub.Event[proto.PinentryPromptRequest]](p.Payload)
	case pubsub.PayloadTypePinentryNotification:
		return decodeAs[pubsub.Event[proto.PinentryNotification]](p.Payload)
	case pubsub.PayloadTypeSSHPromptRequest:
		return decodeAs[pubsub.Event[proto.SSHPromptRequest]](p.Payload)
	case pubsub.PayloadTypeSSHNotification:
		return decodeAs[pubsub.Event[proto.SSHNotification]](p.Payload)
	case pubsub.PayloadTypeHostCall:
		return decodeAs[pubsub.Event[proto.HostCall]](p.Payload)
	case pubsub.PayloadTypeLSPHost:
		return decodeAs[pubsub.Event[proto.LSPHostState]](p.Payload)
	case pubsub.PayloadTypeTerminalCall:
		return decodeAs[pubsub.Event[proto.TerminalCall]](p.Payload)
	case pubsub.PayloadTypeTerminal:
		return decodeAs[pubsub.Event[proto.Terminal]](p.Payload)
	case pubsub.PayloadTypeMessage:
		return decodeAs[pubsub.Event[proto.Message]](p.Payload)
	case pubsub.PayloadTypeSession:
		return decodeAs[pubsub.Event[proto.Session]](p.Payload)
	case pubsub.PayloadTypeFile:
		return decodeAs[pubsub.Event[proto.File]](p.Payload)
	case pubsub.PayloadTypeAgentEvent:
		return decodeAs[pubsub.Event[proto.AgentEvent]](p.Payload)
	case pubsub.PayloadTypeConfigChanged:
		return decodeAs[pubsub.Event[proto.ConfigChanged]](p.Payload)
	case pubsub.PayloadTypeSkillsEvent:
		return decodeAs[pubsub.Event[proto.SkillsEvent]](p.Payload)
	case pubsub.PayloadTypeRunComplete:
		return decodeAs[pubsub.Event[proto.RunComplete]](p.Payload)
	case pubsub.PayloadTypePluginNotice:
		return decodeAs[pubsub.Event[proto.PluginNotice]](p.Payload)
	case pubsub.PayloadTypeUpdateAvailable:
		return decodeAs[pubsub.Event[proto.UpdateAvailable]](p.Payload)
	case pubsub.PayloadTypeHostTheme:
		return decodeAs[pubsub.Event[proto.HostThemeState]](p.Payload)
	case pubsub.PayloadTypeClientSession:
		return decodeAs[pubsub.Event[proto.ClientSession]](p.Payload)
	case pubsub.PayloadTypePermissionModeChanged:
		return decodeAs[pubsub.Event[proto.PermissionModeEvent]](p.Payload)
	case pubsub.PayloadTypePromptQueueChanged:
		return decodeAs[pubsub.Event[proto.PromptQueue]](p.Payload)
	case pubsub.PayloadTypeResync:
		return decodeAs[proto.Resync](p.Payload)
	default:
		return nil, false
	}
}

// decodeAs decodes raw into a T. Malformed payloads decode to what could
// be read, as before, rather than being dropped.
func decodeAs[T any](raw json.RawMessage) (any, bool) {
	var e T
	_ = json.Unmarshal(raw, &e)
	return e, true
}

func sendStreamEvent(ctx context.Context, evc chan StreamEvent, ev StreamEvent) bool {
	if ctx.Err() != nil {
		return false
	}
	select {
	case evc <- ev:
		return true
	case <-ctx.Done():
		return false
	}
}

func sendEvent(ctx context.Context, evc chan any, ev any) bool {
	if ctx.Err() != nil {
		return false
	}
	select {
	case evc <- ev:
		return true
	case <-ctx.Done():
		return false
	}
}

// GetLSPDiagnostics retrieves LSP diagnostics for a specific LSP client.
func (c *Client) GetLSPDiagnostics(ctx context.Context, id string, lspName string) (map[protocol.DocumentURI][]protocol.Diagnostic, error) {
	rsp, err := c.get(ctx, fmt.Sprintf("/workspaces/%s/lsps/%s/diagnostics", id, lspName), nil, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get LSP diagnostics: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return nil, fmt.Errorf("failed to get LSP diagnostics: %w", err)
	}
	var diagnostics map[protocol.DocumentURI][]protocol.Diagnostic
	if err := json.NewDecoder(rsp.Body).Decode(&diagnostics); err != nil {
		return nil, fmt.Errorf("failed to decode LSP diagnostics: %w", err)
	}
	return diagnostics, nil
}

// GetLSPDiagnosticCounts retrieves the number of diagnostics a specific
// LSP client reports, by severity. A server answers 404, reported as
// [ErrNotFound], when it does not know the workspace or the LSP client,
// or when it predates the endpoint.
func (c *Client) GetLSPDiagnosticCounts(ctx context.Context, id string, lspName string) (proto.LSPDiagnosticCounts, error) {
	rsp, err := c.get(ctx, fmt.Sprintf("/workspaces/%s/lsps/%s/diagnostic-counts", id, lspName), nil, nil)
	if err != nil {
		return proto.LSPDiagnosticCounts{}, fmt.Errorf("failed to get LSP diagnostic counts: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return proto.LSPDiagnosticCounts{}, fmt.Errorf("failed to get LSP diagnostic counts: %w", err)
	}
	var counts proto.LSPDiagnosticCounts
	if err := json.NewDecoder(rsp.Body).Decode(&counts); err != nil {
		return proto.LSPDiagnosticCounts{}, fmt.Errorf("failed to decode LSP diagnostic counts: %w", err)
	}
	return counts, nil
}

// GetLSPs retrieves the LSP client states for a workspace.
func (c *Client) GetLSPs(ctx context.Context, id string) (map[string]proto.LSPClientInfo, error) {
	rsp, err := c.get(ctx, fmt.Sprintf("/workspaces/%s/lsps", id), nil, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get LSPs: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return nil, fmt.Errorf("failed to get LSPs: %w", err)
	}
	var lsps map[string]proto.LSPClientInfo
	if err := json.NewDecoder(rsp.Body).Decode(&lsps); err != nil {
		return nil, fmt.Errorf("failed to decode LSPs: %w", err)
	}
	return lsps, nil
}

// MCPGetStates retrieves the MCP client states for a workspace.
func (c *Client) MCPGetStates(ctx context.Context, id string) (map[string]proto.MCPClientInfo, error) {
	rsp, err := c.get(ctx, fmt.Sprintf("/workspaces/%s/mcp/states", id), nil, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get MCP states: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return nil, fmt.Errorf("failed to get MCP states: %w", err)
	}
	var states map[string]proto.MCPClientInfo
	if err := json.NewDecoder(rsp.Body).Decode(&states); err != nil {
		return nil, fmt.Errorf("failed to decode MCP states: %w", err)
	}
	return states, nil
}

// MCPPendingAuth retrieves the MCP servers awaiting OAuth authentication
// for a workspace.
func (c *Client) MCPPendingAuth(ctx context.Context, id string) ([]proto.MCPPendingAuthServer, error) {
	rsp, err := c.get(ctx, fmt.Sprintf("/workspaces/%s/mcp/pending-auth", id), nil, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get MCP pending auth: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return nil, fmt.Errorf("failed to get MCP pending auth: %w", err)
	}
	var pending []proto.MCPPendingAuthServer
	if err := json.NewDecoder(rsp.Body).Decode(&pending); err != nil {
		return nil, fmt.Errorf("failed to decode MCP pending auth: %w", err)
	}
	return pending, nil
}

// MCPAuthURL retrieves the current OAuth authorization URL for a named MCP
// server, if a flow is in progress.
func (c *Client) MCPAuthURL(ctx context.Context, id, name string) (string, error) {
	q := url.Values{"name": []string{name}}
	rsp, err := c.get(ctx, fmt.Sprintf("/workspaces/%s/mcp/auth-url", id), q, nil)
	if err != nil {
		return "", fmt.Errorf("failed to get MCP auth URL: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return "", fmt.Errorf("failed to get MCP auth URL: %w", err)
	}
	var resp proto.MCPAuthResponse
	if err := json.NewDecoder(rsp.Body).Decode(&resp); err != nil {
		return "", fmt.Errorf("failed to decode MCP auth URL: %w", err)
	}
	return resp.AuthURL, nil
}

// MCPAuthenticate runs the OAuth flow for a named MCP server. The server's
// local browser is suppressed; the caller is responsible for surfacing the
// authorization URL (via polling [Client.MCPPendingAuth] / state events)
// and opening it on the user's machine. The call blocks until the flow
// completes, fails, or ctx is cancelled.
func (c *Client) MCPAuthenticate(ctx context.Context, id, name string) error {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/mcp/auth", id), nil,
		jsonBody(proto.MCPNameRequest{Name: name}),
		http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return fmt.Errorf("failed to authenticate MCP: %w", err)
	}
	defer rsp.Body.Close()
	if rsp.StatusCode != http.StatusOK {
		var e proto.Error
		if err := json.NewDecoder(rsp.Body).Decode(&e); err == nil && e.Message != "" {
			return fmt.Errorf("failed to authenticate MCP: %s", e.Message)
		}
		return fmt.Errorf("failed to authenticate MCP: status code %d", rsp.StatusCode)
	}
	return nil
}

// MCPRefreshPrompts refreshes prompts for a named MCP client.
func (c *Client) MCPRefreshPrompts(ctx context.Context, id, name string) error {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/mcp/refresh-prompts", id), nil,
		jsonBody(struct {
			Name string `json:"name"`
		}{Name: name}),
		http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return fmt.Errorf("failed to refresh MCP prompts: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return fmt.Errorf("failed to refresh MCP prompts: %w", err)
	}
	return nil
}

// MCPRefreshResources refreshes resources for a named MCP client.
func (c *Client) MCPRefreshResources(ctx context.Context, id, name string) error {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/mcp/refresh-resources", id), nil,
		jsonBody(struct {
			Name string `json:"name"`
		}{Name: name}),
		http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return fmt.Errorf("failed to refresh MCP resources: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return fmt.Errorf("failed to refresh MCP resources: %w", err)
	}
	return nil
}

// GetAgentSessionQueuedPrompts retrieves the number of queued prompts for a
// session.
func (c *Client) GetAgentSessionQueuedPrompts(ctx context.Context, id string, sessionID string) (int, error) {
	rsp, err := c.get(ctx, fmt.Sprintf("/workspaces/%s/agent/sessions/%s/prompts/queued", id, sessionID), nil, nil)
	if err != nil {
		return 0, fmt.Errorf("failed to get session agent queued prompts: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return 0, fmt.Errorf("failed to get session agent queued prompts: %w", err)
	}
	var count int
	if err := json.NewDecoder(rsp.Body).Decode(&count); err != nil {
		return 0, fmt.Errorf("failed to decode session agent queued prompts: %w", err)
	}
	return count, nil
}

// GetAgentSessionRunningJobs retrieves the number of background shells the
// agent has running for a session's tree.
func (c *Client) GetAgentSessionRunningJobs(ctx context.Context, id string, sessionID string) (int, error) {
	rsp, err := c.get(ctx, fmt.Sprintf("/workspaces/%s/agent/sessions/%s/jobs/running", id, sessionID), nil, nil)
	if err != nil {
		return 0, fmt.Errorf("failed to get session running jobs: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return 0, fmt.Errorf("failed to get session running jobs: %w", err)
	}
	var count int
	if err := json.NewDecoder(rsp.Body).Decode(&count); err != nil {
		return 0, fmt.Errorf("failed to decode session running jobs: %w", err)
	}
	return count, nil
}

// ClearAgentSessionQueuedPrompts clears the queued prompts for a session.
func (c *Client) ClearAgentSessionQueuedPrompts(ctx context.Context, id string, sessionID string) error {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/agent/sessions/%s/prompts/clear", id, sessionID), nil, nil, nil)
	if err != nil {
		return fmt.Errorf("failed to clear session agent queued prompts: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return fmt.Errorf("failed to clear session agent queued prompts: %w", err)
	}
	return nil
}

// CancelAgentSessionQueuedPrompt takes one queued prompt out of a session's
// queue: the nth, counting from zero, of those that read prompt. It reports
// whether the prompt was still queued.
func (c *Client) CancelAgentSessionQueuedPrompt(ctx context.Context, id, sessionID, prompt string, nth int) (bool, error) {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/agent/sessions/%s/prompts/cancel", id, sessionID), nil,
		jsonBody(proto.QueuedPromptCancel{Prompt: prompt, Nth: nth}), http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return false, fmt.Errorf("failed to cancel queued prompt: %w", err)
	}
	defer rsp.Body.Close()
	if rsp.StatusCode != http.StatusOK {
		return false, fmt.Errorf("failed to cancel queued prompt: status code %d", rsp.StatusCode)
	}
	var canceled bool
	if err := json.NewDecoder(rsp.Body).Decode(&canceled); err != nil {
		return false, fmt.Errorf("failed to decode queued prompt cancel: %w", err)
	}
	return canceled, nil
}

// GetAgentInfo retrieves the agent status for a workspace.
func (c *Client) GetAgentInfo(ctx context.Context, id string) (*proto.AgentInfo, error) {
	rsp, err := c.get(ctx, fmt.Sprintf("/workspaces/%s/agent", id), nil, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get agent status: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return nil, fmt.Errorf("failed to get agent status: %w", err)
	}
	var info proto.AgentInfo
	if err := json.NewDecoder(rsp.Body).Decode(&info); err != nil {
		return nil, fmt.Errorf("failed to decode agent status: %w", err)
	}
	return &info, nil
}

// UpdateAgent triggers an agent model update on the server.
func (c *Client) UpdateAgent(ctx context.Context, id string) error {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/agent/update", id), nil, nil, nil)
	if err != nil {
		return fmt.Errorf("failed to update agent: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return fmt.Errorf("failed to update agent: %w", err)
	}
	return nil
}

// SetSessionModel pins a session to a model selection on the server,
// applying from its next turn.
func (c *Client) SetSessionModel(ctx context.Context, id, sessionID string, model config.SelectedModel) error {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/agent/sessions/%s/model", id, sessionID), nil,
		jsonBody(proto.AgentSetSessionModelRequest{Model: model}), http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return fmt.Errorf("failed to set session model: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return fmt.Errorf("failed to set session model: %w", err)
	}
	return nil
}

// SetSessionSmallModel pins the model a session on the server uses for titles
// and web pages.
func (c *Client) SetSessionSmallModel(ctx context.Context, id, sessionID string, model config.SelectedModel) error {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/agent/sessions/%s/small-model", id, sessionID), nil,
		jsonBody(proto.AgentSetSessionModelRequest{Model: model}), http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return fmt.Errorf("failed to set session small model: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return fmt.Errorf("failed to set session small model: %w", err)
	}
	return nil
}

// SetMainAgent switches the workspace's active agent (e.g. "coder" or
// "plan") on the server.
func (c *Client) SetMainAgent(ctx context.Context, id, agentID string) error {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/agent/main", id), nil, jsonBody(proto.AgentSetMainRequest{AgentID: agentID}), http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return fmt.Errorf("failed to set main agent: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return fmt.Errorf("failed to set main agent: %w", err)
	}
	return nil
}

// SendMessage sends a message to the agent for a workspace.
//
// When runID is non-empty it is echoed back on the resulting
// proto.RunComplete event, giving the caller a unique correlator
// for completion detection. Pass "" when the caller does not need
// to distinguish its own turn's terminal event from any concurrent
// turn on the same session (e.g. interactive TUI usage).
//
// There is no channel parameter on purpose: the channel binding of a
// run is set server-side by the channel injection path, never sent
// from a client.
func (c *Client) SendMessage(ctx context.Context, id string, sessionID, runID, prompt string, attachments ...message.Attachment) error {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/agent", id), nil, jsonBody(proto.AgentMessage{
		HiddenUserMessage: message.HiddenUserMessage(ctx),
		SessionID:         sessionID,
		RunID:             runID,
		ClientID:          c.clientID,
		Prompt:            prompt,
		Attachments:       proto.AttachmentsFromMessage(attachments),
	}), http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return fmt.Errorf("failed to send message to agent: %w", err)
	}
	defer rsp.Body.Close()
	if rsp.StatusCode != http.StatusOK && rsp.StatusCode != http.StatusAccepted {
		if msg := decodeErrorMessage(rsp.Body); msg != "" {
			return fmt.Errorf("failed to send message to agent: status code %d: %s", rsp.StatusCode, msg)
		}
		return fmt.Errorf("failed to send message to agent: status code %d", rsp.StatusCode)
	}
	return nil
}

// decodeErrorMessage attempts to decode the response body as a
// proto.Error and returns its message. It returns an empty string
// when the body is empty or cannot be decoded into a proto.Error
// with a non-empty message, letting callers fall back to a
// status-only error.
func decodeErrorMessage(body io.Reader) string {
	var e proto.Error
	if err := json.NewDecoder(body).Decode(&e); err != nil {
		return ""
	}
	return e.Message
}

// RunShellCommand runs a shell command in the workspace without triggering the agent.
// runID, when not empty, is echoed on the [proto.ShellProgress] events that
// carry its output while it runs. isFirstMessage marks the command that started
// the session, so the session is titled after it.
func (c *Client) RunShellCommand(ctx context.Context, id, sessionID, runID, command string, termWidth int, isFirstMessage bool) (proto.ShellCommandResponse, error) {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/agent/sessions/%s/shell", id, sessionID), nil, jsonBody(proto.ShellCommandRequest{
		RunID:          runID,
		Command:        command,
		TermWidth:      termWidth,
		IsFirstMessage: isFirstMessage,
	}), http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return proto.ShellCommandResponse{}, fmt.Errorf("failed to run shell command: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return proto.ShellCommandResponse{}, fmt.Errorf("failed to run shell command: %w", err)
	}
	var resp proto.ShellCommandResponse
	if err := json.NewDecoder(rsp.Body).Decode(&resp); err != nil {
		return proto.ShellCommandResponse{}, fmt.Errorf("failed to decode shell command response: %w", err)
	}
	return resp, nil
}

// GetAgentSessionInfo retrieves the agent session info for a workspace.
func (c *Client) GetAgentSessionInfo(ctx context.Context, id string, sessionID string) (*proto.AgentSession, error) {
	rsp, err := c.get(ctx, fmt.Sprintf("/workspaces/%s/agent/sessions/%s", id, sessionID), nil, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get session agent info: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return nil, fmt.Errorf("failed to get session agent info: %w", err)
	}
	var info proto.AgentSession
	if err := json.NewDecoder(rsp.Body).Decode(&info); err != nil {
		return nil, fmt.Errorf("failed to decode session agent info: %w", err)
	}
	return &info, nil
}

// AgentSummarizeSession requests a session summarization.
func (c *Client) AgentSummarizeSession(ctx context.Context, id string, sessionID string, instructions string) error {
	body := jsonBody(proto.SessionSummarizeRequest{Instructions: instructions})
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/agent/sessions/%s/summarize", id, sessionID), nil, body, nil)
	if err != nil {
		return fmt.Errorf("failed to summarize session: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return fmt.Errorf("failed to summarize session: %w", err)
	}
	return nil
}

// AgentSummarizePreviewSession writes a checkpoint for a session without
// adopting it.
func (c *Client) AgentSummarizePreviewSession(ctx context.Context, id, sessionID, instructions string) (proto.SummarizePreview, error) {
	body := jsonBody(proto.SessionSummarizeRequest{Instructions: instructions})
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/agent/sessions/%s/summarize/preview", id, sessionID), nil, body, http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return proto.SummarizePreview{}, fmt.Errorf("failed to preview checkpoint: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return proto.SummarizePreview{}, fmt.Errorf("failed to preview checkpoint: %w", err)
	}
	var preview proto.SummarizePreview
	if err := json.NewDecoder(rsp.Body).Decode(&preview); err != nil {
		return proto.SummarizePreview{}, fmt.Errorf("failed to decode checkpoint preview: %w", err)
	}
	return preview, nil
}

// AgentConfirmSummarizeSession adopts a previewed checkpoint.
func (c *Client) AgentConfirmSummarizeSession(ctx context.Context, id, sessionID string, preview proto.SummarizePreview) error {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/agent/sessions/%s/summarize/preview/accept", id, sessionID), nil, jsonBody(preview), http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return fmt.Errorf("failed to accept checkpoint: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return fmt.Errorf("failed to accept checkpoint: %w", err)
	}
	return nil
}

// AgentDiscardSummarizeSession throws away a previewed checkpoint.
func (c *Client) AgentDiscardSummarizeSession(ctx context.Context, id, sessionID, checkpointID string) error {
	rsp, err := c.delete(ctx, fmt.Sprintf("/workspaces/%s/agent/sessions/%s/summarize/preview/%s", id, sessionID, url.PathEscape(checkpointID)), nil, nil)
	if err != nil {
		return fmt.Errorf("failed to discard checkpoint: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return fmt.Errorf("failed to discard checkpoint: %w", err)
	}
	return nil
}

// AgentRestoreSummarizeSession undoes a session's most recent compaction.
func (c *Client) AgentRestoreSummarizeSession(ctx context.Context, id string, sessionID string) error {
	rsp, err := c.delete(ctx, fmt.Sprintf("/workspaces/%s/agent/sessions/%s/summarize", id, sessionID), nil, nil)
	if err != nil {
		return fmt.Errorf("failed to restore session: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return fmt.Errorf("failed to restore session: %w", err)
	}
	return nil
}

// InitiateAgentProcessing triggers agent initialization on the server.
func (c *Client) InitiateAgentProcessing(ctx context.Context, id string, interactive bool) error {
	body := jsonBody(proto.AgentInitRequest{Interactive: interactive})
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/agent/init", id), nil, body, http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return fmt.Errorf("failed to initiate session agent processing: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return fmt.Errorf("failed to initiate session agent processing: %w", err)
	}
	return nil
}

// InitiateAskingAgent is [Client.InitiateAgentProcessing] for a
// non-interactive client that can answer the agent's questions: a new
// agent also gets the question tool.
func (c *Client) InitiateAskingAgent(ctx context.Context, id string) error {
	body := jsonBody(proto.AgentInitRequest{AskQuestions: true})
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/agent/init", id), nil, body, http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return fmt.Errorf("failed to initialize the agent: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return fmt.Errorf("failed to initialize the agent: %w", err)
	}
	return nil
}

// SetSessionHost makes this client the host of a session's tools for ops,
// or for nothing when ops is empty.
func (c *Client) SetSessionHost(ctx context.Context, id, sessionID string, ops []string) error {
	rsp, err := c.put(ctx, fmt.Sprintf("/workspaces/%s/sessions/%s/host", id, sessionID), nil,
		jsonBody(proto.SessionHostRequest{ClientID: c.clientID, Ops: ops}), http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return fmt.Errorf("failed to set the session's host: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkRouteStatus(rsp); err != nil {
		return fmt.Errorf("failed to set the session's host: %w", err)
	}
	return nil
}

// PendingPrompts names the permission requests and question batches of the
// workspace still waiting for an answer.
func (c *Client) PendingPrompts(ctx context.Context, id string) (proto.PendingPrompts, error) {
	rsp, err := c.get(ctx, fmt.Sprintf("/workspaces/%s/prompts/pending", id), nil, nil)
	if err != nil {
		return proto.PendingPrompts{}, fmt.Errorf("failed to list pending prompts: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return proto.PendingPrompts{}, fmt.Errorf("failed to list pending prompts: %w", err)
	}
	var pending proto.PendingPrompts
	if err := json.NewDecoder(rsp.Body).Decode(&pending); err != nil {
		return proto.PendingPrompts{}, fmt.Errorf("failed to decode pending prompts: %w", err)
	}
	return pending, nil
}

// HostOutput passes on output of a host call made to this client that
// streams it.
func (c *Client) HostOutput(ctx context.Context, id, callID, chunk string) error {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/host-calls/%s/output", id, callID), url.Values{"client_id": {c.clientID}},
		jsonBody(proto.HostResult{Content: chunk}), http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return fmt.Errorf("failed to pass on a host call's output: %w", err)
	}
	defer rsp.Body.Close()
	return checkStatus(rsp)
}

// RespondHost answers a host call made to this client.
func (c *Client) RespondHost(ctx context.Context, id, callID string, res proto.HostResult) error {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/host-calls/%s", id, callID), url.Values{"client_id": {c.clientID}},
		jsonBody(res), http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return fmt.Errorf("failed to answer a host call: %w", err)
	}
	defer rsp.Body.Close()
	return checkStatus(rsp)
}

// ListMessages retrieves all messages for a session as proto types.
func (c *Client) ListMessages(ctx context.Context, id string, sessionID string) ([]proto.Message, error) {
	rsp, err := c.get(ctx, fmt.Sprintf("/workspaces/%s/sessions/%s/messages", id, sessionID), nil, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get messages: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return nil, fmt.Errorf("failed to get messages: %w", err)
	}
	var msgs []proto.Message
	if err := json.NewDecoder(rsp.Body).Decode(&msgs); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("failed to decode messages: %w", err)
	}
	return msgs, nil
}

// GetSession retrieves a specific session as a proto type.
func (c *Client) GetSession(ctx context.Context, id string, sessionID string) (*proto.Session, error) {
	rsp, err := c.get(ctx, fmt.Sprintf("/workspaces/%s/sessions/%s", id, sessionID), nil, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get session: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return nil, fmt.Errorf("failed to get session: %w", err)
	}
	var sess proto.Session
	if err := json.NewDecoder(rsp.Body).Decode(&sess); err != nil {
		return nil, fmt.Errorf("failed to decode session: %w", err)
	}
	return &sess, nil
}

// ListSessionHistoryFiles retrieves history files for a session as proto types.
func (c *Client) ListSessionHistoryFiles(ctx context.Context, id string, sessionID string) ([]proto.File, error) {
	rsp, err := c.get(ctx, fmt.Sprintf("/workspaces/%s/sessions/%s/history", id, sessionID), nil, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get session history files: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return nil, fmt.Errorf("failed to get session history files: %w", err)
	}
	var files []proto.File
	if err := json.NewDecoder(rsp.Body).Decode(&files); err != nil {
		return nil, fmt.Errorf("failed to decode session history files: %w", err)
	}
	return files, nil
}

// CreateSession creates a new session in a workspace as a proto type.
func (c *Client) CreateSession(ctx context.Context, id string, title string) (*proto.Session, error) {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/sessions", id), nil, jsonBody(proto.Session{Title: title}), http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return nil, fmt.Errorf("failed to create session: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return nil, fmt.Errorf("failed to create session: %w", err)
	}
	var sess proto.Session
	if err := json.NewDecoder(rsp.Body).Decode(&sess); err != nil {
		return nil, fmt.Errorf("failed to decode session: %w", err)
	}
	return &sess, nil
}

// ListSessions lists all sessions in a workspace as proto types.
func (c *Client) ListSessions(ctx context.Context, id string) ([]proto.Session, error) {
	rsp, err := c.get(ctx, fmt.Sprintf("/workspaces/%s/sessions", id), nil, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get sessions: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return nil, fmt.Errorf("failed to get sessions: %w", err)
	}
	var sessions []proto.Session
	if err := json.NewDecoder(rsp.Body).Decode(&sessions); err != nil {
		return nil, fmt.Errorf("failed to decode sessions: %w", err)
	}
	return sessions, nil
}

// GrantPermission grants a permission on a workspace. The returned
// bool reports whether this call resolved the pending request (true)
// or found it already resolved by a previous caller (false). A false
// value is not an error — it just means another subscriber resolved
// the same request first.
func (c *Client) GrantPermission(ctx context.Context, id string, req proto.PermissionGrant) (bool, error) {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/permissions/grant", id), nil, jsonBody(req), http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return false, fmt.Errorf("failed to grant permission: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return false, fmt.Errorf("failed to grant permission: %w", err)
	}
	var resp proto.PermissionGrantResponse
	if err := json.NewDecoder(rsp.Body).Decode(&resp); err != nil {
		return false, fmt.Errorf("failed to decode grant permission response: %w", err)
	}
	return resp.Resolved, nil
}

// AutoApproveSession asks the server to grant every permission request
// the session raises without prompting. An error matching [ErrNotFound]
// means the server does not know the workspace or predates the endpoint.
func (c *Client) AutoApproveSession(ctx context.Context, id string, sessionID string) error {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/sessions/%s/auto-approve", id, sessionID), nil, nil, nil)
	if err != nil {
		return fmt.Errorf("failed to auto-approve session: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return fmt.Errorf("failed to auto-approve session: %w", err)
	}
	return nil
}

// AnswerQuestionBatch submits answers for a batch question on a
// workspace. Returns true if this call resolved the pending
// request, false if already resolved by another caller.
func (c *Client) AnswerQuestionBatch(ctx context.Context, id string, req proto.QuestionAnswer) (bool, error) {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/questions/answer", id), nil, jsonBody(req), http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return false, fmt.Errorf("failed to answer question batch: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return false, fmt.Errorf("failed to answer question batch: %w", err)
	}
	var resp proto.QuestionAnswerResponse
	if err := json.NewDecoder(rsp.Body).Decode(&resp); err != nil {
		return false, fmt.Errorf("failed to decode answer question batch response: %w", err)
	}
	return resp.Resolved, nil
}

// CancelQuestionBatch cancels the pending question batch with the
// given ID on a workspace. Returns true if a question was cancelled,
// false if none was pending.
func (c *Client) CancelQuestionBatch(ctx context.Context, id, batchID string) (bool, error) {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/questions/cancel", id), nil, jsonBody(proto.QuestionCancel{BatchRequestID: batchID}), http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return false, fmt.Errorf("failed to cancel question batch: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return false, fmt.Errorf("failed to cancel question batch: %w", err)
	}
	var resp proto.QuestionAnswerResponse
	if err := json.NewDecoder(rsp.Body).Decode(&resp); err != nil {
		return false, fmt.Errorf("failed to decode cancel question batch response: %w", err)
	}
	return resp.Resolved, nil
}

// AnswerPinentry submits a secret for the pending integrated pinentry
// prompt on a workspace. Returns true if this call resolved the
// pending prompt, false if already resolved by another caller.
func (c *Client) AnswerPinentry(ctx context.Context, id string, req proto.PinentryAnswer) (bool, error) {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/pinentry/answer", id), nil, jsonBody(req), http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return false, fmt.Errorf("failed to answer pinentry prompt: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return false, fmt.Errorf("failed to answer pinentry prompt: %w", err)
	}
	var resp proto.PinentryResponse
	if err := json.NewDecoder(rsp.Body).Decode(&resp); err != nil {
		return false, fmt.Errorf("failed to decode answer pinentry prompt response: %w", err)
	}
	return resp.Resolved, nil
}

// CancelPinentry dismisses the pending integrated pinentry prompt on
// a workspace. Returns true if a prompt was cancelled, false if none
// was pending.
func (c *Client) CancelPinentry(ctx context.Context, id string, req proto.PinentryCancel) (bool, error) {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/pinentry/cancel", id), nil, jsonBody(req), http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return false, fmt.Errorf("failed to cancel pinentry prompt: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return false, fmt.Errorf("failed to cancel pinentry prompt: %w", err)
	}
	var resp proto.PinentryResponse
	if err := json.NewDecoder(rsp.Body).Decode(&resp); err != nil {
		return false, fmt.Errorf("failed to decode cancel pinentry prompt response: %w", err)
	}
	return resp.Resolved, nil
}

// AnswerSSH submits a secret for the pending integrated SSH prompt on a
// workspace. Returns true if this call resolved the pending prompt,
// false if already resolved by another caller.
func (c *Client) AnswerSSH(ctx context.Context, id string, req proto.SSHAnswer) (bool, error) {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/ssh/answer", id), nil, jsonBody(req), http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return false, fmt.Errorf("failed to answer ssh prompt: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return false, fmt.Errorf("failed to answer ssh prompt: %w", err)
	}
	var resp proto.SSHResponse
	if err := json.NewDecoder(rsp.Body).Decode(&resp); err != nil {
		return false, fmt.Errorf("failed to decode answer ssh prompt response: %w", err)
	}
	return resp.Resolved, nil
}

// CancelSSH dismisses the pending integrated SSH prompt on a workspace.
// Returns true if a prompt was cancelled, false if none was pending.
func (c *Client) CancelSSH(ctx context.Context, id string, req proto.SSHCancel) (bool, error) {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/ssh/cancel", id), nil, jsonBody(req), http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return false, fmt.Errorf("failed to cancel ssh prompt: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return false, fmt.Errorf("failed to cancel ssh prompt: %w", err)
	}
	var resp proto.SSHResponse
	if err := json.NewDecoder(rsp.Body).Decode(&resp); err != nil {
		return false, fmt.Errorf("failed to decode cancel ssh prompt response: %w", err)
	}
	return resp.Resolved, nil
}

// RespondTerminal answers a terminal call the server forwarded to this
// client with the result of running it here. Returns true if the call was
// still waiting for the answer.
func (c *Client) RespondTerminal(ctx context.Context, id string, req proto.TerminalResult) (bool, error) {
	q := url.Values{"client_id": []string{c.clientID}}
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/terminal/result", id), q, jsonBody(req), http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return false, fmt.Errorf("failed to answer terminal call: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return false, fmt.Errorf("failed to answer terminal call: %w", err)
	}
	var resp proto.TerminalResponse
	if err := json.NewDecoder(rsp.Body).Decode(&resp); err != nil {
		return false, fmt.Errorf("failed to decode terminal call response: %w", err)
	}
	return resp.Resolved, nil
}

// RecordShellCommand stores a shell command the user ran on this machine
// as a message in the session.
func (c *Client) RecordShellCommand(ctx context.Context, id, sessionID string, req proto.ShellCommandRecord) error {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/agent/sessions/%s/shell/record", id, sessionID), nil, jsonBody(req), http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return fmt.Errorf("failed to record shell command: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return fmt.Errorf("failed to record shell command: %w", err)
	}
	return nil
}

// SetPermissionMode sets the permission mode for a workspace.
func (c *Client) SetPermissionMode(ctx context.Context, id string, mode proto.WorkspacePermissionMode) error {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/permissions/mode", id), nil, jsonBody(proto.PermissionSetModeRequest{Mode: mode}), http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return fmt.Errorf("failed to set permission mode: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return fmt.Errorf("failed to set permission mode: %w", err)
	}
	return nil
}

// SetHostTheme sets the theme a host application supplies for every
// client of the workspace, or clears it when theme is nil, and returns the
// resulting state. It fails with an error carrying the server's message
// when a color or the base theme is invalid.
func (c *Client) SetHostTheme(ctx context.Context, id string, theme *proto.HostTheme) (*proto.HostThemeState, error) {
	q := url.Values{"client_id": []string{c.clientID}}
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/theme", id), q, jsonBody(proto.HostThemeRequest{Theme: theme}), http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return nil, fmt.Errorf("failed to set host theme: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return nil, fmt.Errorf("failed to set host theme: %w", err)
	}
	var st proto.HostThemeState
	if err := json.NewDecoder(rsp.Body).Decode(&st); err != nil {
		return nil, fmt.Errorf("failed to decode host theme: %w", err)
	}
	return &st, nil
}

// GetHostTheme retrieves the host theme of a workspace. The returned
// state's Theme is nil when none is set.
func (c *Client) GetHostTheme(ctx context.Context, id string) (*proto.HostThemeState, error) {
	rsp, err := c.get(ctx, fmt.Sprintf("/workspaces/%s/theme", id), nil, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get host theme: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return nil, fmt.Errorf("failed to get host theme: %w", err)
	}
	var st proto.HostThemeState
	if err := json.NewDecoder(rsp.Body).Decode(&st); err != nil {
		return nil, fmt.Errorf("failed to decode host theme: %w", err)
	}
	return &st, nil
}

// SetLSPHost registers this client's application as an LSP host of the
// workspace: one that shares its language servers with Crush. A nil host
// clears the registration. It returns the client's registration, and fails
// with an error carrying the server's message when the host is invalid or
// the client holds no claim on the workspace.
func (c *Client) SetLSPHost(ctx context.Context, id string, host *proto.LSPHost) (*proto.LSPHostState, error) {
	q := url.Values{"client_id": []string{c.clientID}}
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/lsp-host", id), q, jsonBody(proto.LSPHostRequest{LSPHost: host}), http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return nil, fmt.Errorf("failed to set LSP host: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return nil, fmt.Errorf("failed to set LSP host: %w", err)
	}
	var st proto.LSPHostState
	if err := json.NewDecoder(rsp.Body).Decode(&st); err != nil {
		return nil, fmt.Errorf("failed to decode LSP host: %w", err)
	}
	return &st, nil
}

// GetLSPHost retrieves the LSP host of a workspace. The returned state's
// LSPHost is nil when there is none.
func (c *Client) GetLSPHost(ctx context.Context, id string) (*proto.LSPHostState, error) {
	rsp, err := c.get(ctx, fmt.Sprintf("/workspaces/%s/lsp-host", id), nil, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get LSP host: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return nil, fmt.Errorf("failed to get LSP host: %w", err)
	}
	var st proto.LSPHostState
	if err := json.NewDecoder(rsp.Body).Decode(&st); err != nil {
		return nil, fmt.Errorf("failed to decode LSP host: %w", err)
	}
	return &st, nil
}

// GetHostContext retrieves what the host application has in view for a
// workspace.
func (c *Client) GetHostContext(ctx context.Context, id string) (proto.HostContext, error) {
	var hc proto.HostContext
	rsp, err := c.get(ctx, fmt.Sprintf("/workspaces/%s/host-context", id), nil, nil)
	if err != nil {
		return hc, fmt.Errorf("failed to get host context: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return hc, fmt.Errorf("failed to get host context: %w", err)
	}
	if err := json.NewDecoder(rsp.Body).Decode(&hc); err != nil {
		return hc, fmt.Errorf("failed to decode host context: %w", err)
	}
	return hc, nil
}

// GetConfig retrieves the workspace-specific configuration.
func (c *Client) GetConfig(ctx context.Context, id string) (*config.Config, error) {
	rsp, err := c.get(ctx, fmt.Sprintf("/workspaces/%s/config", id), nil, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get config: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return nil, fmt.Errorf("failed to get config: %w", err)
	}
	var cfg config.Config
	if err := json.NewDecoder(rsp.Body).Decode(&cfg); err != nil {
		return nil, fmt.Errorf("failed to decode config: %w", err)
	}
	return &cfg, nil
}

// GetProviders lists the providers the server knows for the workspace.
func (c *Client) GetProviders(ctx context.Context, id string) ([]catwalk.Provider, error) {
	rsp, err := c.get(ctx, fmt.Sprintf("/workspaces/%s/providers", id), nil, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get providers: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return nil, fmt.Errorf("failed to get providers: %w", err)
	}
	var providers []catwalk.Provider
	if err := json.NewDecoder(rsp.Body).Decode(&providers); err != nil {
		return nil, fmt.Errorf("failed to decode providers: %w", err)
	}
	return providers, nil
}

func jsonBody(v any) *bytes.Buffer {
	b := new(bytes.Buffer)
	m, _ := json.Marshal(v)
	b.Write(m)
	return b
}

// RenameSession sets the title of a session in a workspace.
func (c *Client) RenameSession(ctx context.Context, id, sessionID, title string) (*proto.Session, error) {
	return c.putSession(ctx, id, sessionID, proto.SessionRename{Title: title})
}

// SaveSession overwrites a whole session, as servers before protocol v1 expect.
func (c *Client) SaveSession(ctx context.Context, id string, sess proto.Session) (*proto.Session, error) {
	return c.putSession(ctx, id, sess.ID, sess)
}

func (c *Client) putSession(ctx context.Context, id, sessionID string, body any) (*proto.Session, error) {
	rsp, err := c.put(ctx, fmt.Sprintf("/workspaces/%s/sessions/%s", id, sessionID), nil, jsonBody(body), http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return nil, fmt.Errorf("failed to rename session: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return nil, fmt.Errorf("failed to rename session: %w", err)
	}
	var saved proto.Session
	if err := json.NewDecoder(rsp.Body).Decode(&saved); err != nil {
		return nil, fmt.Errorf("failed to decode session: %w", err)
	}
	return &saved, nil
}

// DeleteSession deletes a session from a workspace.
func (c *Client) DeleteSession(ctx context.Context, id string, sessionID string) error {
	rsp, err := c.delete(ctx, fmt.Sprintf("/workspaces/%s/sessions/%s", id, sessionID), nil, nil)
	if err != nil {
		return fmt.Errorf("failed to delete session: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return fmt.Errorf("failed to delete session: %w", err)
	}
	return nil
}

// ListUserMessages retrieves user-role messages for a session as proto types.
func (c *Client) ListUserMessages(ctx context.Context, id string, sessionID string) ([]proto.Message, error) {
	rsp, err := c.get(ctx, fmt.Sprintf("/workspaces/%s/sessions/%s/messages/user", id, sessionID), nil, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get user messages: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return nil, fmt.Errorf("failed to get user messages: %w", err)
	}
	var msgs []proto.Message
	if err := json.NewDecoder(rsp.Body).Decode(&msgs); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("failed to decode user messages: %w", err)
	}
	return msgs, nil
}

// ListAllUserMessages retrieves all user-role messages across sessions as proto types.
func (c *Client) ListAllUserMessages(ctx context.Context, id string) ([]proto.Message, error) {
	rsp, err := c.get(ctx, fmt.Sprintf("/workspaces/%s/messages/user", id), nil, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get all user messages: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return nil, fmt.Errorf("failed to get all user messages: %w", err)
	}
	var msgs []proto.Message
	if err := json.NewDecoder(rsp.Body).Decode(&msgs); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("failed to decode all user messages: %w", err)
	}
	return msgs, nil
}

// CancelAgentSession cancels an ongoing agent operation for a session.
func (c *Client) CancelAgentSession(ctx context.Context, id string, sessionID string) error {
	return c.cancelAgentSession(ctx, id, sessionID, nil)
}

// CancelOwnRuns is [Client.CancelAgentSession] for only what this client
// started in the session.
func (c *Client) CancelOwnRuns(ctx context.Context, id string, sessionID string) error {
	return c.cancelAgentSession(ctx, id, sessionID, url.Values{"client_id": {c.clientID}})
}

func (c *Client) cancelAgentSession(ctx context.Context, id, sessionID string, query url.Values) error {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/agent/sessions/%s/cancel", id, sessionID), query, nil, nil)
	if err != nil {
		return fmt.Errorf("failed to cancel agent session: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return fmt.Errorf("failed to cancel agent session: %w", err)
	}
	return nil
}

// GetAgentSessionQueuedPromptsList retrieves the list of queued prompt
// strings for a session.
func (c *Client) GetAgentSessionQueuedPromptsList(ctx context.Context, id string, sessionID string) ([]string, error) {
	rsp, err := c.get(ctx, fmt.Sprintf("/workspaces/%s/agent/sessions/%s/prompts/list", id, sessionID), nil, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get queued prompts list: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return nil, fmt.Errorf("failed to get queued prompts list: %w", err)
	}
	var prompts []string
	if err := json.NewDecoder(rsp.Body).Decode(&prompts); err != nil {
		return nil, fmt.Errorf("failed to decode queued prompts list: %w", err)
	}
	return prompts, nil
}

// GetDefaultSmallModel retrieves the default small model for a provider.
func (c *Client) GetDefaultSmallModel(ctx context.Context, id string, providerID string) (*config.SelectedModel, error) {
	rsp, err := c.get(ctx, fmt.Sprintf("/workspaces/%s/agent/default-small-model", id), url.Values{"provider_id": []string{providerID}}, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get default small model: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return nil, fmt.Errorf("failed to get default small model: %w", err)
	}
	var model config.SelectedModel
	if err := json.NewDecoder(rsp.Body).Decode(&model); err != nil {
		return nil, fmt.Errorf("failed to decode default small model: %w", err)
	}
	return &model, nil
}

// FileTrackerRecordRead records a file read for a session.
func (c *Client) FileTrackerRecordRead(ctx context.Context, id string, sessionID, path string) error {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/filetracker/read", id), nil, jsonBody(struct {
		SessionID string `json:"session_id"`
		Path      string `json:"path"`
	}{SessionID: sessionID, Path: path}), http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return fmt.Errorf("failed to record file read: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return fmt.Errorf("failed to record file read: %w", err)
	}
	return nil
}

// FileTrackerLastReadTime returns the last read time for a file in a
// session.
func (c *Client) FileTrackerLastReadTime(ctx context.Context, id string, sessionID, path string) (time.Time, error) {
	rsp, err := c.get(ctx, fmt.Sprintf("/workspaces/%s/filetracker/lastread", id), url.Values{
		"session_id": []string{sessionID},
		"path":       []string{path},
	}, nil)
	if err != nil {
		return time.Time{}, fmt.Errorf("failed to get last read time: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return time.Time{}, fmt.Errorf("failed to get last read time: %w", err)
	}
	var t time.Time
	if err := json.NewDecoder(rsp.Body).Decode(&t); err != nil {
		return time.Time{}, fmt.Errorf("failed to decode last read time: %w", err)
	}
	return t, nil
}

// FileTrackerListReadFiles returns the list of read files for a session.
func (c *Client) FileTrackerListReadFiles(ctx context.Context, id string, sessionID string) ([]string, error) {
	rsp, err := c.get(ctx, fmt.Sprintf("/workspaces/%s/sessions/%s/filetracker/files", id, sessionID), nil, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get read files: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return nil, fmt.Errorf("failed to get read files: %w", err)
	}
	var files []string
	if err := json.NewDecoder(rsp.Body).Decode(&files); err != nil {
		return nil, fmt.Errorf("failed to decode read files: %w", err)
	}
	return files, nil
}

// LSPStart starts an LSP server for a path.
func (c *Client) LSPStart(ctx context.Context, id string, path string) error {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/lsps/start", id), nil, jsonBody(struct {
		Path string `json:"path"`
	}{Path: path}), http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return fmt.Errorf("failed to start LSP: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return fmt.Errorf("failed to start LSP: %w", err)
	}
	return nil
}

// LSPStopAll stops all LSP servers for a workspace.
func (c *Client) LSPStopAll(ctx context.Context, id string) error {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/lsps/stop", id), nil, nil, nil)
	if err != nil {
		return fmt.Errorf("failed to stop LSPs: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return fmt.Errorf("failed to stop LSPs: %w", err)
	}
	return nil
}
