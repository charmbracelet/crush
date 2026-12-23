// Package kernel exposes a small public embedding surface over Crush's
// internal backend for the BS Coding Agent control plane. It keeps the
// workspace lifecycle, prompt observers, ordered event sink, and agent
// operations in one process without requiring the TUI or the HTTP
// server.
package kernel

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"

	"github.com/charmbracelet/crush/internal/backend"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/question"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/version"
	"github.com/google/uuid"

	"github.com/charmbracelet/crush/internal/agent/notify"
)

// Options configures a Kernel instance.
type Options struct {
	// DataDir is Crush's global data directory. Empty uses the same
	// default as the Crush server command.
	DataDir string
	// Debug enables Crush debug logging.
	Debug bool
}

// Action is the control plane's permission decision.
type Action string

const (
	ActionAllow           Action = "allow"
	ActionAllowForSession Action = "allow_for_session"
	ActionDeny            Action = "deny"
)

// PermissionOutcome is how a permission prompt was resolved.
type PermissionOutcome string

const (
	OutcomeGranted   PermissionOutcome = "granted"
	OutcomeDenied    PermissionOutcome = "denied"
	OutcomeCancelled PermissionOutcome = "cancelled"
)

// PermissionRequest mirrors Crush's permission request in public form.
type PermissionRequest struct {
	ID          string          `json:"id"`
	SessionID   string          `json:"session_id"`
	ToolCallID  string          `json:"tool_call_id"`
	ToolName    string          `json:"tool_name"`
	Description string          `json:"description"`
	Action      string          `json:"action"`
	Params      json.RawMessage `json:"params,omitempty"`
	Path        string          `json:"path"`
	Danger      string          `json:"danger,omitempty"`
	GrantKey    string          `json:"grant_key,omitempty"`
}

// QuestionChoice is one option of a question.
type QuestionChoice struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

// QuestionItem is one question inside a question batch.
type QuestionItem struct {
	ID          string           `json:"id"`
	Type        string           `json:"type"`
	Label       string           `json:"label,omitempty"`
	Text        string           `json:"question"`
	Description string           `json:"description,omitempty"`
	Choices     []QuestionChoice `json:"choices,omitempty"`
}

// QuestionRequest is a pending question batch raised by the agent.
type QuestionRequest struct {
	ID                 string         `json:"id"`
	SessionID          string         `json:"session_id"`
	ToolCallID         string         `json:"tool_call_id"`
	Questions          []QuestionItem `json:"questions"`
	ConfirmTitle       string         `json:"confirm_title,omitempty"`
	ConfirmDescription string         `json:"confirm_description,omitempty"`
}

// Answer is the control plane's response to one question.
type Answer struct {
	QuestionID  string            `json:"question_id"`
	SelectedIDs []string          `json:"selected_ids,omitempty"`
	FillInText  string            `json:"fill_in_text,omitempty"`
	Yes         *bool             `json:"yes,omitempty"`
	Notes       map[string]string `json:"notes,omitempty"`
}

// PromptObserver receives permission and question lifecycle callbacks.
// Callbacks for a single prompt arrive in order: Shown before Resolved.
type PromptObserver interface {
	PermissionShown(workspaceID string, req PermissionRequest)
	PermissionResolved(workspaceID string, req PermissionRequest, outcome PermissionOutcome)
	QuestionShown(workspaceID string, req QuestionRequest)
	QuestionResolved(workspaceID string, batchID, sessionID string, answered bool)
}

// Message is the public form of a session message.
type Message struct {
	ID        string `json:"id"`
	Role      string `json:"role"`
	Content   string `json:"content"`
	CreatedAt int64  `json:"created_at"`
}

// SessionSummary is the public form of a session.
type SessionSummary struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	UpdatedAt int64  `json:"updated_at"`
}

