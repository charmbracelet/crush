package lua

import (
	"context"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"

	glua "github.com/yuin/gopher-lua"
)

// Events every plugin gets, whatever else runs.
const (
	// EventStart fires once Crush is up, and again after a reload, which
	// its reload field tells apart.
	EventStart = "start"
	// EventStop fires before the plugin unloads, on exit or for a reload.
	EventStop = "stop"
	// EventSessionChange fires when the user goes to another session. The
	// fields are session and previous, "" for none.
	EventSessionChange = "session_change"
)

// Event is what happened, as the fields a handler sees. Handlers may change
// them, and whoever fired the event reads them back.
type Event map[string]any

// Fields that the methods of an event set.
const (
	fieldDecision = "decision"
	fieldReason   = "reason"
	fieldHalt     = "halt"
	fieldNotes    = "notes"
)

// Denied reports whether a handler called deny or halt.
func (e Event) Denied() bool { return e[fieldDecision] == "deny" || e.Halted() }

// Allowed reports whether a handler called allow and none objected.
func (e Event) Allowed() bool { return e[fieldDecision] == "allow" && !e.Halted() }

// Halted reports whether a handler called halt.
func (e Event) Halted() bool { return e[fieldHalt] == true }

// Reason is what the handler that denied or halted said.
func (e Event) Reason() string { return e.Text(fieldReason) }

// Notes are what handlers want the model to know, in order.
func (e Event) Notes() []string {
	var notes []string
	values, _ := e[fieldNotes].([]any)
	for _, v := range values {
		if s, ok := v.(string); ok && s != "" {
			notes = append(notes, s)
		}
	}
	return notes
}

// Text returns a string field, or "" if it is not one.
func (e Event) Text(field string) string {
	s, _ := e[field].(string)
	return s
}

// eventSpec says what an event of Crush's own is like.
type eventSpec struct {
	// match means the event is about something with a name, such as a
	// tool, that handlers can select with "event:name".
	match bool
	// methods are what handlers can call on the event.
	methods []string
}

var eventSpecs = map[string]eventSpec{
	EventStart:         {},
	EventStop:          {},
	EventSessionChange: {},
	EventHTTPRequest:   {match: true},
	EventHTTPResponse:  {match: true},
}

// handler is a function a plugin gave to crush.on.
type handler struct {
	p     *Plugin
	event string
	match string // glob, "" for everything
	fn    *glua.LFunction
}

func (h *handler) wants(event, name string) bool {
	if h.event != event {
		return false
	}
	if h.match == "" {
		return true
	}
	ok, err := path.Match(h.match, name)
	return err == nil && ok
}

// HandlesEvent reports whether any plugin listens to event, so that callers
// can skip gathering what it carries.
func (m *Manager) HandlesEvent(event string) bool {
	if m == nil {
		return false
	}
	// The plugins a reload is about to bring may listen.
	return m.swap.running() || slices.ContainsFunc(m.handlers.all(), func(h *handler) bool { return h.event == event })
}

// Emit runs the handlers of an event one after another and returns the event
// as they left it. name is what the event is about, if anything, such as the
// tool. It waits for the handlers, which may be waiting for the user, so it
// must not be called on the UI's goroutine; see [Manager.Post] for that. A
// handler that denies or halts ends the round, and if it is about to run a tool
// or a command, so does one that fails, which counts as a deny. In other events
// one that fails has no say, unless it denied or halted before. Either way the
// user hears of the failure, but there is none if ctx ended.
func (m *Manager) Emit(ctx context.Context, event, name string, ev Event) Event {
	if m == nil {
		return ev
	}
	handlers, done := m.listeners(ctx, event, name)
	defer done()
	for _, h := range handlers {
		after, err := h.run(ctx, ev)
		if err != nil {
			h.p.report("the "+event+" handler", err)
			continue
		}
		ev = after
		if ev.Denied() {
			break
		}
	}
	return ev
}

// Post hands an event to its handlers without waiting for them. What they
// do to it is lost. Each plugin gets its events in order.
func (m *Manager) Post(event, name string, ev Event) {
	m.post("", event, name, ev)
}

// PostLatest is Post for events that arrive faster than plugins may handle
// them: of those with the same key, a plugin that is behind only gets the
// last.
func (m *Manager) PostLatest(key, event, name string, ev Event) {
	m.post(event+"\x00"+key, event, name, ev)
}

func (m *Manager) post(key, event, name string, ev Event) {
	if m == nil || m.swap.postpone(func() { m.deliver(key, event, name, ev) }) {
		return
	}
	m.deliver(key, event, name, ev)
}

func (m *Manager) deliver(key, event, name string, ev Event) {
	for _, h := range m.handlers.all() {
		if !h.wants(event, name) {
			continue
		}
		k := key
		if k != "" {
			// Two handlers of one plugin are not each other's updates.
			k = fmt.Sprintf("%s\x00%p", key, h)
		}
		h.post(k, ev)
	}
}

// post runs the handler with ev in its plugin's queue, see [Plugin.post].
func (h *handler) post(key string, ev Event) {
	h.p.post(key, func(ctx context.Context) { h.handle(ctx, ev) })
}

// handle runs the handler for an event that nobody waits for.
func (h *handler) handle(ctx context.Context, ev Event) {
	if _, err := h.run(ctx, ev); err != nil {
		h.p.report("the "+h.event+" handler", err)
	}
}

