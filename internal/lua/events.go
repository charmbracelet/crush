package lua

import (
	"context"
	"fmt"
	"maps"
	"path"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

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
	fieldDecider  = "decider"
)

// Denied reports whether a handler called deny or halt.
func (e Event) Denied() bool { return e[fieldDecision] == "deny" || e.Halted() }

// Allowed reports whether a handler called allow, none objected, and nothing
// has changed the event since.
func (e Event) Allowed() bool { return e[fieldDecision] == "allow" && !e.Halted() }

// Halted reports whether a handler called halt.
func (e Event) Halted() bool { return e[fieldHalt] == true }

// Reason is what the handler that denied or halted said.
func (e Event) Reason() string { return e.Text(fieldReason) }

// Decider names the plugin that allowed, denied or halted last.
func (e Event) Decider() string { return e.Text(fieldDecider) }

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

// Texts returns a field that is a list of strings.
func (e Event) Texts(field string) []string {
	list, _ := plain(e[field]).([]any)
	var texts []string
	for _, item := range list {
		if text, ok := item.(string); ok {
			texts = append(texts, text)
		}
	}
	return texts
}

// with returns a copy of the event that has fields set.
func (e Event) with(fields Event) Event {
	all := Event{}
	maps.Copy(all, e)
	maps.Copy(all, fields)
	return all
}

// eventSpec says what an event of Crush's own is like.
type eventSpec struct {
	// match means the event is about something with a name, such as a
	// tool, that handlers can select with "event:name".
	match bool
	// methods are what handlers can call on the event.
	methods []string
	// changes are the fields that whoever fired the event reads back.
	changes map[string]fieldKind
	// failsClosed means that a handler which fails denies the event: nobody
	// knows what it would have said.
	failsClosed bool
}

var eventSpecs = map[string]eventSpec{
	EventStart:         {},
	EventStop:          {},
	EventSessionChange: {},
	EventHTTPRequest: {
		match:   true,
		changes: map[string]fieldKind{"headers": wantTable, "body": wantText},
	},
	EventHTTPResponse: {match: true},

	EventSessionStart:     {},
	EventPreSessionChange: {methods: []string{"deny"}},
	EventSessionEnd:       {},
	EventPrompt: {
		methods: []string{"deny", "note"},
		changes: map[string]fieldKind{"prompt": wantText, "files": wantNames},
	},
	EventTurnStart: {},
	EventRequest: {
		changes: map[string]fieldKind{"system": wantText, "messages": wantList, "tools": wantNames},
	},
	EventMessage: {},
	EventPreToolUse: {
		match:       true,
		methods:     []string{"allow", "deny", "halt", "note"},
		changes:     map[string]fieldKind{"input": wantTable},
		failsClosed: true,
	},
	EventPostToolUse: {
		match:   true,
		methods: []string{"halt", "note"},
		changes: map[string]fieldKind{"output": wantText},
	},
	EventPermissionRequest: {match: true, methods: []string{"allow", "deny"}},
	EventTurnEnd:           {},
	EventPreCompact: {
		methods: []string{"deny"},
		changes: map[string]fieldKind{"instructions": wantText, "summary": wantText},
	},
	EventPostCompact: {},
	EventModelChange: {},
	EventModeChange:  {},
	EventShell: {
		methods:     []string{"deny"},
		changes:     map[string]fieldKind{"command": wantText, "output": wantText, "code": wantNumber},
		failsClosed: true,
	},
}

// same reports whether two versions of an event have the same to say, in all
// that can be changed about it.
func (s eventSpec) same(a, b Event) bool {
	for field := range s.changes {
		if !reflect.DeepEqual(a[field], b[field]) && !reflect.DeepEqual(plain(a[field]), plain(b[field])) {
			return false
		}
	}
	return true
}

// dropAllow returns the event that before became, without the allow it had if
// it says something else now: that was for what the event said then.
func (s eventSpec) dropAllow(before, after Event) Event {
	if after.Allowed() && !s.same(before, after) {
		return after.with(Event{fieldDecision: nil})
	}
	return after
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
	return m.EmitChecked(ctx, event, name, ev, nil)
}