// RunComplete is the terminal signal of one agent run.
type RunComplete struct {
	SessionID string `json:"session_id"`
	RunID     string `json:"run_id,omitempty"`
	MessageID string `json:"message_id,omitempty"`
	Text      string `json:"text,omitempty"`
	Error     string `json:"error,omitempty"`
	Cancelled bool   `json:"cancelled,omitempty"`
}

// AgentEvent is a non-terminal agent notification.
type AgentEvent struct {
	SessionID string `json:"session_id"`
	RunID     string `json:"run_id,omitempty"`
	Type      string `json:"type"`
	Message   string `json:"message,omitempty"`
}

// Event types emitted by SubscribeEvents.
const (
	EventMessage     = "message"
	EventSession     = "session"
	EventRunComplete = "run_complete"
	EventAgentEvent  = "agent_event"
)

// KernelEvent is one ordered event produced by a workspace.
type KernelEvent struct {
	ID          string          `json:"id"`
	WorkspaceID string          `json:"workspace_id"`
	SessionID   string          `json:"session_id,omitempty"`
	Type        string          `json:"type"`
	Payload     json.RawMessage `json:"payload"`
}

// Kernel is an in-process handle on Crush's backend.
type Kernel struct {
	backend  *backend.Backend
	cfg      *config.ConfigStore
	clientID string

	mu       sync.Mutex
	attached map[string]bool

	observerMu sync.RWMutex
	observer   PromptObserver

	subMu sync.RWMutex
	subs  map[string]map[chan KernelEvent]struct{}
}

// New loads Crush configuration and creates the backend used for all
// control-plane workspaces. Workspace auto-close and idle shutdown are
// disabled: the control plane owns workspace lifetime explicitly.
func New(ctx context.Context, opts Options) (*Kernel, error) {
	cfg, err := config.Load(ctx, config.GlobalWorkspaceDir(), opts.DataDir, opts.Debug)
	if err != nil {
		return nil, fmt.Errorf("load crush config: %w", err)
	}
	b := backend.New(ctx, cfg, "kernel://control-plane", func() {})
	b.DisableIdleShutdown()
	b.DisableWorkspaceAutoClose()

	k := &Kernel{
		backend:  b,
		cfg:      cfg,
		clientID: uuid.NewString(),
		attached: make(map[string]bool),
		subs:     make(map[string]map[chan KernelEvent]struct{}),
	}
	b.SetEventEncoder(encodeEvent)
	b.SetEventSink(k.handleEventSink)
	return k, nil
}

// SetPromptObserver installs the permission/question lifecycle observer.
// It may be set before or after workspaces are created.
func (k *Kernel) SetPromptObserver(observer PromptObserver) {
	k.observerMu.Lock()
	k.observer = observer
	k.observerMu.Unlock()
}

func (k *Kernel) promptObserver() PromptObserver {
	k.observerMu.RLock()
	defer k.observerMu.RUnlock()
	return k.observer
}

// EnsureWorkspace opens (or reuses) the Crush workspace for repoPath,
// initializes an asking headless agent, and starts its event pipeline.
func (k *Kernel) EnsureWorkspace(ctx context.Context, repoPath string) (workspaceID string, err error) {
	abs, err := filepath.Abs(repoPath)
	if err != nil {
		return "", fmt.Errorf("resolve repo path: %w", err)
	}
	ws, _, err := k.backend.CreateWorkspace(proto.Workspace{
		Path:           abs,
		ClientID:       k.clientID,
		PermissionMode: proto.WorkspacePermissionModeNormal,
		Version:        version.Version,
	})
	if err != nil {
		return "", err
	}
	if err := k.attachWorkspace(ws); err != nil {
		return "", err
	}
	if err := k.backend.InitAskingAgent(ctx, ws.ID); err != nil {
		return "", fmt.Errorf("init agent: %w", err)
	}
	if err := k.backend.StartEventPipeline(ws.ID); err != nil {
		return "", fmt.Errorf("start event pipeline: %w", err)
	}
	return ws.ID, nil
}

