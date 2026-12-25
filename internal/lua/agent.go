package lua

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	glua "github.com/yuin/gopher-lua"
)

// Events of the agent, roughly in the order a turn fires them. session is
// the ID of the session they are about, and a turn is all the agent does
// about one prompt.
const (
	// EventPrompt fires when the user, or crush.agent.send, sends a prompt,
	// before anything is done with it. The fields are session, prompt, files,
	// the paths of the attachments, and plugin, the name of the plugin that
	// sent it, if one did. Handlers can change prompt and files, add notes for
	// the model, and deny the prompt: with a reason, which the user reads, or
	// without one if they answered it themselves.
	EventPrompt = "prompt"
	// EventTurnStart fires when the agent starts working on a prompt, with
	// session and prompt.
	EventTurnStart = "turn_start"
	// EventRequest fires before each request of a turn to the model, a
	// subagent's turn included. The fields are session, provider, model, step,
	// which counts the requests from 1, system, messages and tools, a list of
	// names. Changes to the last three are for this request only. Messages
	// that a handler leaves alone go out as they are, with all that an event
	// does not show, such as images.
	EventRequest = "request"
	// EventMessage fires while a message of the conversation is written: the
	// fields are session, id, role, text and thinking so far, and done, which
	// is true once for each message, when it is complete.
	EventMessage = "message"
	// EventPreToolUse fires before a tool runs, with session, id, tool and
	// input. Handlers can change input. One that had it before another handler
	// or a hook changed it gets the event once more, but can only deny or halt.
	EventPreToolUse = "pre_tool_use"
	// EventPermissionRequest fires before the user is asked whether a tool
	// may go on. The fields are session, id, tool, action, path, which is a
	// directory, description, input and, if Crush thinks the call may do
	// harm, danger, which says why.
	EventPermissionRequest = "permission_request"
	// EventPostToolUse fires after a tool ran. The fields are those of
	// pre_tool_use, output, data, which is what the tool reports to the UI,
	// error if it failed, and seconds. Handlers can change output.
	EventPostToolUse = "post_tool_use"
	// EventTurnEnd fires once the agent is done with a prompt, however that
	// went. The fields are session, text, the last thing it said, reason, one
	// of done, canceled and error, error, and usage, with the input and output
	// tokens of all of the turn's requests and their cost.
	EventTurnEnd = "turn_end"
	// EventPreCompact fires before a session is compacted. The fields are
	// session, trigger, manual or auto, instructions and before, the ID of
	// the first message that stays, or nil if none does. Handlers can change
	// instructions, or set summary to stand in for the one the model would
	// write. That one also covers an earlier summary, which is the last
	// message marked as one.
	EventPreCompact = "pre_compact"
	// EventPostCompact fires after that, with session, trigger and, if it
	// failed, error.
	EventPostCompact = "post_compact"
	// EventModelChange fires when the user's session is on another model, with
	// provider, model and effort.
	EventModelChange = "model_change"
	// EventModeChange fires when Crush is in another mode, see [Modes].
	EventModeChange = "mode_change"
	// EventShell fires before a "!" command of the user runs, with session and
	// command. Handlers can change command, or set output and code to answer
	// in its place.
	EventShell = "shell"
)

// Modes are the values of crush.agent.mode, in the order the user switches
// through them.
var Modes = []string{"code", "plan", "auto", "yolo", "sysadmin"}

