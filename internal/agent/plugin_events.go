package agent

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"charm.land/fantasy"
	"github.com/tidwall/sjson"

	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/hooks"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/redact"
	"github.com/charmbracelet/crush/internal/session"
)

// The Lua plugins hear of what the agent does where the shell hooks do, after
// them, or before them if it is a tool that is about to run. Events that a
// handler can change are waited for, with the context of the work they hold
// up, so canceling that work ends the wait too. The rest are only handed over.
// Nothing is gathered for events nobody listens to.

// PromptDeniedError is returned for a prompt that a plugin held back. It has
// the prompt as it was sent, since nothing else keeps it.
type PromptDeniedError struct {
	Plugin      string
	Prompt      string
	Attachments []message.Attachment
	// Reason is what the plugin gave the user, "" if it said nothing, as
	// when it answered the prompt itself.
	Reason string
}

func (e *PromptDeniedError) Error() string {
	// A reason may be a sentence. Errors are not.
	return cmp.Or(strings.TrimSuffix(e.Reason, "."), fmt.Sprintf("the %s plugin held the prompt back", e.Plugin))
}

// pluginSender is the plugin that sent a prompt, and what it and the others
// had for the model by then.
type pluginSender struct {
	plugin string
	notes  []string
}

type (
	senderKey struct{} // *pluginSender
	notesKey  struct{} // []string
)

// WithSender marks ctx as that of a prompt which a plugin sends now. It takes
// the notes that wait for a prompt along.
func WithSender(ctx context.Context, plugins *lua.Manager, plugin string) context.Context {
	return context.WithValue(ctx, senderKey{}, &pluginSender{plugin: plugin, notes: plugins.TakeNotes()})
}

func senderOf(ctx context.Context) *pluginSender {
	sender, _ := ctx.Value(senderKey{}).(*pluginSender)
	return sender
}

// pluginNotes returns what plugins want the model to know with the prompt
// that runs with ctx.
func pluginNotes(ctx context.Context) []string {
	notes, _ := ctx.Value(notesKey{}).([]string)
	return notes
}

// runPrompt runs a prompt that somebody sent, once the plugins had their say
// about it. They get it when it is sent, however long it may then wait for a
// running turn.
func (c *coordinator) runPrompt(ctx context.Context, accept *AcceptedRun, sessionID, prompt string, attachments []message.Attachment) (*fantasy.AgentResult, error) {
	var notes []string
	if c.plugins.HandlesEvent(lua.EventPrompt) && !message.HiddenUserMessage(ctx) {
		if accept == nil {
			// Keeps the prompt's place, and makes the session count as busy,
			// so that the user can cancel.
			accept = c.BeginAccepted(sessionID)
			defer accept.Close()
		}
		var err error
		if prompt, attachments, notes, err = c.askAboutPrompt(ctx, accept, prompt, attachments); err != nil {
			return nil, err
		}
	}
	if sender := senderOf(ctx); sender != nil {
		notes = append(sender.notes, notes...)
	} else {
		notes = append(c.plugins.TakeNotes(), notes...)
	}
	ctx = context.WithValue(ctx, notesKey{}, notes)
	return c.run(ctx, accept, nil, sessionID, prompt, attachments...)
}

// askAboutPrompt lets the plugins change a prompt, add notes for the model or
// hold the prompt back. If it is canceled meanwhile it stays as it was, and
// the agent records that it never ran.
func (c *coordinator) askAboutPrompt(ctx context.Context, accept *AcceptedRun, prompt string, attachments []message.Attachment) (string, []message.Attachment, []string, error) {
	ctx, release := accept.hold(ctx)
	defer release()
	files := make([]string, len(attachments))
	for i, attachment := range attachments {
		files[i] = attachmentName(attachment)
	}
	fields := lua.Event{"session": accept.sessionID, "prompt": prompt, "files": files}
	if sender := senderOf(ctx); sender != nil {
		fields["plugin"] = sender.plugin
	}
	changed, attached := prompt, attachments
	ev := c.plugins.Ask(ctx, lua.EventPrompt, "", fields, func(ev lua.Event) error {
		text := ev.Text("prompt")
		files, err := c.attach(attachments, ev.Texts("files"))
		if err == nil {
			err = ValidateCall(SessionAgentCall{SessionID: accept.sessionID, Prompt: text, Attachments: files})
		}
		if err == nil {
			changed, attached = text, files
		}
		return err
	})
	ev.AskAgain(ctx, nil)
	if ctx.Err() != nil {
		return prompt, attachments, nil, nil
	}
	if ev.Denied() {
		return "", nil, nil, &PromptDeniedError{Plugin: ev.Decider(), Prompt: prompt, Attachments: attachments, Reason: ev.Reason()}
	}
	ctx = redact.WithEnabled(ctx, c.cfg.Config().Options.SecretsRedacted())
	return redact.Added(ctx, prompt, changed), attached, ev.Notes(), nil
}