func (k *Kernel) attachWorkspace(ws *backend.Workspace) error {
	k.mu.Lock()
	if k.attached[ws.ID] {
		k.mu.Unlock()
		return nil
	}
	k.attached[ws.ID] = true
	k.mu.Unlock()

	if ws.App != nil {
		permission.AddPromptObserver(ws.Permissions, permissionObserver{k: k, workspaceID: ws.ID})
		question.SetObserver(ws.Questions, questionObserver{k: k, workspaceID: ws.ID})
	}
	return nil
}

// CreateSession creates a Crush session in the workspace.
func (k *Kernel) CreateSession(ctx context.Context, workspaceID, title string) (sessionID string, err error) {
	sess, err := k.backend.CreateSession(ctx, workspaceID, title)
	if err != nil {
		return "", err
	}
	return sess.ID, nil
}

// SubmitRun starts one agent turn tied to runID. It returns once the run
// is accepted; completion arrives on SubscribeEvents as run_complete.
func (k *Kernel) SubmitRun(ctx context.Context, workspaceID, sessionID, runID, prompt string) error {
	_ = ctx
	return k.backend.SendMessage(workspaceID, proto.AgentMessage{
		SessionID: sessionID,
		RunID:     runID,
		ClientID:  k.clientID,
		Prompt:    prompt,
	})
}

// CancelRun cancels the active run of the session.
func (k *Kernel) CancelRun(ctx context.Context, workspaceID, sessionID string) error {
	_ = ctx
	return k.backend.CancelSession(workspaceID, sessionID)
}

// AnswerPermission resolves a pending permission prompt.
func (k *Kernel) AnswerPermission(ctx context.Context, workspaceID string, req PermissionRequest, action Action) (bool, error) {
	_ = ctx
	protoAction := proto.PermissionDeny
	switch action {
	case ActionAllow:
		protoAction = proto.PermissionAllow
	case ActionAllowForSession:
		protoAction = proto.PermissionAllowForSession
	case ActionDeny:
		protoAction = proto.PermissionDeny
	default:
		return false, fmt.Errorf("invalid permission action %q", action)
	}
	var params any
	if len(req.Params) > 0 && string(req.Params) != "null" {
		_ = json.Unmarshal(req.Params, &params)
	}
	return k.backend.GrantPermission(workspaceID, proto.PermissionGrant{
		Action: protoAction,
		Permission: proto.PermissionRequest{
			ID:          req.ID,
			SessionID:   req.SessionID,
			ToolCallID:  req.ToolCallID,
			ToolName:    req.ToolName,
			Description: req.Description,
			Action:      req.Action,
			Params:      params,
			Path:        req.Path,
			Danger:      req.Danger,
		},
	})
}

// AnswerQuestion resolves a pending question batch.
func (k *Kernel) AnswerQuestion(ctx context.Context, workspaceID, batchID string, answers []Answer) (bool, error) {
	_ = ctx
	responses := make([]proto.QuestionResponse, len(answers))
	for i, a := range answers {
		responses[i] = proto.QuestionResponse{
			QuestionID:  a.QuestionID,
			SelectedIDs: a.SelectedIDs,
			FillInText:  a.FillInText,
			Yes:         a.Yes,
			Notes:       a.Notes,
		}
	}
	return k.backend.AnswerQuestion(workspaceID, proto.QuestionAnswer{
		BatchRequestID: batchID,
		Responses:      responses,
	})
}

// CancelQuestion cancels a pending question batch.
func (k *Kernel) CancelQuestion(ctx context.Context, workspaceID, batchID string) (bool, error) {
	_ = ctx
	return k.backend.CancelQuestion(workspaceID, batchID)
}

