package acp

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"reflect"
	"slices"
	"strings"

	acp "github.com/coder/acp-go-sdk"

	"github.com/charmbracelet/crush/internal/agent/notify"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/question"
	sess "github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/skills"
)

// toolCall is what the client has been told about one tool call.
type toolCall struct {
	name string
	// input is the input the client last saw, and finished whether it was
	// complete then.
	input    string
	finished bool
	status   acp.ToolCallStatus
	// terminal is the client's terminal the call ran a command in.
	terminal string
}

// runResult ends a prompt turn: the run's completion and the finish of
// its last assistant message.
type runResult struct {
	complete notify.RunComplete
	finish   *message.Finish
}

// watch follows the workspace's events, translating them for the sessions
// open on it, until the connection ends.
func (a *agent) watch(w *workspace) error {
	ctx, cancel := context.WithCancel(a.ctx)
	events, overflow, err := w.p.Events(ctx)
	if err != nil {
		cancel()
		return err
	}
	a.goSafe("events", func() {
		defer func() { cancel() }()
		for {
			select {
			case <-a.ctx.Done():
				return
			case <-overflow:
				// Events were dropped, so the prompts running here can no
				// longer be reported in full: fail them rather than leave a
				// silent gap, and start over on a new subscription.
				slog.Warn("ACP client lost events; failing the prompts of the workspace", "workspace", w.p.ID())
				cancel()
				w.mu.Lock()
				close(w.overflow)
				w.overflow = make(chan struct{})
				w.mu.Unlock()
				ctx, cancel = context.WithCancel(a.ctx)
				if events, overflow, err = w.p.Events(ctx); err != nil {
					slog.Error("Failed to resubscribe to workspace events", "workspace", w.p.ID(), "error", err)
					return
				}
			case ev, ok := <-events:
				if !ok {
					return
				}
				a.handle(w, ev)
			}
		}
	})
	return nil
}

// handle translates one workspace event. Anything that waits on the client
// runs on its own goroutine, so the events behind it keep flowing.
func (a *agent) handle(w *workspace, payload any) {
	switch e := payload.(type) {
	case pubsub.Event[message.Message]:
		if e.Type == pubsub.DeletedEvent {
			// A compaction that is cancelled drops its summary.
			if s := a.lookup(e.Payload.SessionID); s != nil {
				s.mu.Lock()
				s.compactionGoneLocked(e.Payload.ID)
				s.mu.Unlock()
			}
			return
		}
		if s := a.lookup(e.Payload.SessionID); s != nil {
			s.mu.Lock()
			s.messageLocked(e.Payload, false)
			s.mu.Unlock()
		} else if s := a.subagentOwner(w, e.Payload.SessionID); s != nil {
			s.mu.Lock()
			s.subagentMessageLocked(e.Payload)
			s.mu.Unlock()
		}
	case pubsub.Event[sess.Session]:
		if s := a.lookup(e.Payload.ID); s != nil && e.Type != pubsub.DeletedEvent {
			s.changed(e.Payload)
		}
	case pubsub.Event[notify.RunComplete]:
		a.completed(w, e.Payload)
	case pubsub.Event[permission.PermissionRequest]:
		req := e.Payload
		a.goSafe("permission", func() { a.askPermission(w, req) })
	case pubsub.Event[permission.PermissionNotification]:
		// One without an outcome only announces a request, and may arrive
		// after it.
		if n := e.Payload; n.Granted || n.Denied || n.Cancelled {
			a.resolved(cmp.Or(n.RequestID, n.ToolCallID))
		}
	case pubsub.Event[question.Request]:
		req := e.Payload
		a.goSafe("question", func() { a.askQuestion(w, req) })
	case pubsub.Event[question.Notification]:
		a.resolved(e.Payload.BatchID)
	case pubsub.Event[permission.ModeChangedEvent]:
		a.modeChanged(w, proto.PermissionModeToProto(e.Payload.Mode))
	case pubsub.Event[mcp.Event]:
		if e.Payload.Type == mcp.EventPromptsListChanged || e.Payload.Type == mcp.EventStateChanged {
			a.goSafe("commands", func() { a.commandsChanged(w) })
		}
		if e.Payload.Type == mcp.EventStateChanged && e.Payload.State == mcp.StateNeedsAuth {
			a.mcpSignIn(w, e.Payload.Name)
		}
	case pubsub.Event[proto.HostCall]:
		call := e.Payload
		if call.Op == proto.HostCallCancel {
			a.resolved(call.ID)
			return
		}
		// Tracked before the call runs, so a cancel right behind it finds it.
		ctx, cancel := context.WithCancel(a.ctx)
		if !a.track(call.ID, cancel) {
			cancel()
			return
		}
		a.goSafe("host call", func() {
			defer cancel()
			defer a.untrack(call.ID)
			a.hostCall(ctx, w, call)
		})
	case pubsub.Event[skills.Event]:
		a.goSafe("commands", func() { a.commandsChanged(w) })
	case pubsub.Event[notify.Notification]:
		a.notice(w, e.Payload)
	case pubsub.Event[lua.Notify]:
		a.pluginNotice(w, e.Payload)
	case pubsub.Event[proto.ConfigChanged]:
		for _, s := range a.sessionsOf(w) {
			a.goSafe("config options", func() { a.optionsChanged(a.ctx, s) })
		}
	}
}

