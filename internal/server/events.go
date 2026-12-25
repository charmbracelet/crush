package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"

	"github.com/charmbracelet/crush/internal/agent/notify"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/app"
	"github.com/charmbracelet/crush/internal/backend"
	"github.com/charmbracelet/crush/internal/history"
	"github.com/charmbracelet/crush/internal/lsp"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/pinentry"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/question"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/skills"
	"github.com/charmbracelet/crush/internal/sshaskpass"
	"github.com/charmbracelet/crush/internal/terminal"
)

func deniedPrompt(denied *notify.DeniedPrompt) *proto.DeniedPrompt {
	if denied == nil {
		return nil
	}
	return &proto.DeniedPrompt{ClientID: denied.ClientID, Prompt: denied.Prompt}
}

// wrapEvent converts a raw tea.Msg (a pubsub.Event[T] from the app
// event fan-in) into a pubsub.Payload envelope with the correct
// PayloadType discriminator and a proto-typed inner payload that has
// proper JSON tags. Returns nil if the event type is unrecognized.
func wrapEvent(ev any) *pubsub.Payload {
	switch e := ev.(type) {
	case pubsub.Event[lsp.Event]:
		return envelope(pubsub.PayloadTypeLSPEvent, pubsub.Event[proto.LSPEvent]{
			Type: e.Type,
			Payload: proto.LSPEvent{
				Type:  proto.LSPEventType(e.Payload.Type),
				Name:  e.Payload.Name,
				State: e.Payload.State,
				Error: e.Payload.Error,
			},
		})
	case pubsub.Event[mcp.Event]:
		pt := mcpEventTypeToProto(e.Payload.Type)
		if pt == "" {
			// Unsupported MCP event type. Drop it instead of fabricating
			// a state_changed event.
			slog.Debug("Dropping unsupported MCP event type for SSE", "type", e.Payload.Type)
			return nil
		}
		return envelope(pubsub.PayloadTypeMCPEvent, pubsub.Event[proto.MCPEvent]{
			Type: e.Type,
			Payload: proto.MCPEvent{
				Type:           pt,
				Name:           e.Payload.Name,
				State:          proto.MCPState(e.Payload.State),
				Error:          e.Payload.Error,
				ToolCount:      e.Payload.Counts.Tools,
				PromptCount:    e.Payload.Counts.Prompts,
				ResourceCount:  e.Payload.Counts.Resources,
				ChannelMessage: e.Payload.ChannelMessage,
			},
		})
	case pubsub.Event[permission.PermissionRequest]:
		return envelope(pubsub.PayloadTypePermissionRequest, pubsub.Event[proto.PermissionRequest]{
			Type: e.Type,
			Payload: proto.PermissionRequest{
				ID:          e.Payload.ID,
				SessionID:   e.Payload.SessionID,
				ToolCallID:  e.Payload.ToolCallID,
				ToolName:    e.Payload.ToolName,
				Description: e.Payload.Description,
				Action:      e.Payload.Action,
				Path:        e.Payload.Path,
				Params:      e.Payload.Params,
				Danger:      e.Payload.Danger,
			},
		})
	case pubsub.Event[permission.PermissionNotification]:
		return envelope(pubsub.PayloadTypePermissionNotification, pubsub.Event[proto.PermissionNotification]{
			Type: e.Type,
			Payload: proto.PermissionNotification{
				RequestID:   e.Payload.RequestID,
				SessionID:   e.Payload.SessionID,
				ToolCallID:  e.Payload.ToolCallID,
				Granted:     e.Payload.Granted,
				Denied:      e.Payload.Denied,
				Cancelled:   e.Payload.Cancelled,
				Reason:      e.Payload.Reason,
				Classifying: e.Payload.Classifying,
			},
		})
	case pubsub.Event[permission.ModeChangedEvent]:
		return envelope(pubsub.PayloadTypePermissionModeChanged, pubsub.Event[proto.PermissionModeEvent]{
			Type: e.Type,
			Payload: proto.PermissionModeEvent{
				Mode: proto.PermissionModeToProto(e.Payload.Mode),
			},
		})
	case pubsub.Event[question.Request]:
		slog.Info("Wrapping question batch event for SSE", "id", e.Payload.ID, "questions", len(e.Payload.Questions))
		return envelope(pubsub.PayloadTypeQuestionRequest, pubsub.Event[proto.QuestionRequest]{
			Type: e.Type,
			Payload: proto.QuestionRequest{
				ID:                 e.Payload.ID,
				SessionID:          e.Payload.SessionID,
				ToolCallID:         e.Payload.ToolCallID,
				Questions:          questionsToProto(e.Payload.Questions),
				ConfirmTitle:       e.Payload.ConfirmTitle,
				ConfirmDescription: e.Payload.ConfirmDescription,
			},
		})
	case pubsub.Event[question.Notification]:
		return envelope(pubsub.PayloadTypeQuestionNotification, pubsub.Event[proto.QuestionNotification]{
			Type: e.Type,
			Payload: proto.QuestionNotification{
				BatchID:   e.Payload.BatchID,
				SessionID: e.Payload.SessionID,
			},
		})
	case pubsub.Event[pinentry.PromptRequest]:
		return envelope(pubsub.PayloadTypePinentryPromptRequest, pubsub.Event[proto.PinentryPromptRequest]{
			Type: e.Type,
			Payload: proto.PinentryPromptRequest{
				ID:     e.Payload.ID,
				Prompt: e.Payload.Prompt,
				Key: proto.PinentryKey{
					CardNumber:  e.Payload.Key.CardNumber,
					KeyID:       e.Payload.Key.KeyID,
					Fingerprint: e.Payload.Key.Fingerprint,
					Holder:      e.Payload.Key.Holder,
				},
				Kind:       string(e.Payload.Kind),
				RetryCount: e.Payload.RetryCount,
				Error:      e.Payload.Error,
			},
		})
	case pubsub.Event[pinentry.Notification]:
		return envelope(pubsub.PayloadTypePinentryNotification, pubsub.Event[proto.PinentryNotification]{
			Type: e.Type,
			Payload: proto.PinentryNotification{
				RequestID: e.Payload.RequestID,
			},
		})
	case pubsub.Event[sshaskpass.PromptRequest]:
		return envelope(pubsub.PayloadTypeSSHPromptRequest, pubsub.Event[proto.SSHPromptRequest]{
			Type: e.Type,
			Payload: proto.SSHPromptRequest{
				ID:      e.Payload.ID,
				Prompt:  e.Payload.Prompt,
				KeyInfo: e.Payload.KeyInfo,
				Kind:    string(e.Payload.Kind),
				Title:   e.Payload.Title,
				Message: e.Payload.Message,
			},
		})
	case pubsub.Event[sshaskpass.Notification]:
		return envelope(pubsub.PayloadTypeSSHNotification, pubsub.Event[proto.SSHNotification]{
			Type: e.Type,
			Payload: proto.SSHNotification{
				RequestID: e.Payload.RequestID,
			},
		})
	case pubsub.Event[proto.HostCall]:
		return envelope(pubsub.PayloadTypeHostCall, e)
	case pubsub.Event[terminal.Call]:
		return envelope(pubsub.PayloadTypeTerminalCall, pubsub.Event[proto.TerminalCall]{
			Type: e.Type,
			Payload: proto.TerminalCall{
				ID:         e.Payload.ID,
				ClientID:   e.Payload.ClientID,
				SessionID:  e.Payload.SessionID,
				ToolCallID: e.Payload.ToolCallID,
				Op:         e.Payload.Op,
				Params:     e.Payload.Params,
			},
		})
	case pubsub.Event[terminal.Request]:
		// Display requests carry an in-process session and only reach a
		// TUI in this process; remote clients show the terminals they
		// run themselves.
		return nil
	case pubsub.Event[message.Message]:
		return envelope(pubsub.PayloadTypeMessage, pubsub.Event[proto.Message]{
			Type:    e.Type,
			Payload: messageToProto(e.Payload),
		})
	case pubsub.Event[session.Session]:
		return envelope(pubsub.PayloadTypeSession, pubsub.Event[proto.Session]{
			Type:    e.Type,
			Payload: sessionToProto(e.Payload),
		})
	case pubsub.Event[history.File]:
		return envelope(pubsub.PayloadTypeFile, pubsub.Event[proto.File]{
			Type:    e.Type,
			Payload: fileToProto(e.Payload),
		})
	case pubsub.Event[notify.Notification]:
		payload := proto.AgentEvent{
			SessionID:    e.Payload.SessionID,
			SessionTitle: e.Payload.SessionTitle,
			RunID:        e.Payload.RunID,
			Type:         proto.AgentEventType(e.Payload.Type),
			ProviderID:   e.Payload.ProviderID,
			AWSSOCommand: e.Payload.AWSSOCommand,
			AWSSOURL:     e.Payload.AWSSOURL,
			Progress:     e.Payload.Progress,
			Done:         e.Payload.Done,
		}
		// Carry any human-readable message across the wire; the client
		// maps Error back into Notification.Message.
		if e.Payload.Message != "" {
			payload.Error = errors.New(e.Payload.Message)
		}
		if e.Payload.Type == notify.TypeAgentError {
			payload.Type = proto.AgentEventTypeError
		}
		return envelope(pubsub.PayloadTypeAgentEvent, pubsub.Event[proto.AgentEvent]{
			Type:    e.Type,
			Payload: payload,
		})
	case pubsub.Event[notify.RunComplete]:
		return envelope(pubsub.PayloadTypeRunComplete, pubsub.Event[proto.RunComplete]{
			Type: e.Type,
			Payload: proto.RunComplete{
				SessionID: e.Payload.SessionID,
				RunID:     e.Payload.RunID,
				MessageID: e.Payload.MessageID,
				Text:      e.Payload.Text,
				Error:     e.Payload.Error,
				Cancelled: e.Payload.Cancelled,
				Denied:    deniedPrompt(e.Payload.Denied),
			},
		})
	case pubsub.Event[lua.Notify]:
		return envelope(pubsub.PayloadTypePluginNotice, pubsub.Event[proto.PluginNotice]{
			Type: e.Type,
			Payload: proto.PluginNotice{
				Plugin:     e.Payload.Plugin,
				Text:       e.Payload.Text,
				Level:      string(e.Payload.Level),
				DurationMs: e.Payload.TTL.Milliseconds(),
				Desktop:    e.Payload.Desktop,
			},
		})
	case pubsub.Event[proto.ConfigChanged]:
		return envelope(pubsub.PayloadTypeConfigChanged, e)
	case pubsub.Event[proto.HostThemeState]:
		return envelope(pubsub.PayloadTypeHostTheme, e)
	case pubsub.Event[proto.ClientSession]:
		return envelope(pubsub.PayloadTypeClientSession, e)
	case pubsub.Event[proto.LSPHostState]:
		return envelope(pubsub.PayloadTypeLSPHost, e)
	case pubsub.Event[proto.Terminal]:
		return envelope(pubsub.PayloadTypeTerminal, e)
	case app.UpdateAvailableMsg:
		return envelope(pubsub.PayloadTypeUpdateAvailable, pubsub.Event[proto.UpdateAvailable]{
			Type: pubsub.UpdatedEvent,
			Payload: proto.UpdateAvailable{
				CurrentVersion: e.CurrentVersion,
				LatestVersion:  e.LatestVersion,
				IsDevelopment:  e.IsDevelopment,
			},
		})
	case app.CatalogsRefreshedMsg:
		// TODO: remote clients keep their catalogs until the next config change.
		return nil
	case pubsub.Event[skills.Event]:
		return envelope(pubsub.PayloadTypeSkillsEvent, pubsub.Event[proto.SkillsEvent]{
			Type:    e.Type,
			Payload: skillsEventToProto(e.Payload),
		})
	case pubsub.Event[pinentry.Event]:
		// Terminal handover for GPG passphrase prompts is a local concern
		// of the host running the watcher; the pinentry dialog would not
		// draw on a remote client's terminal. A security key that waits for
		// a touch reaches clients as a prompt of kind touch instead.
		return nil
	case pubsub.Event[tools.ToolProgress]:
		return envelope(pubsub.PayloadTypeToolProgress, pubsub.Event[proto.ToolProgress]{
			Type:    e.Type,
			Payload: proto.ToolProgress(e.Payload),
		})
	case pubsub.Event[proto.ShellProgress]:
		return envelope(pubsub.PayloadTypeShellProgress, e)
	case pubsub.Event[notify.QueueChanged]:
		return envelope(pubsub.PayloadTypePromptQueueChanged, pubsub.Event[proto.PromptQueue]{
			Type:    e.Type,
			Payload: proto.PromptQueue(e.Payload),
		})
	default:
		slog.Warn("Unrecognized event type for SSE wrapping", "type", fmt.Sprintf("%T", ev))
		return nil
	}
}