// attach returns the attachments that names stand for: those the prompt had
// already, and files to read. Pictures that come without a path may all have
// the same name, so each is taken once, in order.
func (c *coordinator) attach(had []message.Attachment, names []string) ([]message.Attachment, error) {
	had = slices.Clone(had)
	var attachments []message.Attachment
	for _, name := range names {
		i := slices.IndexFunc(had, func(a message.Attachment) bool { return attachmentName(a) == name })
		if i >= 0 {
			attachments = append(attachments, had[i])
			had = slices.Delete(had, i, i+1)
			continue
		}
		attachment, err := message.ReadAttachment(c.cfg.WorkingDir(), name)
		if err != nil {
			return nil, err
		}
		attachments = append(attachments, attachment)
	}
	return attachments, nil
}

func attachmentName(a message.Attachment) string { return cmp.Or(a.FilePath, a.FileName) }

// pluginNotesPrompt tells the model what plugins added to a prompt, ahead of
// it. It is "" without notes.
func pluginNotesPrompt(ctx context.Context, notes []string) string {
	if len(notes) == 0 {
		return ""
	}
	return "<system_reminder>\n" + redact.Secrets(ctx, strings.Join(notes, "\n\n")) + "\n</system_reminder>\n\n"
}

// heldRunKey is for the prompt that the plugins asked with a context are
// deciding about, a [*AcceptedRun].
type heldRunKey struct{}

func heldRun(ctx context.Context) *AcceptedRun {
	run, _ := ctx.Value(heldRunKey{}).(*AcceptedRun)
	return run
}

// hold returns the context for what has to happen before an accepted prompt
// can go on. It ends when the session is canceled. release ends it, too.
func (r *AcceptedRun) hold(ctx context.Context) (_ context.Context, release func()) {
	clientID := clientIDFromContext(ctx)
	ctx, cancel := context.WithCancel(context.WithValue(ctx, heldRunKey{}, r))
	r.agent.acceptedMu.Lock()
	r.clientID = clientID
	r.agent.held[r] = cancel
	r.agent.acceptedMu.Unlock()
	return ctx, func() {
		r.agent.acceptedMu.Lock()
		delete(r.agent.held, r)
		r.agent.acceptedMu.Unlock()
		cancel()
	}
}

// stopHeld ends the wait for the plugins that decide about a session's
// accepted prompts, for those that match. The caller holds acceptedMu.
func (a *sessionAgent) stopHeld(sessionID string, match func(*AcceptedRun) bool) {
	for run, stop := range a.held {
		if run.sessionID == sessionID && match(run) {
			stop()
		}
	}
}

// hasOtherWork is HasPendingWork, except that a prompt whose plugins ask, as
// told by ctx, does not count itself or what was sent after it.
func (a *sessionAgent) hasOtherWork(ctx context.Context, sessionID string) bool {
	held := heldRun(ctx)
	if held == nil || held.agent != a || held.sessionID != sessionID {
		return a.HasPendingWork(sessionID)
	}
	if held.prev != nil {
		select {
		case <-held.prev:
		default:
			return true
		}
	}
	return a.HasActiveTurn(sessionID)
}

// BusyFor reports whether the agent works in a session, for a plugin that
// was called with ctx. A prompt that waits for the plugin does not count.
func BusyFor(ctx context.Context, c Coordinator, sessionID string) bool {
	if held := heldRun(ctx); held != nil && held.sessionID == sessionID {
		return held.agent.hasOtherWork(ctx, sessionID)
	}
	return c.IsSessionBusy(sessionID)
}

// WaitingPrompts returns how many prompts of a session the agent has yet to
// start on.
func WaitingPrompts(c Coordinator, sessionID string) int {
	coord, ok := c.(*coordinator)
	if !ok {
		return 0
	}
	agent, ok := coord.currentAgent().(*sessionAgent)
	if !ok {
		return 0
	}
	accepted, _ := agent.acceptedRuns.Get(sessionID)
	return accepted + agent.QueuedPrompts(sessionID)
}