// EmitChecked is Emit for events whose changes can be wrong in ways that only
// the caller knows. A handler that leaves the event so that check returns an
// error counts as failed, and what it changed is lost.
func (m *Manager) EmitChecked(ctx context.Context, event, name string, ev Event, check func(Event) error) Event {
	return m.Ask(ctx, event, name, ev, check).Event
}

// Round is what came of an event that handlers guard something with.
type Round struct {
	Event
	// Changed names the plugins that changed it, in order.
	Changed []string

	m           *Manager
	event, name string
	left        map[*handler]Event // the event as each handler left it
}

// Ask is EmitChecked for when a handler must not be got around by what comes
// after it. [Round.AskAgain] is due once the event will stay as it is.
func (m *Manager) Ask(ctx context.Context, event, name string, ev Event, check func(Event) error) *Round {
	r := &Round{Event: ev, m: m, event: event, name: name, left: make(map[*handler]Event)}
	if m == nil {
		return r
	}
	handlers, done := m.listeners(ctx, event, name)
	defer done()
	for _, h := range handlers {
		h.p.catchUp(ctx)
		after, err := h.run(ctx, r.Event)
		if err == nil && check != nil && !after.Denied() {
			if err = check(after); err != nil {
				after = r.Event
			}
		}
		h.p.report("the "+event+" handler", err)
		before := r.Event
		r.Event, r.left[h] = after, after
		if after.Denied() {
			break
		}
		if !eventSpecs[event].same(before, after) && !slices.Contains(r.Changed, h.p.name) {
			r.Changed = append(r.Changed, h.p.name)
		}
	}
	return r
}

// AskAgain sets the fields that the caller changed since, and shows the event
// to the handlers that know it differently, because of that or of a handler
// after them. Each gets it once, and can only deny or halt by then. It reports
// whether there were any.
func (r *Round) AskAgain(ctx context.Context, changes Event) (asked bool) {
	if r.m == nil || r.Denied() {
		return false
	}
	spec := eventSpecs[r.event]
	r.Event = spec.dropAllow(r.Event, r.with(changes))
	handlers, done := r.m.listeners(ctx, r.event, r.name)
	defer done()
	for _, h := range handlers {
		// Plugins that were loaded again have not been asked at all.
		if left, saw := r.left[h]; saw && spec.same(left, r.Event) {
			continue
		}
		asked = true
		h.p.catchUp(ctx)
		after, err := h.run(ctx, r.Event)
		h.p.report("the "+r.event+" handler", err)
		if after.Denied() {
			r.Event = after
			break
		}
	}
	return asked
}