// sessionScopedEventID extracts the session ID from events that belong to a
// single session (interactive prompts, live command output, and the prompt
// queue). The second return value reports whether the event is session-scoped
// at all. An event whose session ID is empty is treated as unscoped: it cannot
// match any client's current session, so scoping it would drop it for everyone.
func sessionScopedEventID(ev any) (string, bool) {
	var id string
	switch e := ev.(type) {
	case pubsub.Event[permission.PermissionRequest]:
		id = e.Payload.SessionID
	case pubsub.Event[permission.PermissionNotification]:
		id = e.Payload.SessionID
	case pubsub.Event[question.Request]:
		id = e.Payload.SessionID
	case pubsub.Event[question.Notification]:
		id = e.Payload.SessionID
	case pubsub.Event[tools.ToolProgress]:
		id = e.Payload.SessionID
	case pubsub.Event[proto.ShellProgress]:
		id = e.Payload.SessionID
	case pubsub.Event[notify.QueueChanged]:
		id = e.Payload.SessionID
	default:
		return "", false
	}
	return id, id != ""
}

// deliverToClient reports whether a workspace event should be written
// to the given client's SSE stream. Session-scoped prompt events are
// only delivered to clients currently viewing the session that raised
// them: a permission dialog or question form is only actionable there,
// and broadcasting it to every client in the workspace lets sessions
// steal each other's prompts. Prompts raised by subagent sessions
// (agent tool, agentic fetch) resolve to the top-level session so the
// viewer of the parent session can answer them. Clients on the landing
// screen (an explicitly cleared session) receive no prompts, while
// clients that never reported a session at all (e.g. API clients
// predating session reporting) fail open so their prompts are not
// stranded. Terminal calls go only to the client named to run them.
// All other events are delivered unfiltered.
func (c *controllerV1) deliverToClient(ctx context.Context, workspaceID, targetClient string, ev any) bool {
	if clientID, ok := eventClientID(ev); ok && clientID != targetClient {
		return false
	}
	sessionID, _ := sessionScopedEventID(ev)
	return c.deliverScoped(ctx, workspaceID, targetClient, sessionID)
}