// Requests to the [Host] about the agent. Session is the ID of a session, or
// "" for the one the user is in. Those without a result answer nil.
type (
	// SendPrompt sends Text as if the user had typed it, and is done once the
	// prompt is on its way. Without a session it starts one. The [UI] gets it
	// after that, to show it. The error is a [Refusal] if there are too many.
	SendPrompt struct {
		Plugin  string
		Text    string
		Files   []string // paths to attach
		Session string
	}

	// StopAgent cancels what the agent does in a session.
	StopAgent struct{ Session string }

	// AgentBusy asks whether the agent works in a session. The result is a
	// bool.
	AgentBusy struct{ Session string }

	// AwaitAgent is done once the agent no longer works in a session.
	AwaitAgent struct{ Session string }

	// CompactSession compacts a session and is done after that.
	CompactSession struct {
		Session      string
		Instructions string
	}

	// CurrentModel asks which model a session runs on. The result is a
	// [Model].
	CurrentModel struct{ Session string }

	// UseModel runs a session on another model from its next prompt on. Name
	// is "provider/model", or the ID of a model that only one provider has.
	// The [UI] gets it after that, to show it.
	UseModel struct {
		Name    string
		Effort  string // "" for the model's default
		Session string
	}

	// CurrentMode asks for the mode. The result is one of [Modes].
	CurrentMode struct{}

	// SetMode switches to one of [Modes]. The [UI] gets it after that, to
	// show it.
	SetMode struct{ Mode string }
)

// Model describes a model to plugins.
type Model struct {
	Provider      string
	ID            string
	Name          string
	Effort        string // reasoning effort, "" if the model has none
	ContextWindow int64  // in tokens, 0 if unknown
}

// AskUI sends the UI a request for the [Host] and waits for the answer.
// Without a UI the error is [ErrNoUI].
func (m *Manager) AskUI(ctx context.Context, request any) (any, error) {
	return m.do(ctx, request)
}

// agentModule adds crush.agent: prompts, the running turn, the model and the
// mode. What can't be done returns nil and why.
func agentModule(p *Plugin, L *glua.LState, crush *glua.LTable) {
	L.SetFuncs(namespace(L, crush, "agent"), map[string]glua.LGFunction{
		"send": p.sendPrompt,
		// tell(text) gives the model a note with the next prompt.
		"tell": func(L *glua.LState) int {
			p.m.notes.add(validText(L.CheckString(1)))
			return 0
		},
		"stop": func(L *glua.LState) int { return p.order(L, StopAgent{p.sessionArg(L, 1)}) },
		"wait": func(L *glua.LState) int { return p.order(L, AwaitAgent{p.sessionArg(L, 1)}) },
		"busy": func(L *glua.LState) int { return p.query(L, AgentBusy{p.sessionArg(L, 1)}) },
		// compact(instructions) waits for the session to be compacted.
		"compact": func(L *glua.LState) int {
			return p.order(L, CompactSession{Session: p.session(L), Instructions: validText(L.OptString(1, ""))})
		},
		"model":     func(L *glua.LState) int { return p.query(L, CurrentModel{p.sessionArg(L, 1)}) },
		"use_model": p.useModel,
		"mode":      func(L *glua.LState) int { return p.query(L, CurrentMode{}) },
		"set_mode": func(L *glua.LState) int {
			mode := L.CheckString(1)
			if !slices.Contains(Modes, mode) {
				L.ArgError(1, fmt.Sprintf("there is no mode %q%s; the modes are %s", mode, suggest(mode, Modes), joinWords(Modes)))
			}
			return p.order(L, SetMode{mode})
		},
	})
}

// Refusal is the error for a prompt that a plugin must not send, or there
// might be no end to them. It takes a mistake in the plugin to get there, so
// the user hears of it too.
type Refusal string

func (r Refusal) Error() string { return string(r) }

// refusal returns why the plugin must not send a prompt from a call with ctx,
// or nil.
func (p *Plugin) refusal(ctx context.Context) error {
	on, _ := ctx.Value(handledKey{}).(*handled)
	switch {
	case on == nil:
	case on.event == EventPrompt && on.fields.Text("plugin") == p.name:
		return Refusal("it answers the plugin's own prompt and would never end; check ev.plugin")
	case on.event == EventTurnEnd && on.fields.Text("reason") == "canceled":
		return Refusal("the turn was canceled, so it can't start another; check ev.reason")
	}
	return nil
}