// run calls the handler with ev and returns ev as it left it. If it failed,
// that is ev as it was, except that it is denied if the handler said so before
// or the event fails closed.
func (h *handler) run(ctx context.Context, ev Event) (Event, error) {
	var table *glua.LTable
	var after Event
	err := h.p.call(ctx, h.fn, func(L *glua.LState) []glua.LValue {
		table = toLua(L, maps.Clone(ev)).(*glua.LTable)
		L.SetMetatable(table, eventMethods(L, h.event))
		return []glua.LValue{table}
	}, func(*glua.LState, []glua.LValue) error {
		fields, err := mapFromLua(table)
		after = fields
		return err
	})
	if err != nil {
		return ev, err
	}
	// Tables cannot tell an empty list from an empty map, and nil fields
	// disappear, so a field the handler left alone keeps its Go value.
	for name, before := range ev {
		if isEmpty(before) && isEmpty(after[name]) {
			after[name] = before
		}
	}
	return after, nil
}

func isEmpty(v any) bool {
	switch v := v.(type) {
	case nil:
		return true
	case []any:
		return len(v) == 0
	case []string:
		return len(v) == 0
	case map[string]any:
		return len(v) == 0
	}
	return false
}

// eventMethods returns the metatable that gives an event its methods.
func eventMethods(L *glua.LState, event string) *glua.LTable {
	available := eventSpecs[event].methods
	set := func(field string, value glua.LValue) glua.LGFunction {
		return func(L *glua.LState) int {
			ev := L.CheckTable(1)
			ev.RawSetString(field, value)
			if reason := L.OptString(2, ""); reason != "" {
				ev.RawSetString(fieldReason, glua.LString(reason))
			}
			return 0
		}
	}
	methods := map[string]glua.LGFunction{
		"allow": set(fieldDecision, glua.LString("allow")),
		"deny":  set(fieldDecision, glua.LString("deny")),
		"halt":  set(fieldHalt, glua.LTrue),
		"note": func(L *glua.LState) int {
			ev, text := L.CheckTable(1), L.CheckString(2)
			notes, ok := ev.RawGetString(fieldNotes).(*glua.LTable)
			if !ok {
				notes = L.NewTable()
				ev.RawSetString(fieldNotes, notes)
			}
			notes.Append(glua.LString(text))
			return 0
		},
	}
	meta := L.NewTable()
	meta.RawSetString("__index", L.NewFunction(func(L *glua.LState) int {
		name := keyString(L.Get(2))
		method, ok := methods[name]
		if !ok {
			return 0
		}
		if !slices.Contains(available, name) {
			L.RaiseError("%s events have no %s()", event, name)
		}
		L.Push(L.NewFunction(method))
		return 1
	}))
	return meta
}

// on implements crush.on(event, fn). event is a name, "name:match" for what
// the event is about, or a list of those.
func (p *Plugin) on(L *glua.LState) int {
	names, err := stringsFromLua(L.Get(1))
	if err != nil {
		L.ArgError(1, err.Error())
	}
	fn := L.CheckFunction(2)
	var removers []func()
	for _, name := range names {
		h, err := newHandler(p, name, fn)
		if err != nil {
			L.ArgError(1, err.Error())
		}
		removers = append(removers, p.m.handlers.add(h))
	}
	L.Push(p.newHandle(L, p.keep(func() {
		for _, remove := range removers {
			remove()
		}
	}), nil))
	return 1
}

func newHandler(p *Plugin, name string, fn *glua.LFunction) (*handler, error) {
	event, match, matched := strings.Cut(name, ":")
	h := &handler{p: p, event: event, match: match, fn: fn}
	if isCustomEvent(event) {
		if matched {
			return nil, fmt.Errorf("%q is an event of a plugin, which can't be narrowed with \":\"", event)
		}
		return h, nil
	}
	s, ok := eventSpecs[event]
	if !ok {
		return nil, fmt.Errorf("there is no event %q%s; the events are %s, and those of plugins, which have a dot in their name",
			event, suggest(event, slices.Collect(maps.Keys(eventSpecs))), joinWords(slices.Sorted(maps.Keys(eventSpecs))))
	}
	if matched && !s.match {
		return nil, fmt.Errorf("%s events can't be narrowed with \":\"", event)
	}
	if _, err := path.Match(match, ""); err != nil {
		return nil, fmt.Errorf("%q is not a valid pattern", match)
	}
	return h, nil
}

// isCustomEvent reports whether an event is one plugins send each other. A
// dot sets those apart, so that a typo in one of Crush's is caught.
func isCustomEvent(name string) bool { return strings.Contains(name, ".") }

// maxEmits is how many calls of crush.emit can run within each other. Two
// handlers that send the event they are for double the calls with every level,
// so they would never get as far as maxNesting.
const maxEmits = 10

// emitsKey is the key of how many calls of crush.emit a call runs within, an
// int.
type emitsKey struct{}

// emit implements crush.emit(name, fields), which sends an event to every
// plugin, this one included, and returns it as their handlers left it.
func (p *Plugin) emit(L *glua.LState) int {
	name := L.CheckString(1)
	if !isCustomEvent(name) {
		L.ArgError(1, fmt.Sprintf("the name of a plugin's event needs a dot, such as %q", p.name+"."+name))
	}
	fields, err := mapFromLua(L.Get(2))
	if err != nil {
		L.ArgError(2, err.Error())
	}
	emits, _ := contextOf(L).Value(emitsKey{}).(int)
	if emits == maxEmits {
		L.RaiseError("too many calls of crush.emit within each other; a handler must not send an event that leads back to it")
	}
	var after Event
	p.release(L, func(ctx context.Context) {
		after = p.m.Emit(context.WithValue(ctx, emitsKey{}, emits+1), name, "", fields)
	})
	L.Push(toLua(L, after))
	return 1
}
