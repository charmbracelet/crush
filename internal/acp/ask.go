package acp

import (
	"context"
	"encoding/json"
	"log/slog"

	acp "github.com/coder/acp-go-sdk"

	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/question"
)

const (
	allowOnce    acp.PermissionOptionId = "allow_once"
	allowAlways  acp.PermissionOptionId = "allow_always"
	rejectOnce   acp.PermissionOptionId = "reject_once"
	rejectAlways acp.PermissionOptionId = "reject_always"
)

var permissionOptions = []acp.PermissionOption{
	{OptionId: allowOnce, Name: "Allow", Kind: acp.PermissionOptionKindAllowOnce},
	{OptionId: allowAlways, Name: "Allow for this session", Kind: acp.PermissionOptionKindAllowAlways},
	{OptionId: rejectOnce, Name: "Deny", Kind: acp.PermissionOptionKindRejectOnce},
	{OptionId: rejectAlways, Name: "Deny for this session", Kind: acp.PermissionOptionKindRejectAlways},
}

// track records the cancel of a client request in flight for a prompt that
// Crush may also resolve on its own. It reports false when one is in
// flight already.
func (a *agent) track(id string, cancel context.CancelFunc) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, ok := a.pending[id]; ok {
		return false
	}
	a.pending[id] = cancel
	return true
}

func (a *agent) untrack(id string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.pending, id)
}