// sessions lists the sessions open on w.
func (a *agent) sessionsOf(w *workspace) []*session {
	a.mu.Lock()
	defer a.mu.Unlock()
	var list []*session
	for _, s := range a.sessions {
		if s.w == w {
			list = append(list, s)
		}
	}
	return list
}

func (a *agent) modeChanged(w *workspace, mode proto.WorkspacePermissionMode) {
	for _, s := range a.sessionsOf(w) {
		s.mu.Lock()
		if s.mode != mode {
			s.mode = mode
			s.sendLocked(acp.SessionUpdate{CurrentModeUpdate: &acp.SessionCurrentModeUpdate{CurrentModeId: acp.SessionModeId(mode)}})
		}
		s.mu.Unlock()
	}
}

func (a *agent) commandsChanged(w *workspace) {
	for _, s := range a.sessionsOf(w) {
		a.sendCommands(s)
	}
}

// completed ends the prompt waiting on a run. The run's last message events
// may still be on their way, as the brokers do not keep order between each
// other, so the turn is first brought up to date from the stored messages.
func (a *agent) completed(w *workspace, rc notify.RunComplete) {
	var finish *message.Finish
	if s := a.lookup(rc.SessionID); s != nil && rc.MessageID != "" {
		msgs, err := w.p.ListMessages(a.ctx, s.id)
		if err != nil {
			slog.Warn("Failed to read the messages of a finished run", "session", s.id, "error", err)
		}
		s.mu.Lock()
		finish = s.catchUpLocked(msgs, rc.MessageID)
		s.mu.Unlock()
	}
	a.mu.Lock()
	done := a.runs[rc.RunID]
	a.mu.Unlock()
	if done != nil {
		select {
		case done <- runResult{complete: rc, finish: finish}:
		default:
		}
	}
}

// catchUpLocked sends what the client misses of the turn that ended with
// the assistant message lastID: the messages up to it, and the tool results
// right after it. Later messages belong to the next turn.
func (s *session) catchUpLocked(msgs []message.Message, lastID string) *message.Finish {
	i := slices.IndexFunc(msgs, func(m message.Message) bool { return m.ID == lastID })
	if i < 0 {
		return nil
	}
	for _, m := range msgs[:i+1] {
		s.messageLocked(m, false)
	}
	for _, m := range msgs[i+1:] {
		if m.Role != message.Tool {
			break
		}
		s.messageLocked(m, false)
	}
	return msgs[i].FinishPart()
}

// sendLocked sends an update about the session, or holds it until the
// client knows of the session. Updates go out with the connection's
// context: those that end a cancelled turn must still reach the client.
func (s *session) sendLocked(u acp.SessionUpdate) {
	if !s.known {
		s.held = append(s.held, u)
		return
	}
	err := s.a.conn.SessionUpdate(s.a.ctx, acp.SessionNotification{SessionId: acp.SessionId(s.id), Update: u})
	if err != nil {
		slog.Debug("Failed to send session update", "session", s.id, "error", err)
	}
}