// CancelFor cancels what the agent does in a session, for a plugin that was
// called with ctx. A prompt that waits for the plugin goes on after that.
func CancelFor(ctx context.Context, c Coordinator, sessionID string) {
	if held := heldRun(ctx); held != nil && held.sessionID == sessionID {
		held.agent.cancel(sessionID, held)
		return
	}
	c.Cancel(sessionID)
}

// tellTurnStart tells the plugins that the agent starts on a prompt. Going
// on after a compaction is the same turn.
func (a *sessionAgent) tellTurnStart(call SessionAgentCall) {
	if call.NonInteractive || call.continuation.kind != continuationNone || !a.plugins.HandlesEvent(lua.EventTurnStart) {
		return
	}
	a.plugins.Post(lua.EventTurnStart, "", lua.Event{"session": call.SessionID, "prompt": call.Prompt})
}

// turnUsage is what the requests of a turn took.
type turnUsage struct {
	input, output int64
	cost          float64
}

func (u *turnUsage) add(usage fantasy.Usage, cost float64) {
	u.input += contextTokens(usage)
	u.output += usage.OutputTokens
	u.cost += cost
}

// tellTurnEnd tells the plugins that the agent is done with a prompt.
func (a *sessionAgent) tellTurnEnd(ctx context.Context, call SessionAgentCall, out turnOutcome) {
	if call.NonInteractive || out.continued || !a.plugins.HandlesEvent(lua.EventTurnEnd) {
		return
	}
	ev := lua.Event{
		"session": call.SessionID,
		"text":    "",
		"reason":  "done",
		"usage":   map[string]any{"input": out.used.input, "output": out.used.output, "cost": out.used.cost},
	}
	if out.assistant != nil {
		ev["text"] = out.assistant.Content().Text
	}
	if errors.Is(out.err, context.Canceled) {
		ev["reason"] = "canceled"
	} else if out.err != nil {
		ev["reason"], ev["error"] = "error", out.err.Error()
	}
	if a.headless == nil || !a.headless() || ctx.Err() != nil {
		a.plugins.Post(lua.EventTurnEnd, "", ev)
		return
	}
	// The process may end with the turn, so let the handlers finish, and
	// send the next prompt if they want to.
	a.plugins.Emit(context.WithValue(ctx, tools.SessionIDContextKey, call.SessionID), lua.EventTurnEnd, "", ev)
}

// askBeforeTool lets the plugins change, allow or block a tool call. askAgain
// has to follow once nothing can change the call anymore. It returns an error
// only if ctx ended meanwhile, and then the tool must not run, as a plugin was
// still deciding.
func askBeforeTool(ctx context.Context, plugins *lua.Manager, call *fantasy.ToolCall) (*lua.Round, error) {
	if !plugins.HandlesEvent(lua.EventPreToolUse) {
		return &lua.Round{}, nil
	}
	input := lua.ToolInput(call.Input)
	asked := plugins.Ask(ctx, lua.EventPreToolUse, call.Name, lua.Event{
		"session": tools.GetSessionFromContext(ctx),
		"id":      call.ID,
		"tool":    call.Name,
		"input":   input,
	}, nil)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if changed, _ := asked.Event["input"].(json.RawMessage); string(changed) != string(input) {
		call.Input = string(changed)
	}
	// A handler may have asked the user, which is not time the call ran.
	clockOf(ctx, call.ID).start()
	return asked, nil
}

// askAgain lets the plugins that saw a tool call with another input than it
// has now block it. Its error is that of askBeforeTool.
func askAgain(ctx context.Context, asked *lua.Round, call fantasy.ToolCall) error {
	if asked.Event == nil {
		return nil // No plugin listens.
	}
	if asked.AskAgain(ctx, lua.Event{"input": lua.ToolInput(call.Input)}) {
		clockOf(ctx, call.ID).start()
	}
	return ctx.Err()
}

// blockedToolResponse is the result of a tool call that a plugin blocked, with
// what hooks did before. A halt ends the whole turn; after a deny the model can
// try something else.
func blockedToolResponse(ev lua.Event, before ...hooks.AggregateResult) fantasy.ToolResponse {
	what := "Tool call blocked "
	if ev.Halted() {
		what = "Turn halted "
	}
	resp := fantasy.NewTextErrorResponse(joinNonEmpty(what+byPlugin(ev), ev.Notes()...))
	resp.StopTurn = ev.Halted()
	resp.Metadata = mergeHookMetadata("", before...)
	return resp
}

