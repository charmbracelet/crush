package lua

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	glua "github.com/yuin/gopher-lua"
)

const (
	// toolTimeout is how long a tool may run if it does not say, as for
	// the custom tools of the config.
	toolTimeout = 60 * time.Second

	// maxToolTimeout keeps a number like math.huge a time.
	maxToolTimeout = 24 * time.Hour
)

// toolAgents are the IDs of the agents a tool can be for, as the config has
// them. Subagents are the task agent.
var toolAgents = []string{"coder", "plan", "task"}

var (
	// toolName is what every provider accepts as the name of a tool.
	toolName = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_-]{0,63}$`)

	// ToolPlaceholder is where a tool's title or summary shows the value of
	// a parameter.
	ToolPlaceholder = regexp.MustCompile(`\{([a-zA-Z0-9_.-]+)\}`)
)

// Tool is a tool for the model that a plugin registered with crush.tool.
type Tool struct {
	registration
	Name string
	// Description and Schema, the input as a JSON Schema, are for the
	// model. They are "" and nil in a replacement that leaves them to the
	// tool it takes the place of.
	Description string
	Schema      map[string]any
	// Title and Summary say how a call reads in the chat, "" for the usual
	// way. See [ToolPlaceholder].
	Title, Summary string
	// Agents are the IDs of the agents that get the tool. A replacement only
	// counts for those of them that had the original, or for all that had it if
	// this is nil.
	Agents []string
	// Replace means that the tool takes the place of the one with its name.
	Replace bool

	run      *glua.LFunction
	timeout  time.Duration
	ask      bool
	asks     *glua.LFunction // decides instead of ask, if set
	rejected sync.Once
}

// ToolSwitch is a plugin's wish that the coder is offered a tool or not.
type ToolSwitch struct {
	registration
	Name string
	On   bool
}

// registration is something of a plugin's that the rest of Crush can turn
// down.
type registration struct {
	p      *Plugin
	what   string // names it in error messages
	remove func()
}

// Plugin returns the name of the plugin that registered it.
func (r *registration) Plugin() string { return r.p.name }

// Reject takes the registration back and tells the user why. It does not
// wait for the plugin.
func (r *registration) Reject(reason error) {
	go func() {
		// The plugin may be in the middle of registering it.
		if r.p.lock.closeOr(r.p.ctx) != nil {
			return
		}
		remove := r.remove
		r.p.lock.open()
		remove()
		r.p.report(r.what, reason)
	}()
}

// Reject is [registration.Reject], except that a replacement stays: what it is
// for may still come, and must not be there without it.
func (t *Tool) Reject(reason error) {
	if !t.Replace {
		t.registration.Reject(reason)
		return
	}
	t.rejected.Do(func() { go t.p.report(t.what, reason) })
}

// Conflict says why the tool can't be what it was registered as, next to those
// that are known by name.
func (t *Tool) Conflict(known []string) error {
	exists := slices.Contains(known, t.Name) || strings.HasPrefix(t.Name, "mcp_")
	switch {
	case t.Replace && !exists:
		return NoSuchTool(t.Name, known)
	case !t.Replace && exists:
		return errors.New("the name is taken; set replace = true to take its place")
	}
	return nil
}

// NoSuchTool says that known does not have a tool of the given name.
func NoSuchTool(name string, known []string) error {
	return fmt.Errorf("there is no tool %q%s", name, suggest(name, known))
}

// Tools returns the tools plugins registered, oldest first. Those that replace
// others come after the rest, as the plugin that has the original may have been
// loaded later.
func (m *Manager) Tools() []*Tool {
	if m == nil {
		return nil
	}
	added, replacing := m.tools.all(), []*Tool(nil)
	added = slices.DeleteFunc(added, func(t *Tool) bool {
		if t.Replace {
			replacing = append(replacing, t)
		}
		return t.Replace
	})
	return append(added, replacing...)
}

// Tool returns the tool plugins registered under a name last, or nil.
func (m *Manager) Tool(name string) *Tool {
	for _, t := range slices.Backward(m.Tools()) {
		if t.Name == name {
			return t
		}
	}
	return nil
}

// LostTools names the tools that plugins meant to take the place of but failed
// to, be it because of a mistake there or anywhere else in their file. An agent
// must not get the original then, which may be what the plugin was to guard.
func (m *Manager) LostTools() []string {
	var names []string
	for _, p := range m.all() {
		names = append(names, p.lostTools()...)
	}
	return names
}

func (p *Plugin) lostTools() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.lost)
}

// replacedTools names the tools that the plugin takes the place of, or failed
// to.
func (p *Plugin) replacedTools() []string {
	names := p.lostTools()
	for _, t := range p.m.tools.all() {
		if t.p == p && t.Replace {
			names = append(names, t.Name)
		}
	}
	return names
}

// setLost says whether a tool is one of the plugin's [Manager.LostTools].
func (p *Plugin) setLost(name string, lost bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.lost = slices.DeleteFunc(p.lost, func(other string) bool { return other == name })
	if lost {
		p.lost = append(p.lost, name)
	}
}

// Current returns the tool as its plugin has it now, which after a reload is
// another one, or nil if the plugin no longer has it, or only for others. The
// plugin keeps running until done is called, even if it is unloaded.
func (t *Tool) Current(ctx context.Context) (current *Tool, done func()) {
	if t.hold() {
		return t, t.p.letGo
	}
	t.p.m.Settle(ctx)
	for _, other := range slices.Backward(t.p.m.Tools()) {
		if other.Name == t.Name && other.p.name == t.p.name && slices.Equal(other.Agents, t.Agents) && other.hold() {
			return other, other.p.letGo
		}
	}
	return nil, func() {}
}

// hold is [Plugin.hold] for a plugin that is not unloaded.
func (t *Tool) hold() (held bool) {
	t.p.whileLoaded(func() {
		t.p.held++
		held = true
	})
	return held
}

// ToolSwitches returns which tools plugins turned on and off, oldest first.
// The last one of a name counts.
func (m *Manager) ToolSwitches() []*ToolSwitch {
	if m == nil {
		return nil
	}
	return m.toolSwitches.all()
}

type (
	// ListTools asks the host for every tool that an agent has or could have:
	// the [Caller], or else the main agent. The result is a []ToolInfo.
	ListTools struct{}

	// ToolInfo describes a tool to plugins.
	ToolInfo struct {
		Name        string
		Description string
		// Schema is the input as a JSON Schema, as crush.tool takes it.
		Schema map[string]any
		// Enabled means that the agent is offered the tool.
		Enabled bool
		// Plugin is the Lua plugin the tool is from, if any.
		Plugin string
	}

	// CallTool asks the host to run one of those tools as the model would. The
	// result is a [ToolOutput]. When a tool of a plugin makes the call, the
	// context is that of its own call.
	CallTool struct {
		Name  string
		Input map[string]any
	}

	// ToolOutput is what a tool returned to the plugin that called it.
	ToolOutput struct {
		Text string
		// Data is what the tool recorded about the call besides, if
		// anything.
		Data any
		// Failed means that Text says what went wrong.
		Failed bool
	}
)

// Toolbox is the part of the agent that answers [ListTools] and [CallTool].
type Toolbox interface {
	ListTools(ctx context.Context) ([]ToolInfo, error)
	CallTool(ctx context.Context, call CallTool) (ToolOutput, error)
}

// ResultData returns what a tool attached to its result, which has it in its
// metadata: the data of a plugin's tool, or all of it for any other. Crush keeps
// what hooks did there too, but that is not the tool's.
func ResultData(metadata string) any {
	var fields map[string]any
	if json.Unmarshal([]byte(metadata), &fields) != nil {
		return nil
	}
	if data, ok := fields["data"]; ok {
		return data
	}
	delete(fields, "hook")
	if len(fields) == 0 {
		return nil
	}
	return fields
}

// toolsModule adds tools for the model, crush.tool, and what a plugin can do
// with all of them, crush.tools.
func toolsModule(p *Plugin, L *glua.LState, crush *glua.LTable) {
	crush.RawSetString("tool", L.NewFunction(p.tool))
	// What this plugin turned on and off, to take back when it does the
	// opposite.
	switches := map[string]*ToolSwitch{}
	L.SetFuncs(namespace(L, crush, "tools"), map[string]glua.LGFunction{
		"list":    p.listTools,
		"call":    p.callTool,
		"enable":  func(L *glua.LState) int { return p.switchTools(L, switches, true) },
		"disable": func(L *glua.LState) int { return p.switchTools(L, switches, false) },
	})
}

// tool implements crush.tool(name, spec), which gives the model a tool:
//
//	crush.tool("weather", {
//	  description = "Looks up the weather",
//	  params = { city = "The city", ["days?"] = { "integer", "How many" } },
//	  run = function(input, call) return "Sunny in " .. input.city end,
//	})
func (p *Plugin) tool(L *glua.LState) int {
	name, table := L.CheckString(1), L.CheckTable(2)
	if !toolName.MatchString(name) {
		L.ArgError(1, fmt.Sprintf("%q can't be a tool's name, which is letters, digits, _ and -, at most 64 of them, and starts with a letter or _", name))
	}
	t, view, err := newTool(p, L, name, table)
	p.setLost(name, err != nil && glua.LVAsBool(table.RawGetString("replace")))
	if err != nil {
		p.m.notifyChanged()
		L.ArgError(2, name+": "+err.Error())
	}
	removers := []func(){register(p, &p.m.tools, t)}
	if view != nil {
		removers = append(removers, p.drawTool(name, view))
	}
	t.remove = p.keep(func() {
		for _, remove := range removers {
			remove()
		}
	})
	L.Push(p.newHandle(L, t.remove, nil))
	return 1
}

func newTool(p *Plugin, L *glua.LState, name string, table *glua.LTable) (t *Tool, view *glua.LFunction, err error) {
	s := spec{table: table}
	t = &Tool{
		registration: registration{p: p, what: fmt.Sprintf("the %q tool", name)},
		Name:         name,
		Description:  strings.TrimSpace(s.str("description", "")),
		Title:        s.str("title", ""),
		Summary:      s.str("summary", ""),
		Replace:      s.flag("replace", false),
		run:          s.fn("run"),
	}
	view = s.fn("view")
	timeout := s.num("timeout", toolTimeout.Seconds())
	params, schema, agents, permission := s.get("params"), s.get("schema"), s.get("agents"), s.get("permission")
	if err := s.done(); err != nil {
		return nil, nil, err
	}

	switch {
	case strings.HasPrefix(name, "mcp_") && !t.Replace:
		return nil, nil, errors.New("names that start with mcp_ are for the tools of MCP servers")
	case t.run == nil:
		return nil, nil, errors.New("run is missing, the function that does what the tool is for")
	case t.Description == "" && !t.Replace:
		return nil, nil, errors.New("description is missing, which tells the model what the tool does and when to use it")
	case timeout <= 0 || math.IsNaN(timeout):
		return nil, nil, errors.New("timeout must be more than 0 seconds")
	case params != glua.LNil && schema != glua.LNil:
		return nil, nil, errors.New("params is short for schema, so give one of them")
	}
	t.timeout = seconds(min(timeout, maxToolTimeout.Seconds()))

	switch {
	case params != glua.LNil:
		t.Schema, err = paramsSchema(L, params)
	case schema != glua.LNil:
		t.Schema, err = schemaFromLua(schema)
	case !t.Replace:
		t.Schema = map[string]any{"type": "object", "properties": map[string]any{}}
	}
	if err != nil {
		return nil, nil, err
	}
	if t.Schema != nil {
		names := slices.Sorted(maps.Keys(t.Schema["properties"].(map[string]any)))
		for _, m := range ToolPlaceholder.FindAllStringSubmatch(t.Title+t.Summary, -1) {
			if !slices.Contains(names, m[1]) {
				return nil, nil, fmt.Errorf("the title or summary shows {%s}, but there is no such parameter%s", m[1], suggest(m[1], names))
			}
		}
	}

	if agents != glua.LNil {
		names, err := stringsFromLua(agents)
		if err != nil {
			return nil, nil, at("agents", err)
		}
		for _, name := range names {
			if !slices.Contains(toolAgents, name) {
				return nil, nil, fmt.Errorf("there is no agent %q%s; the agents are %s", name, suggest(name, toolAgents), joinWords(toolAgents))
			}
		}
		// An empty list is not the same as none: nobody gets the tool until
		// crush.tools.enable gives it to the coder.
		t.Agents = append([]string{}, names...)
	} else if !t.Replace {
		t.Agents = []string{"coder"}
	}

	return t, view, t.readPermission(permission)
}

// readPermission reads who asks the user before a call. That is Crush unless
// the plugin says otherwise. A replacement has to say: most only add to the
// original, which asks by itself, so that asking here too would be one time
// too many. But one that does the work itself must not run unasked just
// because its author did not think of it.
func (t *Tool) readPermission(value glua.LValue) error {
	switch v := value.(type) {
	case *glua.LFunction:
		t.asks = v
		return nil
	case *glua.LNilType:
		if t.Replace {
			return errors.New(`permission is missing, which a replacement needs: "original" if run calls the tool it replaces, which asks the user by itself, or else "ask", "allow" or a function that decides`)
		}
		t.ask = true
		return nil
	case glua.LString:
		switch {
		case v == "ask":
			t.ask = true
			return nil
		case v == "allow", v == "original" && t.Replace:
			return nil
		case v == "original":
			return errors.New(`permission = "original" is for tools with replace = true`)
		}
	}
	if t.Replace {
		return errors.New(`permission must be "original", "ask", "allow" or a function that decides`)
	}
	return errors.New(`permission must be "ask", "allow" or a function that decides`)
}

// Asks reports whether to ask the user before a call in a session, and with
// which words, "" for the usual ones.
func (t *Tool) Asks(ctx context.Context, session string, input map[string]any) (ask bool, question string, err error) {
	if t.asks == nil {
		return t.ask, "", nil
	}
	err = t.p.call(t.p.m.inSession(ctx, session), t.asks, func(L *glua.LState) []glua.LValue {
		return []glua.LValue{toLua(L, input)}
	}, func(_ *glua.LState, results []glua.LValue) error {
		switch v := valueAt(results, 0).(type) {
		case *glua.LNilType:
		case glua.LBool:
			ask = bool(v)
		case glua.LString:
			ask, question = true, string(v)
		default:
			return fmt.Errorf("permission must return true, false or a question for the user, not %s", describe(v))
		}
		return nil
	})
	t.p.report(t.what, err)
	return ask, question, err
}

// ToolCall is one call of a [Tool].
type ToolCall struct {
	ID      string
	Session string
	Input   map[string]any
	// Progress shows a text as the call's output while it runs.
	Progress func(text string)
}

// ToolResult is what a [Tool] returned.
type ToolResult struct {
	// Text is for the model.
	Text string
	// Data is for whoever draws the call, or made it, as JSON. It is nil if
	// there is none.
	Data json.RawMessage
	// Failed means that Text says what went wrong.
	Failed bool
	// Stop ends the agent's turn.
	Stop bool
	// Image is a picture for the model, if any.
	Image *ToolImage
}

// ToolImage is a picture, either in a file or as data.
type ToolImage struct {
	Path string
	Data []byte
	// Type is the MIME type, "" if the plugin did not say.
	Type string
}

// Run carries out a call. The error says how the plugin failed. If that is
// its own fault, the user hears of it too.
func (t *Tool) Run(ctx context.Context, call ToolCall) (ToolResult, error) {
	ctx, cancel := context.WithCancelCause(t.p.m.inSession(ctx, call.Session))
	defer cancel(nil)
	limit := &timeLimit{
		limit: t.timeout,
		timer: time.AfterFunc(t.timeout, func() { cancel(context.DeadlineExceeded) }),
	}
	defer limit.timer.Stop()

	var result ToolResult
	err := t.p.call(context.WithValue(ctx, timeLimitKey{}, limit), t.run, func(L *glua.LState) []glua.LValue {
		about := L.NewTable()
		about.RawSetString("id", glua.LString(call.ID))
		about.RawSetString("name", glua.LString(t.Name))
		about.RawSetString("session", glua.LString(call.Session))
		about.RawSetString("cwd", glua.LString(t.p.m.opts.WorkingDir))
		about.RawSetString("progress", L.NewFunction(func(L *glua.LState) int {
			L.CheckTable(1)
			call.Progress(L.ToStringMeta(L.CheckAny(2)).String())
			return 0
		}))
		return []glua.LValue{toLua(L, call.Input), about}
	}, func(L *glua.LState, results []glua.LValue) error {
		var err error
		result, err = toolResult(L, results)
		return err
	})
	if errors.Is(err, context.DeadlineExceeded) {
		return result, fmt.Errorf("it timed out after %s", t.timeout)
	}
	t.p.report(t.what, err)
	return result, err
}

// toolResult reads what run returned: text and data, a table with those and
// more, or nil and what went wrong, as crush.tools.call returns it.
func toolResult(L *glua.LState, results []glua.LValue) (result ToolResult, err error) {
	var data, image glua.LValue
	switch v := valueAt(results, 0).(type) {
	case *glua.LNilType:
		result.Text, result.Failed = textOf(valueAt(results, 1))
		return result, nil
	case glua.LString, glua.LNumber:
		result.Text, _ = textOf(v)
		data, image = valueAt(results, 1), glua.LNil
	case *glua.LTable:
		s := spec{table: named(L, v, "text", "data")}
		text := s.get("text")
		data, image = s.get("data"), s.get("image")
		result.Failed, result.Stop = s.flag("error", false), s.flag("stop", false)
		var ok bool
		if result.Text, ok = textOf(text); !ok && text != glua.LNil {
			s.fail("text", "a string", text)
		}
		if err := s.done(); err != nil {
			return result, fmt.Errorf("run returned a table that is not a result: %w", err)
		}
	default:
		return result, fmt.Errorf("run must return text or a table with text, not %s", describe(v))
	}
	if data != glua.LNil {
		value, err := fromLua(data)
		if err == nil {
			result.Data, err = json.Marshal(value)
		}
		if err != nil {
			return result, fmt.Errorf("the data that run returned: %w", err)
		}
	}
	result.Image, err = toolImage(L, image)
	return result, err
}

func toolImage(L *glua.LState, value glua.LValue) (*ToolImage, error) {
	switch v := value.(type) {
	case *glua.LNilType:
		return nil, nil
	case glua.LString:
		return &ToolImage{Path: string(v)}, nil
	case *glua.LTable:
		s := spec{table: named(L, v, "data", "type")}
		data, kind := s.str("data", ""), s.str("type", "")
		if err := s.done(); err != nil {
			return nil, fmt.Errorf("the image that run returned: %w", err)
		}
		return &ToolImage{Data: []byte(data), Type: kind}, nil
	}
	return nil, fmt.Errorf("image must be a path or { data, type }, not %s", describe(value))
}

// textOf returns the text of a string or a number, and whether value is one.
func textOf(value glua.LValue) (string, bool) {
	switch value.(type) {
	case glua.LString, glua.LNumber:
		return value.String(), true
	}
	return "", false
}

// valueAt returns the i-th of the values a function returned.
func valueAt(values []glua.LValue, i int) glua.LValue {
	if i < len(values) {
		return values[i]
	}
	return glua.LNil
}

type timeLimitKey struct{} // *timeLimit of a tool's call

// timeLimit ends a call of a tool that takes too long.
type timeLimit struct {
	limit time.Duration

	mu    sync.Mutex
	timer *time.Timer
	waits int // how many things the call waits for that don't count
}

// pauseTimeLimit stops the clock for the tool whose call ctx belongs to, if
// any, while it waits for the user or for another tool, which has a limit of
// its own. The clock starts over when the returned function is called.
func pauseTimeLimit(ctx context.Context) (resume func()) {
	if ctx == nil {
		return func() {}
	}
	l, ok := ctx.Value(timeLimitKey{}).(*timeLimit)
	if !ok {
		return func() {}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.waits++
	l.timer.Stop()
	return func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		if l.waits--; l.waits == 0 {
			l.timer.Reset(l.limit)
		}
	}
}

type callerKey struct{}

// WithCaller returns the context for a call of a plugin's tool that says who
// makes it, in whatever form the [Host] has that.
func WithCaller(ctx context.Context, caller any) context.Context {
	return context.WithValue(ctx, callerKey{}, caller)
}

// Caller returns what [WithCaller] was given for the call that ctx belongs to,
// or nil. What the call spawns belongs to it, too.
func Caller(ctx context.Context) any { return ctx.Value(callerKey{}) }

// askTools is askHost for requests about the tools. While plugins are being
// loaded or unloaded, a tool may be without the one that guards it by taking its
// place, so it waits for that to be over.
func (p *Plugin) askTools(L *glua.LState, request any) (any, error) {
	return p.ask(L, func(ctx context.Context, request any) (any, error) {
		p.m.Settle(ctx)
		return p.m.doHost(ctx, request)
	}, request)
}

// listTools implements crush.tools.list, which returns { name, description,
// schema, enabled, plugin } for every tool that [ListTools] is about.
func (p *Plugin) listTools(L *glua.LState) int {
	answer, err := p.askTools(L, ListTools{})
	if err != nil {
		return pushFailure(L, err)
	}
	infos, _ := answer.([]ToolInfo)
	list := make([]map[string]any, len(infos))
	for i, info := range infos {
		list[i] = map[string]any{"name": info.Name, "description": info.Description, "schema": info.Schema, "enabled": info.Enabled}
		if info.Plugin != "" {
			list[i]["plugin"] = info.Plugin
		}
	}
	L.Push(toLua(L, list))
	return 1
}

// callTool implements crush.tools.call(name, input), which runs any of those
// tools and returns its text and data, or nil and what went wrong. A tool that
// replaces another reaches the original under its own name.
func (p *Plugin) callTool(L *glua.LState) int {
	name := L.CheckString(1)
	input, err := mapFromLua(L.Get(2))
	if err != nil {
		L.ArgError(2, err.Error())
	}
	defer pauseTimeLimit(L.Context())()
	answer, err := p.askTools(L, CallTool{Name: name, Input: input})
	if err != nil {
		return pushFailure(L, err)
	}
	out, _ := answer.(ToolOutput)
	if out.Failed {
		return pushFailure(L, errors.New(out.Text))
	}
	L.Push(glua.LString(out.Text))
	L.Push(toLua(L, out.Data))
	return 2
}

// switchTools implements crush.tools.enable(name) and crush.tools.disable,
// which change what the coder is offered for as long as the plugin runs. name
// may be a list.
func (p *Plugin) switchTools(L *glua.LState, switches map[string]*ToolSwitch, on bool) int {
	names, err := stringsFromLua(L.CheckAny(1))
	if err != nil {
		L.ArgError(1, err.Error())
	}
	what := "crush.tools.disable"
	if on {
		what = "crush.tools.enable"
	}
	for _, name := range names {
		s := &ToolSwitch{registration: registration{p: p, what: what}, Name: name, On: on}
		s.remove = p.keep(register(p, &p.m.toolSwitches, s))
		if old := switches[name]; old != nil {
			old.remove()
		}
		switches[name] = s
	}
	return 0
}