// announce marks the session known to the client, sending the updates
// held until then.
func (s *session) announce() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.known {
		return
	}
	s.known = true
	for _, u := range s.held {
		s.sendLocked(u)
	}
	s.held = nil
}

// changed reports a change of the session's title, todos or usage.
func (s *session) changed(cs sess.Session) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if cs.Title != s.title {
		s.title = cs.Title
		s.sendLocked(acp.SessionUpdate{SessionInfoUpdate: &acp.SessionSessionInfoUpdate{
			Title:     acp.PatchSet(cs.Title),
			UpdatedAt: acp.PatchSet(timestamp(cs.UpdatedAt)),
		}})
	}
	if !slices.Equal(cs.Todos, s.plan) {
		s.plan = slices.Clone(cs.Todos)
		s.sendLocked(planUpdate(s.plan))
	}
	s.used = cs.PromptTokens + cs.CompletionTokens
	s.cost = cs.Cost
	s.usageLocked()
}

// usageLocked tells the client how much of its model's context window the
// session fills, and what it cost, when that changed. Sessions whose
// model's window is unknown have nothing to measure against.
func (s *session) usageLocked() {
	if s.window <= 0 {
		return
	}
	u := acp.UsageUpdate{Size: s.window, Used: s.used}
	if s.cost > 0 {
		u.Cost = &acp.Cost{Amount: s.cost, Currency: "USD"}
	}
	if reflect.DeepEqual(u, s.usage) {
		return
	}
	s.usage = u
	s.sendLocked(acp.SessionUpdate{UsageUpdate: &acp.SessionUsageUpdate{Size: u.Size, Used: u.Used, Cost: u.Cost}})
}

// planUpdate is the session's plan: its todos, always all of them.
func planUpdate(todos []sess.Todo) acp.SessionUpdate {
	entries := make([]acp.PlanEntry, 0, len(todos))
	for _, t := range todos {
		status := acp.PlanEntryStatusPending
		switch t.Status {
		case sess.TodoStatusInProgress:
			status = acp.PlanEntryStatusInProgress
		case sess.TodoStatusCompleted:
			status = acp.PlanEntryStatusCompleted
		}
		entries = append(entries, acp.PlanEntry{Content: t.Content, Priority: acp.PlanEntryPriorityMedium, Status: status})
	}
	return acp.UpdatePlan(entries...)
}

// messageLocked sends what the client has not seen of a message. Messages
// arrive as whole snapshots, so text is sent as the part past what was
// already sent. A replay also sends the user's messages, which a live turn
// leaves out because the client sent them itself.
func (s *session) messageLocked(m message.Message, replay bool) {
	if m.IsSummaryMessage {
		s.compactionLocked(m, replay)
		return
	}
	switch m.Role {
	case message.User:
		if replay {
			s.userMessageLocked(m)
		}
	case message.Assistant:
		if r := m.ReasoningContent().Thinking; len(r) > s.thoughts[m.ID] {
			s.sendLocked(acp.UpdateAgentThoughtText(r[s.thoughts[m.ID]:]))
			s.thoughts[m.ID] = len(r)
		}
		if t := m.Content().Text; len(t) > s.texts[m.ID] {
			s.sendLocked(acp.UpdateAgentMessageText(t[s.texts[m.ID]:]))
			s.texts[m.ID] = len(t)
		}
		for _, tc := range m.ToolCalls() {
			s.toolCallLocked(tc, replay)
		}
	case message.Tool:
		for _, r := range m.ToolResults() {
			s.toolResultLocked(r)
		}
	}
}

// recordLocked takes m as told to the client already, as for a session
// it resumes.
// subagentMessageLocked shows a subagent's tool calls in the session it
// works for, as calls of their own: the protocol has no thread for it.
func (s *session) subagentMessageLocked(m message.Message) {
	switch m.Role {
	case message.Assistant:
		for _, tc := range m.ToolCalls() {
			s.subagent[tc.ID] = true
			s.toolCallLocked(tc, false)
		}
	case message.Tool:
		for _, r := range m.ToolResults() {
			s.toolResultLocked(r)
		}
	}
}