// byPlugin says which plugin decided about an event, and why.
func byPlugin(ev lua.Event) string {
	text := "by the " + ev.Decider() + " plugin."
	if reason := ev.Reason(); reason != "" {
		text += " Reason: " + reason
	}
	return text
}

// tellAfterTool tells the plugins how a tool call that ran for so long went.
// They can change its output, and it returns what they want the model to know
// besides. failure is an error that ends the run.
func tellAfterTool(ctx context.Context, plugins *lua.Manager, call fantasy.ToolCall, ran time.Duration, resp *fantasy.ToolResponse, failure error) (notes []string) {
	if !plugins.HandlesEvent(lua.EventPostToolUse) {
		return nil
	}
	fields := lua.Event{
		"session": tools.GetSessionFromContext(ctx),
		"id":      call.ID,
		"tool":    call.Name,
		"input":   lua.ToolInput(call.Input),
		"output":  resp.Content,
		"seconds": ran.Seconds(),
	}
	// A plugin's tool keeps its data in a field of its own there, next to
	// what Crush adds.
	var metadata map[string]json.RawMessage
	if json.Unmarshal([]byte(resp.Metadata), &metadata) == nil {
		fields["data"] = json.RawMessage(resp.Metadata)
		if own, ok := metadata["data"]; ok {
			fields["data"] = own
		}
	}
	if failure != nil {
		// Nothing goes on from here that a handler could change.
		fields["error"] = failure.Error()
		plugins.Post(lua.EventPostToolUse, call.Name, fields)
		return nil
	}
	if resp.IsError {
		fields["error"] = resp.Content
	}
	ev := plugins.Emit(ctx, lua.EventPostToolUse, call.Name, fields)
	resp.Content = ev.Text("output")
	resp.StopTurn = resp.StopTurn || ev.Halted()
	return ev.Notes()
}

type denialKey struct{} // *atomic.Pointer[string]

// explainable returns a context for a tool call in which [ExplainDenial] can
// be used, and what puts the explanation into the result of the call.
func explainable(ctx context.Context) (context.Context, func(resp *fantasy.ToolResponse)) {
	denial := new(atomic.Pointer[string])
	return context.WithValue(ctx, denialKey{}, denial), func(resp *fantasy.ToolResponse) {
		reason := denial.Load()
		if reason == nil || !resp.IsError {
			return
		}
		// The tool took it for a no of the user, which ends the turn.
		resp.Content, resp.StopTurn = *reason, false
		resp.Metadata, _ = sjson.Delete(resp.Metadata, "outcome")
	}
}

// ExplainDenial says for the tool that asked for permission with ctx which
// plugin said no in the user's place, and why. The model can then try
// something else.
func ExplainDenial(ctx context.Context, ev lua.Event) {
	if denial, ok := ctx.Value(denialKey{}).(*atomic.Pointer[string]); ok {
		denial.Store(new("Permission denied " + byPlugin(ev)))
	}
}

// compactionRequest is what plugins decide about a compaction.
type compactionRequest struct {
	instructions string
	// summary takes the place of the one the model would write, if set.
	summary string
}

// askBeforeCompaction lets the plugins change or block a compaction, which
// replaces the messages before the one with the ID kept, or all of them if
// that is "".
func (a *sessionAgent) askBeforeCompaction(ctx context.Context, sessionID, trigger, instructions, kept string) (compactionRequest, error) {
	if !a.plugins.HandlesEvent(lua.EventPreCompact) {
		return compactionRequest{instructions: instructions}, nil
	}
	fields := lua.Event{"session": sessionID, "trigger": trigger, "instructions": instructions}
	if kept != "" {
		fields["before"] = kept
	}
	ev := a.plugins.Emit(context.WithValue(ctx, tools.SessionIDContextKey, sessionID), lua.EventPreCompact, "", fields)
	if err := ctx.Err(); err != nil {
		return compactionRequest{}, err
	}
	if ev.Denied() {
		return compactionRequest{}, fmt.Errorf("%w %s", ErrCompactionBlocked, byPlugin(ev))
	}
	return compactionRequest{instructions: ev.Text("instructions"), summary: strings.TrimSpace(ev.Text("summary"))}, nil
}

// tellCompacted tells the plugins how a compaction ended.
func (a *sessionAgent) tellCompacted(sessionID, trigger string, err error) {
	ev := lua.Event{"session": sessionID, "trigger": trigger}
	if errors.Is(err, context.Canceled) {
		ev["error"] = "canceled"
	} else if err != nil {
		ev["error"] = err.Error()
	}
	a.plugins.Post(lua.EventPostCompact, "", ev)
}