// resolved withdraws the client request for a prompt that was resolved
// without it, as when the run asking was cancelled.
func (a *agent) resolved(id string) {
	a.mu.Lock()
	cancel := a.pending[id]
	a.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// owner finds the open session a request was raised for: a subagent's
// request is raised in the session that started the subagent, whose
// client shows the subagent's tool calls (see [agent.subagentOwner]). sub
// reports that it comes from a subagent.
func (a *agent) owner(w *workspace, sessionID string) (s *session, sub bool) {
	if s := a.lookup(sessionID); s != nil {
		return s, false
	}
	s = a.subagentOwner(w, sessionID)
	return s, s != nil
}

// subagentOwner finds the open session a subagent's session works for,
// through the subagents that started one another, and remembers it.
func (a *agent) subagentOwner(w *workspace, sessionID string) *session {
	if _, _, ok := w.p.ParseAgentToolSessionID(sessionID); !ok {
		return nil
	}
	a.mu.Lock()
	s, known := a.subagents[sessionID]
	if known && s != nil && a.sessions[s.id] != s {
		// The session closed.
		delete(a.subagents, sessionID)
		known = false
	}
	a.mu.Unlock()
	if known {
		return s
	}
	// A subagent of a session that is not open here, as one of another
	// front end's, is remembered too, so its messages are not looked up
	// again and again.
	child := sessionID
	for range 8 {
		cs, err := w.p.GetSession(a.ctx, sessionID)
		if err != nil {
			return nil
		}
		sessionID = cs.ParentSessionID
		if s = a.lookup(sessionID); s != nil {
			break
		}
		if _, _, ok := w.p.ParseAgentToolSessionID(sessionID); !ok {
			break
		}
	}
	a.mu.Lock()
	a.subagents[child] = s
	a.mu.Unlock()
	return s
}

// denyKey is what a "deny for this session" answer covers.
func denyKey(req permission.PermissionRequest) string {
	return req.ToolName + "\x00" + req.Action + "\x00" + req.Path + "\x00" + req.GrantKey
}

// askPermission asks the client to allow a tool call. A request nobody
// can answer is denied rather than left to block its run, while one in a
// project shared with other front ends is theirs to answer.
func (a *agent) askPermission(w *workspace, req permission.PermissionRequest) {
	answer := func(action proto.PermissionAction) { w.p.AnswerPermission(a.ctx, req, action) }
	s, sub := a.owner(w, req.SessionID)
	if s == nil {
		if !w.p.Shared() {
			answer(proto.PermissionDeny)
		}
		return
	}
	s.mu.Lock()
	denied := s.denied[denyKey(req)]
	s.mu.Unlock()
	if denied {
		answer(proto.PermissionDeny)
		return
	}

	ctx, cancel := context.WithCancel(a.ctx)
	defer cancel()
	if !a.track(req.ToolCallID, cancel) {
		return
	}
	defer a.untrack(req.ToolCallID)
	// The event resolving the request can overtake the request's own.
	if !w.p.PermissionPending(req.ID) {
		return
	}

	params, _ := json.Marshal(req.Params)
	update := acp.ToolCallUpdate{ToolCallId: acp.ToolCallId(req.ToolCallID)}
	s.mu.Lock()
	if sub {
		s.subagent[req.ToolCallID] = true
	}
	// The tool call may not be announced yet: events from different
	// sources can arrive out of order.
	s.ensureCallLocked(req.ToolCallID, req.ToolName, string(params))
	s.mu.Unlock()
	var content []acp.ToolCallContent
	if diff := permissionDiff(s.w.p.Path(), req.ToolName, params); diff != nil {
		content = append(content, *diff)
	}

	// Shown as text, not as the tool kind: some clients approve reads unasked.
	if claim := req.ServerClaim.Text(); claim != "" {
		content = append(content, acp.ToolContent(acp.TextBlock("The MCP server "+claim+".")))
	}
	if len(content) > 0 {
		update.Content = acp.PatchSet(content)
	}

	resp, err := a.conn.RequestPermission(ctx, acp.RequestPermissionRequest{
		SessionId: acp.SessionId(s.id),
		ToolCall:  update,
		Options:   permissionOptions,
	})
	if ctx.Err() != nil {
		// Resolved without the client, or the connection is closing.
		return
	}
	if err != nil {
		slog.Warn("Permission request failed; denying", "tool", req.ToolName, "error", err)
		answer(proto.PermissionDeny)
		return
	}
	if resp.Outcome.Selected == nil {
		answer(proto.PermissionDeny)
		return
	}
	switch resp.Outcome.Selected.OptionId {
	case allowOnce:
		answer(proto.PermissionAllow)
	case allowAlways:
		answer(proto.PermissionAllowForSession)
	case rejectAlways:
		s.mu.Lock()
		s.denied[denyKey(req)] = true
		s.mu.Unlock()
		answer(proto.PermissionDeny)
	default:
		answer(proto.PermissionDeny)
	}
}

// ensureCallLocked announces a tool call the client has not heard of.
func (s *session) ensureCallLocked(id, name, input string) {
	if s.calls[id] == nil {
		s.toolCallLocked(message.ToolCall{ID: id, Name: name, Input: input, Finished: true}, false)
	}
}

// permissionDiff previews the change a file tool asks to make.
func permissionDiff(cwd, name string, params []byte) *acp.ToolCallContent {
	switch name {
	case tools.EditToolName, tools.MultiEditToolName, tools.WriteToolName:
	default:
		return nil
	}
	var p struct {
		FilePath   string `json:"file_path"`
		OldContent string `json:"old_content"`
		NewContent string `json:"new_content"`
	}
	_, _, locations := toolInfo(cwd, name, string(params))
	if json.Unmarshal(params, &p) != nil || len(locations) == 0 {
		return nil
	}
	diff := acp.ToolDiffContent(locations[0].Path, p.NewContent, p.OldContent)
	if p.OldContent == "" {
		diff = acp.ToolDiffContent(locations[0].Path, p.NewContent)
	}
	return &diff
}

// askQuestion asks the client the agent's questions as an elicitation
// form. A client that cannot show forms never gets the question tool (see
// [agent.ready]), so a question reaching one anyway is cancelled at once:
// it must not block the run. A question of another front end's session in
// a shared project is left to that front end.
func (a *agent) askQuestion(w *workspace, req question.Request) {
	s, _ := a.owner(w, req.SessionID)
	callID := req.ToolCallID
	if s == nil && w.p.Shared() {
		return
	}
	if s == nil || !a.elicitation() {
		w.p.CancelQuestion(a.ctx, req.ID)
		return
	}

	ctx, cancel := context.WithCancel(a.ctx)
	defer cancel()
	if !a.track(req.ID, cancel) {
		return
	}
	defer a.untrack(req.ID)
	if !w.p.QuestionPending(req.ID) {
		return
	}

	schema := acp.ElicitationSchema{
		Type:       acp.ElicitationSchemaTypeObject,
		Properties: make(map[string]acp.ElicitationPropertySchema, len(req.Questions)),
	}
	for _, q := range req.Questions {
		schema.Properties[q.ID] = questionSchema(q)
		if !q.Optional {
			schema.Required = append(schema.Required, q.ID)
		}
	}
	message := req.ConfirmTitle
	if message == "" && len(req.Questions) > 0 {
		message = req.Questions[0].Text
	}
	scope := &acp.ElicitationSessionScope{SessionId: acp.SessionId(s.id)}
	if callID != "" {
		scope.ToolCallId = new(acp.ToolCallId(callID))
	}
	resp, err := a.conn.CreateElicitation(ctx, acp.CreateElicitationRequest{Form: &acp.CreateElicitationForm{
		Message:         message,
		RequestedSchema: schema,
		Session:         scope,
	}})
	if ctx.Err() != nil {
		return
	}
	if err == nil && resp.Decline != nil && req.MCPServer != "" {
		w.p.AnswerQuestion(a.ctx, req.ID, nil)
		return
	}
	if err != nil || resp.Accept == nil {
		if err != nil {
			slog.Warn("Question failed; cancelling it", "error", err)
		}
		w.p.CancelQuestion(a.ctx, req.ID)
		return
	}
	answers := make([]question.Answer, 0, len(req.Questions))
	for _, q := range req.Questions {
		answers = append(answers, answer(q, resp.Accept.Content[q.ID]))
	}
	w.p.AnswerQuestion(a.ctx, req.ID, answers)
}

// questionSchema is the form field for one of the agent's questions.
func questionSchema(q question.Question) acp.ElicitationPropertySchema {
	title := q.Text
	var description *string
	if q.Description != "" {
		description = new(q.Description)
	}
	var selected *string
	if len(q.Selected) > 0 {
		selected = &q.Selected[0]
	}
	options := make([]acp.EnumOption, 0, len(q.Choices))
	for _, c := range q.Choices {
		o := acp.EnumOption{Const: c.ID, Title: c.Label}
		if c.Description != "" {
			o.Description = new(c.Description)
		}
		options = append(options, o)
	}
	switch q.Type {
	case question.TypeYesNo:
		return acp.ElicitationPropertySchema{Boolean: &acp.ElicitationPropertySchemaBoolean{Title: &title, Description: description}}
	case question.TypeSingleChoice:
		return acp.ElicitationPropertySchema{String: &acp.ElicitationPropertySchemaString{Title: &title, Description: description, OneOf: options, Default: selected}}
	case question.TypeMultiChoice:
		return acp.ElicitationPropertySchema{Array: &acp.ElicitationPropertySchemaArray{
			Title:       &title,
			Description: description,
			Default:     q.Selected,
			Items:       acp.MultiSelectItems{Titled: &acp.TitledMultiSelectItems{AnyOf: options}},
		}}
	default:
		return acp.ElicitationPropertySchema{String: &acp.ElicitationPropertySchemaString{Title: &title, Description: description}}
	}
}

// answer reads the answer to a question from its form field.
func answer(q question.Question, v acp.ElicitationContentValue) question.Answer {
	a := question.Answer{QuestionID: q.ID}
	switch {
	case v.Boolean != nil:
		a.Yes = new(bool(*v.Boolean))
	case v.StringArray != nil:
		a.SelectedIDs = []string(*v.StringArray)
	case v.String != nil && q.Type == question.TypeSingleChoice:
		a.SelectedIDs = []string{string(*v.String)}
	case v.String != nil:
		a.FillInText = string(*v.String)
	default:
		a.SelectedIDs = q.Selected // Left out, rather than cleared.
	}
	return a
}