// Messages returns the confirmed transcript of a session.
func (k *Kernel) Messages(ctx context.Context, workspaceID, sessionID string) ([]Message, error) {
	raw, err := k.backend.ListSessionMessages(ctx, workspaceID, sessionID)
	if err != nil {
		return nil, err
	}
	out := make([]Message, 0, len(raw))
	for _, m := range raw {
		out = append(out, messageFromInternal(m))
	}
	return out, nil
}

// SubscribeEvents subscribes to a workspace's ordered events. The
// returned channel closes when ctx is done.
func (k *Kernel) SubscribeEvents(ctx context.Context, workspaceID string) (<-chan KernelEvent, error) {
	if err := k.backend.StartEventPipeline(workspaceID); err != nil {
		return nil, err
	}
	ch := make(chan KernelEvent, 1024)
	k.subMu.Lock()
	if k.subs[workspaceID] == nil {
		k.subs[workspaceID] = make(map[chan KernelEvent]struct{})
	}
	k.subs[workspaceID][ch] = struct{}{}
	k.subMu.Unlock()
	go func() {
		<-ctx.Done()
		k.subMu.Lock()
		if subs := k.subs[workspaceID]; subs != nil {
			delete(subs, ch)
			if len(subs) == 0 {
				delete(k.subs, workspaceID)
			}
		}
		close(ch)
		k.subMu.Unlock()
	}()
	return ch, nil
}

// Shutdown stops all workspaces and releases Crush resources.
func (k *Kernel) Shutdown(ctx context.Context) error {
	return k.backend.ShutdownWorkspaces(ctx)
}

func (k *Kernel) handleEventSink(workspaceID string, ev backend.SequencedEvent) {
	var ke KernelEvent
	if err := json.Unmarshal(ev.Data, &ke); err != nil {
		slog.Warn("kernel: decode sequenced event", "error", err)
		return
	}
	ke.ID = ev.ID
	ke.WorkspaceID = workspaceID
	k.dispatch(ke)
}

func (k *Kernel) dispatch(ke KernelEvent) {
	k.subMu.RLock()
	subs := k.subs[ke.WorkspaceID]
	for ch := range subs {
		select {
		case ch <- ke:
		default:
			slog.Warn("kernel: event subscriber fell behind; dropping event",
				"workspace_id", ke.WorkspaceID, "type", ke.Type)
		}
	}
	k.subMu.RUnlock()
}

type permissionObserver struct {
	k           *Kernel
	workspaceID string
}

func (p permissionObserver) PromptShown(_ context.Context, req permission.PermissionRequest) {
	if obs := p.k.promptObserver(); obs != nil {
		obs.PermissionShown(p.workspaceID, permissionFromInternal(req))
	}
}

func (p permissionObserver) PromptResolved(_ context.Context, req permission.PermissionRequest, outcome permission.Outcome) {
	if obs := p.k.promptObserver(); obs != nil {
		obs.PermissionResolved(p.workspaceID, permissionFromInternal(req), PermissionOutcome(outcome))
	}
}

type questionObserver struct {
	k           *Kernel
	workspaceID string
}

func (q questionObserver) QuestionShown(_ context.Context, req question.Request) {
	if obs := q.k.promptObserver(); obs != nil {
		obs.QuestionShown(q.workspaceID, questionFromInternal(req))
	}
}

func (q questionObserver) QuestionResolved(_ context.Context, req question.Request, answered bool) {
	if obs := q.k.promptObserver(); obs != nil {
		obs.QuestionResolved(q.workspaceID, req.ID, req.SessionID, answered)
	}
}

func permissionFromInternal(req permission.PermissionRequest) PermissionRequest {
	params, _ := json.Marshal(req.Params)
	if len(params) == 0 {
		params = []byte("null")
	}
	return PermissionRequest{
		ID:          req.ID,
		SessionID:   req.SessionID,
		ToolCallID:  req.ToolCallID,
		ToolName:    req.ToolName,
		Description: req.Description,
		Action:      req.Action,
		Params:      params,
		Path:        req.Path,
		Danger:      req.Danger,
		GrantKey:    req.GrantKey,
	}
}