func (s *session) recordLocked(m message.Message) {
	switch m.Role {
	case message.Assistant:
		s.thoughts[m.ID] = len(m.ReasoningContent().Thinking)
		s.texts[m.ID] = len(m.Content().Text)
		for _, tc := range m.ToolCalls() {
			s.calls[tc.ID] = &toolCall{name: tc.Name, input: tc.Input, finished: tc.Finished, status: acp.ToolCallStatusPending}
		}
	case message.Tool:
		for _, r := range m.ToolResults() {
			if call := s.calls[r.ToolCallID]; call != nil {
				call.status = acp.ToolCallStatusCompleted
				if r.IsError || r.Outcome != "" {
					call.status = acp.ToolCallStatusFailed
				}
			}
		}
	}
}

func (s *session) userMessageLocked(m message.Message) {
	if t := m.Content(); t.Text != "" && !t.Hidden {
		s.sendLocked(acp.UpdateUserMessageText(t.Text))
	}
	for _, b := range m.BinaryContent() {
		switch {
		case strings.HasPrefix(b.MIMEType, "image/"):
			s.sendLocked(acp.UpdateUserMessage(acp.ImageBlock(base64.StdEncoding.EncodeToString(b.Data), b.MIMEType)))
		case b.Path != "":
			s.sendLocked(acp.UpdateUserMessage(acp.ResourceLinkBlock(b.Path, fileURI(s.w.p.Path(), b.Path))))
		}
	}
}

// hiddenTools are reported some other way: the todos as the plan.
var hiddenTools = []string{tools.TodosToolName}

// toolCallLocked announces a tool call, then reports its input once
// complete and its start.
func (s *session) toolCallLocked(tc message.ToolCall, replay bool) {
	if slices.Contains(hiddenTools, tc.Name) {
		return
	}
	call := s.calls[tc.ID]
	if call == nil {
		call = &toolCall{name: tc.Name, input: tc.Input, finished: tc.Finished, status: acp.ToolCallStatusPending}
		s.calls[tc.ID] = call
		kind, title, locations := toolInfo(s.w.p.Path(), tc.Name, tc.Input)
		title = s.titleLocked(tc.ID, title)
		u := acp.StartToolCall(acp.ToolCallId(tc.ID), title,
			acp.WithStartKind(kind),
			acp.WithStartStatus(acp.ToolCallStatusPending),
			acp.WithStartLocations(locations),
		)
		if tc.Finished {
			u.ToolCall.RawInput = rawJSON(tc.Input)
		}
		s.sendLocked(u)
		if terminal, ok := s.terminals[tc.ID]; ok {
			delete(s.terminals, tc.ID)
			s.showTerminalLocked(tc.ID, call, terminal)
		}
	} else if tc.Finished && (!call.finished || call.input != tc.Input) {
		call.input, call.finished = tc.Input, true
		kind, title, locations := toolInfo(s.w.p.Path(), tc.Name, tc.Input)
		title = s.titleLocked(tc.ID, title)
		u := acp.UpdateToolCall(acp.ToolCallId(tc.ID),
			acp.WithUpdateTitle(title),
			acp.WithUpdateKind(kind),
			acp.WithUpdateLocations(locations),
		)
		if raw := rawJSON(tc.Input); raw != nil {
			u.ToolCallUpdate.RawInput = acp.PatchSet(raw)
		}
		s.sendLocked(u)
	}
	if !replay && tc.StartedAtMs > 0 && call.status == acp.ToolCallStatusPending {
		call.status = acp.ToolCallStatusInProgress
		s.sendLocked(acp.UpdateToolCall(acp.ToolCallId(tc.ID), acp.WithUpdateStatus(acp.ToolCallStatusInProgress)))
	}
}

// toolResultLocked reports how a tool call ended, with its output.
// titleLocked marks the title of a call a subagent made.
func (s *session) titleLocked(id, title string) string {
	if s.subagent[id] {
		return "Subagent: " + title
	}
	return title
}