// sendPrompt implements crush.agent.send(text, options). options has files,
// one path or a list, and session.
func (p *Plugin) sendPrompt(L *glua.LState) int {
	request := SendPrompt{Plugin: p.name, Text: validText(L.CheckString(1))}
	s := spec{table: L.OptTable(2, L.NewTable())}
	files, err := stringsFromLua(s.get("files"))
	if err != nil {
		L.ArgError(2, "files: "+err.Error())
	}
	request.Files = files
	request.Session = cmp.Or(s.str("session", ""), p.session(L))
	if err := s.done(); err != nil {
		L.ArgError(2, err.Error())
	}
	err = p.refusal(contextOf(L))
	if err == nil {
		_, err = p.askHost(L, request)
	}
	if refused, ok := errors.AsType[Refusal](err); ok {
		p.report("crush.agent.send", refused)
	}
	return pushOutcome(L, glua.LTrue, err)
}

// useModel implements crush.agent.use_model(name, options). options has
// effort and session.
func (p *Plugin) useModel(L *glua.LState) int {
	request := UseModel{Name: L.CheckString(1)}
	s := spec{table: L.OptTable(2, L.NewTable())}
	request.Effort = s.str("effort", "")
	request.Session = cmp.Or(s.str("session", ""), p.session(L))
	if err := s.done(); err != nil {
		L.ArgError(2, err.Error())
	}
	return p.order(L, request)
}

// sessionArg reads an optional session ID and falls back to the current
// session.
func (p *Plugin) sessionArg(L *glua.LState, n int) string {
	return cmp.Or(L.OptString(n, ""), p.session(L))
}

// order asks the host to do something. Lua gets true, or nil and why it was
// not done.
func (p *Plugin) order(L *glua.LState, request any) int {
	_, err := p.askHost(L, request)
	return pushOutcome(L, glua.LTrue, err)
}

// query asks the host for something and gives it to Lua, or nil and why
// there is nothing.
func (p *Plugin) query(L *glua.LState, request any) int {
	answer, err := p.askHost(L, request)
	return pushResult(L, answer, err)
}

// pushResult returns what the host answered to Lua, or nil and why there is
// nothing.
func pushResult(L *glua.LState, answer any, err error) int {
	if err != nil {
		return pushOutcome(L, nil, err)
	}
	switch v := answer.(type) {
	case Model:
		answer = map[string]any{
			"provider":       v.Provider,
			"model":          v.ID,
			"name":           v.Name,
			"effort":         emptyIsNil(v.Effort),
			"context_window": v.ContextWindow,
		}
	case *Session:
		if v == nil {
			return pushOutcome(L, glua.LNil, nil)
		}
		answer = v.fields()
	case []Session:
		sessions := make([]any, len(v))
		for i := range v {
			sessions[i] = v[i].fields()
		}
		answer = sessions
	case []Message:
		messages := make([]any, len(v))
		for i := range v {
			messages[i] = v[i].fields()
		}
		answer = messages
	}
	return pushOutcome(L, toLua(L, answer), nil)
}

// pushOutcome returns value to Lua, or nil and a message if there is an
// error.
func pushOutcome(L *glua.LState, value glua.LValue, err error) int {
	if err != nil {
		L.Push(glua.LNil)
		L.Push(glua.LString(err.Error()))
		return 2
	}
	L.Push(value)
	return 1
}

// emptyIsNil leaves a field out of a table when there is nothing in it.
func emptyIsNil(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// validText makes text from a plugin safe to store, send and show.
func validText(s string) string { return strings.ToValidUTF8(s, "\uFFFD") }

// maxNotes is how many notes wait for a prompt. A plugin that tells more than
// that repeats itself.
const maxNotes = 100

// noteList is what crush.agent.tell keeps for the next prompt.
type noteList struct {
	mu    sync.Mutex
	notes []string
}

func (n *noteList) add(note string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if note == "" || slices.Contains(n.notes, note) {
		return
	}
	n.notes = append(n.notes, note)
	n.notes = n.notes[max(0, len(n.notes)-maxNotes):]
}

// TakeNotes returns what plugins want the model to know with the next prompt,
// and forgets it.
func (m *Manager) TakeNotes() []string {
	if m == nil {
		return nil
	}
	m.notes.mu.Lock()
	defer m.notes.mu.Unlock()
	notes := m.notes.notes
	m.notes.notes = nil
	return notes
}