// catchUp waits until the plugin has got to what was posted to it before, so
// that events reach it in the order they happened, whichever way they come.
func (p *Plugin) catchUp(ctx context.Context) {
	p.mu.Lock()
	started := p.started
	p.mu.Unlock()
	if !started {
		return // posted events wait for the start, which may wait for this one
	}
	done := make(chan struct{})
	p.post("", func(context.Context) { close(done) })
	select {
	case <-done:
	case <-ctx.Done():
	case <-p.ctx.Done():
	}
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

// lastStates are the last events that PostChange handed out, by name.
type lastStates struct {
	mu     sync.Mutex
	events map[string]Event
}

// PostChange is Post for events that say how something is by now, which now
// returns, or nil if that can't be told. They only go out when it is different
// from the last time, and the first call is for how things are to begin with.
// One call follows the other, now included, so the last event is never an old
// state.
func (m *Manager) PostChange(event string, now func() Event) {
	if m == nil {
		return
	}
	m.states.mu.Lock()
	defer m.states.mu.Unlock()
	ev := now()
	if ev == nil {
		return
	}
	last, known := m.states.events[event]
	if m.states.events == nil {
		m.states.events = make(map[string]Event)
	}
	m.states.events[event] = ev
	if known && !maps.Equal(last, ev) {
		m.Post(event, "", ev)
	}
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

// handled is one of Crush's events that a handler runs for, as it was before.
// Events of plugins that the handler sends are part of its work.
type handled struct {
	event  string
	fields Event
}

// verdict is what a handler decided about an event with its methods. Code of
// the plugin may still run when this is read.
type verdict struct {
	allowed atomic.Bool
	// refused counts whatever the handler does after it: fail, leave an event
	// that can't be read back, or never end.
	refused atomic.Pointer[refusal]
}

// refusal is a deny or a halt.
type refusal struct {
	halt   bool
	reason string
}

// run calls the handler with ev and returns ev as it left it. If it failed,
// that is ev as it was, except that it is denied if the handler said so before
// or the event fails closed.
func (h *handler) run(ctx context.Context, ev Event) (Event, error) {
	// The user is not in the session yet that they want to go to, and what
	// plugins put into their own events is up to them.
	if h.event != EventPreSessionChange && !isCustomEvent(h.event) {
		ctx = h.p.m.inSession(ctx, ev.Text("session"))
	}
	if !isCustomEvent(h.event) {
		ctx = context.WithValue(ctx, handledKey{}, &handled{h.event, ev})
	}
	spec := eventSpecs[h.event]
	var said verdict
	var table *glua.LTable
	var read Event
	err := h.p.call(ctx, h.fn, func(L *glua.LState) []glua.LValue {
		table = toLua(L, ev).(*glua.LTable)
		L.SetMetatable(table, eventMethods(L, h, &said))
		return []glua.LValue{table}
	}, func(_ *glua.LState, results []glua.LValue) (err error) {
		if said.refused.Load() == nil {
			err = h.checkReturn(valueAt(results, 0))
		}
		if err == nil {
			read, err = spec.readBack(ev, table)
		}
		return err
	})
	after := ev
	if err == nil {
		after = spec.dropAllow(ev, read)
	}
	no := said.refused.Load()
	if no == nil && err != nil && spec.failsClosed && ctx.Err() == nil {
		no = &refusal{reason: fmt.Sprintf("the %s plugin's handler failed: %v", h.p.name, err)}
	}
	if no != nil {
		return after.with(Event{fieldDecision: "deny", fieldHalt: no.halt, fieldReason: no.reason, fieldDecider: h.p.name}), err
	}
	if err == nil && said.allowed.Load() {
		after = after.with(Event{fieldDecision: "allow", fieldDecider: h.p.name})
	}
	return after, err
}

// checkReturn finds the handlers that return what they decide, as they would
// in other programs. Here that would go unnoticed. What one of our functions
// returned is something else, as in "return crush.sh(...)".
func (h *handler) checkReturn(value glua.LValue) error {
	table, isTable := value.(*glua.LTable)
	if !slices.Contains(eventSpecs[h.event].methods, "deny") || value != glua.LFalse && (!isTable || table == h.p.returned) {
		return nil
	}
	what := "false"
	if isTable {
		what = "a table"
	}
	return fmt.Errorf("it returned %s, which decides nothing; call ev:deny(reason) instead", what)
}

// eventMethods returns the metatable that gives an event its methods, and
// that catches misspelled fields. What the methods decide goes to said.
func eventMethods(L *glua.LState, h *handler, said *verdict) *glua.LTable {
	event, available := h.event, eventSpecs[h.event].methods
	refuse := func(halt bool) glua.LGFunction {
		return func(L *glua.LState) int {
			no := refusal{halt: halt}
			if before := said.refused.Load(); before != nil {
				no.halt, no.reason = halt || before.halt, before.reason
			}
			// It is a no even if the arguments are wrong, as in ev.deny("why").
			said.refused.Store(&no)
			L.CheckTable(1)
			if reason := L.OptString(2, ""); reason != "" {
				said.refused.Store(&refusal{halt: no.halt, reason: reason})
			}
			return 0
		}
	}
	methods := map[string]glua.LGFunction{
		"allow": func(L *glua.LState) int {
			L.CheckTable(1)
			said.allowed.Store(true)
			return 0
		},
		"deny": refuse(false),
		"halt": refuse(true),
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
	if isCustomEvent(event) {
		return meta
	}
	// Lua only asks here about fields the event does not have yet.
	meta.RawSetString("__newindex", L.NewFunction(func(L *glua.LState) int {
		changes := eventSpecs[event].changes
		if name := keyString(L.Get(2)); changes[name] == "" {
			can := "nothing on them can be changed"
			if len(changes) > 0 {
				can = "what can be changed is " + joinWords(slices.Sorted(maps.Keys(changes)))
			}
			L.RaiseError("%s events have no field %q; %s", event, name, can)
		}
		L.CheckTable(1).RawSet(L.Get(2), L.Get(3))
		return 0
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