func (s *session) toolResultLocked(r message.ToolResult) {
	if slices.Contains(hiddenTools, r.Name) {
		return
	}
	call := s.calls[r.ToolCallID]
	if call == nil {
		// The call itself was never seen, as when a run was interrupted
		// before it was stored in full.
		s.toolCallLocked(message.ToolCall{ID: r.ToolCallID, Name: r.Name, Finished: true}, true)
		call = s.calls[r.ToolCallID]
	}
	if call.status == acp.ToolCallStatusCompleted || call.status == acp.ToolCallStatusFailed {
		return
	}
	call.status = acp.ToolCallStatusCompleted
	if r.IsError || r.Outcome != "" {
		call.status = acp.ToolCallStatusFailed
	}
	u := acp.UpdateToolCall(acp.ToolCallId(r.ToolCallID),
		acp.WithUpdateStatus(call.status),
		acp.WithUpdateContent(s.toolContent(call, r)),
	)
	if raw, err := json.Marshal(r.Content); err == nil {
		u.ToolCallUpdate.RawOutput = acp.PatchSet(json.RawMessage(raw))
	}
	s.sendLocked(u)
}

// toolContent is what a finished tool call shows: the change a successful
// edit made, an image, or the tool's text output.
func (s *session) toolContent(call *toolCall, r message.ToolResult) []acp.ToolCallContent {
	if call.terminal != "" {
		// The client shows what the command printed in its terminal.
		return []acp.ToolCallContent{acp.ToolTerminalRef(call.terminal)}
	}
	if call.status == acp.ToolCallStatusCompleted {
		switch call.name {
		case tools.EditToolName, tools.MultiEditToolName, tools.WriteToolName:
			var meta struct {
				Diff       string `json:"diff"`
				OldContent string `json:"old_content"`
				NewContent string `json:"new_content"`
			}
			_, _, locations := toolInfo(s.w.p.Path(), call.name, call.input)
			if json.Unmarshal([]byte(r.Metadata), &meta) != nil || len(locations) == 0 {
				break
			}
			// A write keeps only the lines it changed, not the whole file.
			if changes := hunks(locations[0].Path, meta.Diff); len(changes) > 0 {
				return changes
			}
			if meta.OldContent+meta.NewContent != "" {
				if meta.OldContent == "" {
					return []acp.ToolCallContent{acp.ToolDiffContent(locations[0].Path, meta.NewContent)}
				}
				return []acp.ToolCallContent{acp.ToolDiffContent(locations[0].Path, meta.NewContent, meta.OldContent)}
			}
		}
	}
	var content []acp.ToolCallContent
	if r.Data != "" && strings.HasPrefix(r.MIMEType, "image/") {
		content = append(content, acp.ToolContent(acp.ImageBlock(r.Data, r.MIMEType)))
	}
	if r.Content != "" {
		content = append(content, acp.ToolContent(acp.TextBlock(r.Content)))
	}
	return content
}

// hunks splits a unified diff of the file at path into the changes it
// holds, each with the unchanged lines around it.
func hunks(path, unified string) []acp.ToolCallContent {
	var changes []acp.ToolCallContent
	var before, after strings.Builder
	open, created := false, false
	flush := func() {
		switch {
		case !open:
		case created:
			changes = append(changes, acp.ToolDiffContent(path, after.String()))
		default:
			changes = append(changes, acp.ToolDiffContent(path, after.String(), before.String()))
		}
		before.Reset()
		after.Reset()
	}
	for line := range strings.Lines(unified) {
		switch {
		case strings.HasPrefix(line, "@@"):
			flush()
			open, created = true, strings.HasPrefix(line, "@@ -0,0 ")
		case !open:
			// The file names come before the first change.
		case strings.HasPrefix(line, " "):
			before.WriteString(line[1:])
			after.WriteString(line[1:])
		case strings.HasPrefix(line, "-"):
			before.WriteString(line[1:])
		case strings.HasPrefix(line, "+"):
			after.WriteString(line[1:])
		}
	}
	flush()
	return changes
}

// rawJSON returns s as raw JSON, or nil when it is not valid JSON, as a
// tool call's input is while it streams.
func rawJSON(s string) json.RawMessage {
	if s == "" || !json.Valid([]byte(s)) {
		return nil
	}
	return json.RawMessage(s)
}