// eventClientID returns the one client an event is addressed to. A
// terminal call runs on exactly one machine: the client it names. So does
// a call to the client hosting a session's tools.
func eventClientID(ev any) (string, bool) {
	switch e := ev.(type) {
	case pubsub.Event[terminal.Call]:
		return e.Payload.ClientID, true
	case pubsub.Event[proto.HostCall]:
		return e.Payload.ClientID, true
	}
	return "", false
}

// eventCallID returns the ID of the call a client is asked to run by an
// event, or "" for any other event, such as one that cancels a call.
func eventCallID(ev any) string {
	switch e := ev.(type) {
	case pubsub.Event[terminal.Call]:
		if e.Payload.Op != terminal.OpCancel {
			return e.Payload.ID
		}
	case pubsub.Event[proto.HostCall]:
		if e.Payload.Op != proto.HostCallCancel {
			return e.Payload.ID
		}
	}
	return ""
}

// deliverScoped is [controllerV1.deliverToClient] for an event already
// reduced to the session it is scoped to, or "" for an unscoped event.
func (c *controllerV1) deliverScoped(ctx context.Context, workspaceID, clientID, sessionID string) bool {
	if sessionID == "" {
		return true
	}
	current, reported := c.backend.ClientCurrentSession(workspaceID, clientID)
	if !reported {
		// The client never reported a current session, so there is
		// nothing to scope against. Fail open rather than stranding a
		// prompt nobody can answer.
		return true
	}
	if current == "" {
		return false
	}
	if sessionID == current {
		return true
	}
	root, err := c.backend.RootSessionID(ctx, workspaceID, sessionID)
	if err != nil {
		// Fail open: an unresolvable session is delivered as before
		// rather than stranding a prompt nobody can answer.
		slog.Debug("Failed to resolve root session for event routing",
			"session_id", sessionID, "error", err)
		return true
	}
	return root == current
}

