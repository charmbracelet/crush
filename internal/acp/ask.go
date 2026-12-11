package acp

import (
	"context"
	"encoding/json"
	"log/slog"
	"slices"

	acp "github.com/coder/acp-go-sdk"

	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/permission"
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

// owner finds the open session a request was raised for and the tool call
// of that session it comes from. A subagent's request comes from the tool
// call that started the subagent, as subagents are not sessions of their
// own for the client.
func (a *agent) owner(w *workspace, sessionID, toolCallID string) (*session, string) {
	for range 8 {
		if s := a.lookup(sessionID); s != nil {
			return s, toolCallID
		}
		_, parentCall, ok := w.ws.Sessions.ParseAgentToolSessionID(sessionID)
		if !ok {
			return nil, ""
		}
		cs, err := w.ws.Sessions.Get(a.ctx, sessionID)
		if err != nil {
			return nil, ""
		}
		sessionID, toolCallID = cs.ParentSessionID, parentCall
	}
	return nil, ""
}

// denyKey is what a "deny for this session" answer covers.
func denyKey(req permission.PermissionRequest) string {
	return req.ToolName + "\x00" + req.Action + "\x00" + req.Path + "\x00" + req.GrantKey
}

// askPermission asks the client to allow a tool call. A request nobody here
// can answer is denied rather than left to block its run.
func (a *agent) askPermission(w *workspace, req permission.PermissionRequest) {
	perms := w.ws.Permissions
	s, callID := a.owner(w, req.SessionID, req.ToolCallID)
	if s == nil {
		perms.Deny(req)
		return
	}
	s.mu.Lock()
	denied := s.denied[denyKey(req)]
	s.mu.Unlock()
	if denied {
		perms.Deny(req)
		return
	}

	ctx, cancel := context.WithCancel(a.ctx)
	defer cancel()
	if !a.track(req.ToolCallID, cancel) {
		return
	}
	defer a.untrack(req.ToolCallID)
	// The event resolving the request can overtake the request's own.
	if !slices.ContainsFunc(perms.ActiveRequests(), func(r permission.PermissionRequest) bool { return r.ID == req.ID }) {
		return
	}

	params, _ := json.Marshal(req.Params)
	update := acp.ToolCallUpdate{ToolCallId: acp.ToolCallId(callID)}
	s.mu.Lock()
	if callID == req.ToolCallID {
		// The tool call may not be announced yet: events from different
		// sources can arrive out of order.
		s.ensureCallLocked(req.ToolCallID, req.ToolName, string(params))
	} else {
		_, title, _ := toolInfo(s.w.ws.Path, req.ToolName, string(params))
		update.Content = acp.PatchSet([]acp.ToolCallContent{acp.ToolContent(acp.TextBlock("Subagent: " + title))})
	}
	s.mu.Unlock()
	if diff := permissionDiff(s.w.ws.Path, req.ToolName, params); diff != nil {
		content, _ := update.Content.Value()
		update.Content = acp.PatchSet(append(content, *diff))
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
		perms.Deny(req)
		return
	}
	if resp.Outcome.Selected == nil {
		perms.Deny(req)
		return
	}
	switch resp.Outcome.Selected.OptionId {
	case allowOnce:
		perms.Grant(req)
	case allowAlways:
		perms.GrantPersistent(req)
	case rejectAlways:
		s.mu.Lock()
		s.denied[denyKey(req)] = true
		s.mu.Unlock()
		perms.Deny(req)
	default:
		perms.Deny(req)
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
// it must not block the run.
func (a *agent) askQuestion(w *workspace, req question.Request) {
	questions := w.ws.Questions
	s, callID := a.owner(w, req.SessionID, req.ToolCallID)
	if s == nil || !a.elicitation() {
		questions.Cancel(req.ID)
		return
	}

	ctx, cancel := context.WithCancel(a.ctx)
	defer cancel()
	if !a.track(req.ID, cancel) {
		return
	}
	defer a.untrack(req.ID)
	if !slices.ContainsFunc(questions.Pending(), func(r question.Request) bool { return r.ID == req.ID }) {
		return
	}

	schema := acp.ElicitationSchema{
		Type:       acp.ElicitationSchemaTypeObject,
		Properties: make(map[string]acp.ElicitationPropertySchema, len(req.Questions)),
	}
	for _, q := range req.Questions {
		schema.Properties[q.ID] = questionSchema(q)
		schema.Required = append(schema.Required, q.ID)
	}
	message := req.ConfirmTitle
	if message == "" && len(req.Questions) > 0 {
		message = req.Questions[0].Text
	}
	resp, err := a.conn.CreateElicitation(ctx, acp.CreateElicitationRequest{Form: &acp.CreateElicitationForm{
		Message:         message,
		RequestedSchema: schema,
		Session: &acp.ElicitationSessionScope{
			SessionId:  acp.SessionId(s.id),
			ToolCallId: new(acp.ToolCallId(callID)),
		},
	}})
	if ctx.Err() != nil {
		return
	}
	if err != nil || resp.Accept == nil {
		if err != nil {
			slog.Warn("Question failed; cancelling it", "error", err)
		}
		questions.Cancel(req.ID)
		return
	}
	answers := make([]question.Answer, 0, len(req.Questions))
	for _, q := range req.Questions {
		answers = append(answers, answer(q, resp.Accept.Content[q.ID]))
	}
	questions.Answer(req.ID, answers)
}

// questionSchema is the form field for one of the agent's questions.
func questionSchema(q question.Question) acp.ElicitationPropertySchema {
	title := q.Text
	var description *string
	if q.Description != "" {
		description = new(q.Description)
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
		return acp.ElicitationPropertySchema{String: &acp.ElicitationPropertySchemaString{Title: &title, Description: description, OneOf: options}}
	case question.TypeMultiChoice:
		return acp.ElicitationPropertySchema{Array: &acp.ElicitationPropertySchemaArray{
			Title:       &title,
			Description: description,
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
	}
	return a
}