// Mode names what the user switched Crush to: planning, or coding with one
// of the permission modes. It is one of [lua.Modes]. Without an agent yet, c
// is nil.
func Mode(c Coordinator, permissions permission.Service) string {
	if c != nil && c.MainAgent() == config.AgentPlan {
		return "plan"
	}
	switch permissions.PermissionMode() {
	case permission.PermissionModeYolo:
		return "yolo"
	case permission.PermissionModeAuto:
		return "auto"
	case permission.PermissionModeSysadmin:
		return "sysadmin"
	}
	return "code"
}

// PostMode tells the plugins which mode Crush is in, if it changed.
func PostMode(plugins *lua.Manager, c Coordinator, permissions permission.Service) {
	plugins.PostChange(lua.EventModeChange, func() lua.Event {
		return lua.Event{"mode": Mode(c, permissions)}
	})
}

// PostModel tells the plugins which model the user's session runs on, if it
// changed.
func PostModel(ctx context.Context, plugins *lua.Manager, c Coordinator) {
	plugins.PostChange(lua.EventModelChange, func() lua.Event {
		model, err := c.SessionModel(ctx, plugins.Session())
		if err != nil {
			return nil
		}
		ev := lua.Event{"provider": model.ModelCfg.Provider, "model": model.ModelCfg.Model}
		if effort := model.Effort(); effort != "" {
			ev["effort"] = effort
		}
		return ev
	})
}

// ContextWindow returns how many tokens fit the context window of the model a
// session runs on, 0 if that is not known. It does not need the model to work.
func ContextWindow(ctx context.Context, c Coordinator, sessionID string) int64 {
	coord, ok := c.(*coordinator)
	if !ok {
		return 0
	}
	selected, _, _, err := coord.sessionSelection(ctx, sessionID)
	if err != nil {
		return 0
	}
	model := coord.cfg.Config().GetModel(selected.Provider, selected.Model)
	if model == nil {
		return 0
	}
	return model.ContextWindow
}

// Effort is the reasoning effort the model runs with, "" if it has none.
func (m Model) Effort() string { return effectiveReasoningEffort(m) }

// toldMessages tells the plugins of the conversation as the agent writes it.
// It does so itself, rather than leave it to a subscriber, so that the last
// word of a message is out before the turn is over.
type toldMessages struct {
	message.Service
	plugins  *lua.Manager
	sessions session.Service

	mu sync.Mutex
	// open holds the messages that are not complete, by ID, with the text
	// and the reasoning plugins know of.
	open map[string][2]string
}

// tellMessages returns messages with plugins hearing of what is written to it.
func tellMessages(messages message.Service, plugins *lua.Manager, sessions session.Service) message.Service {
	if plugins == nil {
		return messages
	}
	return &toldMessages{Service: messages, plugins: plugins, sessions: sessions, open: make(map[string][2]string)}
}

func (t *toldMessages) Create(ctx context.Context, sessionID string, params message.CreateMessageParams) (message.Message, error) {
	msg, err := t.Service.Create(ctx, sessionID, params)
	if err != nil || msg.IsSummaryMessage || t.sessions.IsAgentToolSession(sessionID) {
		return msg, err
	}
	switch {
	case msg.Role == message.Assistant:
		t.mu.Lock()
		t.open[msg.ID] = [2]string{}
		t.mu.Unlock()
	case msg.IsPrompt() && !msg.Content().Hidden:
		t.post(msg, true)
	}
	return msg, nil
}

func (t *toldMessages) Update(ctx context.Context, msg message.Message) error {
	err := t.Service.Update(ctx, msg)
	content, done := [2]string{msg.Content().Text, msg.ReasoningContent().Thinking}, msg.IsFinished()
	// Held until it is posted, so that nothing overtakes the last one.
	t.mu.Lock()
	defer t.mu.Unlock()
	known, open := t.open[msg.ID]
	if done {
		delete(t.open, msg.ID)
	} else if open {
		t.open[msg.ID] = content
	}
	if open && (done || content != known) {
		t.post(msg, done)
	}
	return err
}

func (t *toldMessages) post(msg message.Message, done bool) {
	if !t.plugins.HandlesEvent(lua.EventMessage) {
		return
	}
	t.plugins.PostLatest(msg.ID, lua.EventMessage, "", lua.Event{
		"session":  msg.SessionID,
		"id":       msg.ID,
		"role":     string(msg.Role),
		"text":     msg.Content().Text,
		"thinking": msg.ReasoningContent().Thinking,
		"done":     done,
	})
}