// envelope marshals the inner event and wraps it in a pubsub.Payload.
func envelope(payloadType pubsub.PayloadType, inner any) *pubsub.Payload {
	raw, err := json.Marshal(inner)
	if err != nil {
		slog.Error("Failed to marshal event payload", "error", err)
		return nil
	}
	return &pubsub.Payload{
		Type:    payloadType,
		Payload: raw,
	}
}

func mcpEventTypeToProto(t mcp.EventType) proto.MCPEventType {
	switch t {
	case mcp.EventStateChanged:
		return proto.MCPEventStateChanged
	case mcp.EventToolsListChanged:
		return proto.MCPEventToolsListChanged
	case mcp.EventPromptsListChanged:
		return proto.MCPEventPromptsListChanged
	case mcp.EventResourcesListChanged:
		return proto.MCPEventResourcesListChanged
	case mcp.EventChannelMessage:
		return proto.MCPEventChannelMessage
	default:
		// Unsupported type. Return empty so callers can drop it rather
		// than coercing to state_changed.
		return ""
	}
}

func sessionToProto(s session.Session) proto.Session {
	return proto.Session{
		ID:               s.ID,
		ParentSessionID:  s.ParentSessionID,
		Title:            s.Title,
		SummaryMessageID: s.SummaryMessageID,
		MessageCount:     s.MessageCount,
		PromptTokens:     s.PromptTokens,
		CompletionTokens: s.CompletionTokens,
		EstimatedUsage:   s.EstimatedUsage,
		Cost:             s.Cost,
		Todos:            todosToProto(s.Todos),
		Channel:          s.Channel,
		CreatedAt:        s.CreatedAt,
		UpdatedAt:        s.UpdatedAt,
	}
}