func questionFromInternal(req question.Request) QuestionRequest {
	out := QuestionRequest{
		ID:                 req.ID,
		SessionID:          req.SessionID,
		ToolCallID:         req.ToolCallID,
		ConfirmTitle:       req.ConfirmTitle,
		ConfirmDescription: req.ConfirmDescription,
	}
	for _, q := range req.Questions {
		item := QuestionItem{
			ID:          q.ID,
			Type:        string(q.Type),
			Label:       q.Label,
			Text:        q.Text,
			Description: q.Description,
		}
		for _, c := range q.Choices {
			item.Choices = append(item.Choices, QuestionChoice{
				ID:          c.ID,
				Label:       c.Label,
				Description: c.Description,
			})
		}
		out.Questions = append(out.Questions, item)
	}
	return out
}

func messageFromInternal(m message.Message) Message {
	var b strings.Builder
	for _, part := range m.Parts {
		switch p := part.(type) {
		case message.TextContent:
			b.WriteString(p.Text)
		case message.ToolCall:
			if b.Len() > 0 {
				b.WriteByte('\n')
			}
			b.WriteString("[tool call] " + p.Name + " " + p.Input)
		case message.ToolResult:
			if b.Len() > 0 {
				b.WriteByte('\n')
			}
			b.WriteString(p.Content)
		}
	}
	return Message{
		ID:        m.ID,
		Role:      string(m.Role),
		Content:   b.String(),
		CreatedAt: m.CreatedAt,
	}
}

func encodeEvent(ev any) (backend.EncodedEvent, bool) {
	var ke KernelEvent
	switch e := ev.(type) {
	case pubsub.Event[message.Message]:
		payload, err := json.Marshal(messageFromInternal(e.Payload))
		if err != nil {
			return backend.EncodedEvent{}, false
		}
		ke = KernelEvent{
			Type:      EventMessage,
			SessionID: e.Payload.SessionID,
			Payload:   payload,
		}
	case pubsub.Event[session.Session]:
		payload, err := json.Marshal(SessionSummary{
			ID:        e.Payload.ID,
			Title:     e.Payload.Title,
			UpdatedAt: e.Payload.UpdatedAt,
		})
		if err != nil {
			return backend.EncodedEvent{}, false
		}
		ke = KernelEvent{
			Type:      EventSession,
			SessionID: e.Payload.ID,
			Payload:   payload,
		}
	case pubsub.Event[notify.RunComplete]:
		payload, err := json.Marshal(RunComplete{
			SessionID: e.Payload.SessionID,
			RunID:     e.Payload.RunID,
			MessageID: e.Payload.MessageID,
			Text:      e.Payload.Text,
			Error:     e.Payload.Error,
			Cancelled: e.Payload.Cancelled,
		})
		if err != nil {
			return backend.EncodedEvent{}, false
		}
		ke = KernelEvent{
			Type:      EventRunComplete,
			SessionID: e.Payload.SessionID,
			Payload:   payload,
		}
	case pubsub.Event[notify.Notification]:
		payload, err := json.Marshal(AgentEvent{
			SessionID: e.Payload.SessionID,
			RunID:     e.Payload.RunID,
			Type:      string(e.Payload.Type),
			Message:   e.Payload.Message,
		})
		if err != nil {
			return backend.EncodedEvent{}, false
		}
		ke = KernelEvent{
			Type:      EventAgentEvent,
			SessionID: e.Payload.SessionID,
			Payload:   payload,
		}
	default:
		// Filter unrelated events such as update_available, host_theme,
		// lsp_event, permissions and questions (the latter two arrive
		// through PromptObserver instead).
		return backend.EncodedEvent{}, false
	}
	data, err := json.Marshal(ke)
	if err != nil {
		return backend.EncodedEvent{}, false
	}
	return backend.EncodedEvent{Data: data, SessionID: ke.SessionID}, true
}