// isSessionBusy reports whether the given workspace has an in-flight
// agent run for sessionID. It tolerates a nil workspace (treating it as
// "not busy") so REST handlers can pass GetWorkspace's result through
// unconditionally — the workspace lookup error is already surfaced by
// the prior ListSessions/GetSession call when relevant.
func isSessionBusy(ws *backend.Workspace, sessionID string) bool {
	if ws == nil {
		return false
	}
	coord := ws.Coordinator()
	return coord != nil && coord.IsSessionBusy(sessionID)
}

// attachedClients returns the number of clients currently viewing
// sessionID in ws. Hold-only clients (streams == 0) do not contribute.
// A nil workspace is treated as zero so handlers can pass GetWorkspace's
// result through without an extra guard.
func attachedClients(ws *backend.Workspace, sessionID string) int {
	if ws == nil {
		return 0
	}
	return ws.AttachedClientsForSession(sessionID)
}

func todosToProto(todos []session.Todo) []proto.Todo {
	if len(todos) == 0 {
		return nil
	}
	out := make([]proto.Todo, len(todos))
	for i, t := range todos {
		out[i] = proto.Todo{
			Content:    t.Content,
			Status:     string(t.Status),
			ActiveForm: t.ActiveForm,
		}
	}
	return out
}

func fileToProto(f history.File) proto.File {
	return proto.File{
		ID:        f.ID,
		SessionID: f.SessionID,
		Path:      f.Path,
		Content:   f.Content,
		Version:   f.Version,
		CreatedAt: f.CreatedAt,
		UpdatedAt: f.UpdatedAt,
	}
}

func messageToProto(m message.Message) proto.Message {
	msg := proto.Message{
		ID:                      m.ID,
		SessionID:               m.SessionID,
		Role:                    proto.MessageRole(m.Role),
		Model:                   m.Model,
		ModelName:               m.ModelName,
		Provider:                m.Provider,
		PrismModelID:            m.PrismModelID,
		PrismModelName:          m.PrismModelName,
		PrismModelEffortID:      m.PrismModelEffortID,
		PrismModelEffortName:    m.PrismModelEffortName,
		PrismHypercreditSavings: m.PrismHypercreditSavings,
		PrismDollarSavings:      m.PrismDollarSavings,
		RouterName:              m.RouterName,
		RouteName:               m.RouteName,
		CreatedAt:               m.CreatedAt,
		UpdatedAt:               m.UpdatedAt,
		IsSummaryMessage:        m.IsSummaryMessage,
	}

	for _, p := range m.Parts {
		switch v := p.(type) {
		case message.TextContent:
			msg.Parts = append(msg.Parts, proto.TextContent{Text: v.Text, Hidden: v.Hidden})
		case message.ReasoningContent:
			msg.Parts = append(msg.Parts, proto.ReasoningContent{
				Thinking:   v.Thinking,
				Signature:  v.Signature,
				StartedAt:  v.StartedAt,
				FinishedAt: v.FinishedAt,
			})
		case message.ToolCall:
			msg.Parts = append(msg.Parts, proto.ToolCall{
				ID:          v.ID,
				Name:        v.Name,
				Input:       v.Input,
				Finished:    v.Finished,
				StartedAtMs: v.StartedAtMs,
			})
		case message.ToolResult:
			msg.Parts = append(msg.Parts, proto.ToolResult{
				ToolCallID:   v.ToolCallID,
				Name:         v.Name,
				Content:      v.Content,
				Data:         v.Data,
				MIMEType:     v.MIMEType,
				Metadata:     v.Metadata,
				IsError:      v.IsError,
				Outcome:      string(v.Outcome),
				FinishedAtMs: v.FinishedAtMs,
			})
		case message.Finish:
			msg.Parts = append(msg.Parts, proto.Finish{
				Reason:  proto.FinishReason(v.Reason),
				Time:    v.Time,
				Message: v.Message,
				Details: v.Details,
			})
		case message.ImageURLContent:
			msg.Parts = append(msg.Parts, proto.ImageURLContent{URL: v.URL, Detail: v.Detail})
		case message.BinaryContent:
			msg.Parts = append(msg.Parts, proto.BinaryContent{Path: v.Path, MIMEType: v.MIMEType, Data: v.Data})
		case message.ShellCommand:
			msg.Parts = append(msg.Parts, proto.ShellCommand{
				Command:  v.Command,
				Output:   v.Output,
				ExitCode: v.ExitCode,
			})
		case message.SubAgentReport:
			msg.Parts = append(msg.Parts, proto.SubAgentReport{
				Label:  v.Label,
				Output: v.Output,
				Failed: v.Failed,
				Model:  v.Model,
				Job:    v.Job,
			})
		case message.Card:
			msg.Parts = append(msg.Parts, proto.Card{Kind: v.Kind, Data: v.Data})
		}
	}

	return msg
}

// skillsEventToProto converts a skills.Event into its wire form. Errors
// are flattened to strings because error does not round-trip over JSON.
func skillsEventToProto(e skills.Event) proto.SkillsEvent {
	if len(e.States) == 0 {
		return proto.SkillsEvent{}
	}
	out := proto.SkillsEvent{States: make([]proto.SkillState, len(e.States))}
	for i, s := range e.States {
		entry := proto.SkillState{
			Name:  s.Name,
			Path:  s.Path,
			State: proto.SkillDiscoveryState(s.State),
		}
		if s.Err != nil {
			entry.Error = s.Err.Error()
		}
		out.States[i] = entry
	}
	return out
}

func messagesToProto(msgs []message.Message) []proto.Message {
	out := make([]proto.Message, len(msgs))
	for i, m := range msgs {
		out[i] = messageToProto(m)
	}
	return out
}

func questionsToProto(qs []question.Question) []proto.QuestionItem {
	if len(qs) == 0 {
		return nil
	}
	out := make([]proto.QuestionItem, len(qs))
	for i, q := range qs {
		choices := make([]proto.QuestionChoice, len(q.Choices))
		for j, c := range q.Choices {
			choices[j] = proto.QuestionChoice{
				ID:          c.ID,
				Label:       c.Label,
				Description: c.Description,
			}
		}
		out[i] = proto.QuestionItem{
			ID:          q.ID,
			Type:        string(q.Type),
			Label:       q.Label,
			Question:    q.Text,
			Description: q.Description,
			Choices:     choices,
		}
	}
	return out
}
