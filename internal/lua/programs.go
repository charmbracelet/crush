package lua

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/crush/internal/stringext"
	glua "github.com/yuin/gopher-lua"
)

// minProgramTick keeps programs from being woken more often than a screen
// shows a difference.
const minProgramTick = time.Second / 60

// Where a [Program] is shown.
const (
	// ProgramOverlay is a dialog on top of everything else.
	ProgramOverlay = "overlay"
	// ProgramEditor is the place of the editor at the bottom.
	ProgramEditor = "editor"
	// ProgramFull is the whole screen.
	ProgramFull = "full"
)

// programAnchors are the places of the screen that an overlay can sit at.
var programAnchors = []string{"center", "top", "bottom", "left", "right", "top_left", "top_right", "bottom_left", "bottom_right"}

// programModule adds interactive programs, after Bubble Tea:
//
//	local count = crush.ui.run {
//	  title = "Count", count = 0,
//	  update = function(self, msg)
//	    if msg.key == "up" then self.count = self.count + 1 end
//	    if msg.key == "enter" then self:quit(self.count) end
//	  end,
//	  view = function(self) return "Count: " .. self.count end,
//	}
//
// The table is the program's model and becomes self in its functions.
// crush.ui.run waits until the program is over and returns what it quit with,
// nil if the user closed it. crush.ui.open shows it, returns the table at once
// and leaves waiting to its wait method. See [ProgramOptions] for the options
// and [Program.Send] for the messages.
func programModule(p *Plugin, L *glua.LState, crush *glua.LTable) {
	L.SetFuncs(namespace(L, crush, "ui"), map[string]glua.LGFunction{
		"run":       p.runProgram,
		"open":      p.openProgram,
		"textinput": p.newTextField,
	})
}

// ProgramOptions is how a program wants to be shown. They are fields of the
// model, and all but Where take effect when the plugin changes them while the
// program runs.
type ProgramOptions struct {
	Title string
	Where string
	// Anchor is the edge or corner of the screen that an overlay sits at,
	// or "center".
	Anchor string
	// Width and Height are the size of what the program draws, without the
	// frame around it. One without a height is as tall as what it shows,
	// and its view gets the most rows it can have.
	Width, Height ProgramSize
	// Border is whether an overlay or a program that covers the screen has
	// a frame.
	Border bool
	// Help are the keys to show at the bottom.
	Help []ProgramKey
	// Escape means that the escape key goes to the program rather than
	// closing it.
	Escape bool
	// Releases means that the program wants to hear of keys being let go,
	// which not every terminal reports.
	Releases bool

	tick time.Duration // 0 for none
}

// ProgramKey says what a key does in a program.
type ProgramKey struct {
	Key  string
	Does string
}

// ProgramSize is a width or height that a program asks for: a number of
// cells, a share of what there is, or neither if it left that to the UI.
type ProgramSize struct {
	Cells int
	Share float64
}

// Of returns the size in cells if there are available ones, or fallback if
// the program left it open. It is never more than there are nor less than 1.
func (s ProgramSize) Of(available, fallback int) int {
	n := fallback
	switch {
	case s.Cells > 0:
		n = s.Cells
	case s.Share > 0:
		n = int(s.Share * float64(available))
	}
	return max(1, min(n, available))
}

// Program asks the UI to run an interactive program of a plugin. The UI draws
// its view and passes on what the user does. Once Done closes, it takes the
// program off the screen and answers. None of the methods wait for Lua, so a
// program that is slow or stuck does not hold up the UI.
type Program struct {
	p     *Plugin
	model *glua.LTable
	view  *View

	// callInit and callUpdate call those methods of the model.
	callInit, callUpdate *glua.LFunction

	// ctx ends with the program and stops what its code is waiting for.
	ctx    context.Context
	cancel context.CancelFunc
	gone   chan struct{} // closed once the UI has answered

	results []glua.LValue // what it quit with; guarded by the plugin's lock

	mu        sync.Mutex
	options   ProgramOptions
	queue     []programMessage
	begun     bool // init is done
	sized     bool // the size is known; both let messages go out
	visible   bool
	ticking   bool // a tick is queued or being handled
	interval  time.Duration
	stopTicks context.CancelFunc
}

// programMessage is a message on its way to a program's update.
type programMessage struct {
	value any
	// latest names messages of which only the last in a row matters, ""
	// for those that all do.
	latest string
}

// runProgram implements crush.ui.run(program).
func (p *Plugin) runProgram(L *glua.LState) int {
	g := p.startProgram(L)
	// The wait ends early if whoever runs this code gave up on it, and then
	// nobody is left to use the program's result.
	defer g.Close()
	return g.wait(L)
}

// openProgram implements crush.ui.open(program).
func (p *Plugin) openProgram(L *glua.LState) int {
	L.Push(p.startProgram(L).model)
	return 1
}

// startProgram shows the program that the function L runs was called with.
func (p *Plugin) startProgram(L *glua.LState) *Program {
	model := L.CheckTable(1)
	if ctx := L.Context(); ctx != nil {
		switch {
		case ctx.Value(loadingKey{}) != nil:
			L.RaiseError("%s", errLoading.Error())
		case isDrawing(ctx):
			L.RaiseError("%s", errDrawing.Error())
		}
	}
	options, err := readProgramOptions(L, model)
	if err != nil {
		L.ArgError(1, err.Error())
	}
	g := &Program{p: p, model: model, options: options, gone: make(chan struct{})}
	g.ctx, g.cancel = context.WithCancel(p.ctx)
	g.addMethods(L)
	g.callInit, g.callUpdate = g.method(L, "init"), g.method(L, "update")
	g.view = &View{p: p, what: "the view of " + g.name()}
	draw := g.drawing(L)

	if !p.m.opts.Interactive {
		g.Close()
		close(g.gone)
		return g
	}
	untrack := g.view.track()
	p.post("", func(ctx context.Context) {
		g.call(ctx, g.callInit)
		g.begin(draw)
	})
	// The UI looks up who asks, since a key handler that waits for the user may
	// take its time. But the program can outlive that.
	ctx, cancel := context.WithCancel(context.WithoutCancel(cmp.Or(L.Context(), p.ctx)))
	stop := context.AfterFunc(p.ctx, cancel)
	go func() {
		defer cancel()
		defer stop()
		defer close(g.gone)
		defer untrack()
		defer g.Close()
		if _, err := p.m.do(ctx, g); err != nil {
			p.report(g.name(), err)
		}
	}()
	return g
}

// begin lets the program be drawn and get its messages. Until init is done,
// which may wait for something, its state is not complete.
func (g *Program) begin(draw *glua.LFunction) {
	if g.ctx.Err() != nil {
		return
	}
	g.mu.Lock()
	g.begun = true
	g.post()
	g.mu.Unlock()
	_ = g.view.set(draw)
}

// post has all queued messages handled, if they can be. The caller holds mu.
func (g *Program) post() {
	if g.begun && g.sized {
		for range g.queue {
			g.p.post("", g.step)
		}
	}
}

// programField is where a model keeps the program that shows it.
const programField = "__program"

// addMethods gives the model the methods of a program.
func (g *Program) addMethods(L *glua.LState) {
	if ref, ok := g.model.RawGetString(programField).(*glua.LUserData); ok {
		if other, ok := ref.Value.(*Program); ok && other.model == g.model && other.ctx.Err() == nil {
			L.ArgError(1, "the program is already open")
		}
	}
	for name, method := range map[string]glua.LGFunction{
		"send": g.send,
		"quit": g.quit,
		"wait": g.wait,
	} {
		// Those of an earlier run are functions of Go.
		if own := L.GetField(g.model, name); own != glua.LNil {
			if fn, ok := own.(*glua.LFunction); !ok || !fn.IsG {
				L.ArgError(1, fmt.Sprintf("every program has a method called %s; give that field another name", name))
			}
		}
		g.model.RawSetString(name, L.NewFunction(method))
	}
	ref := L.NewUserData()
	ref.Value = g
	g.model.RawSetString(programField, ref)
}

// arguments returns what a method was called with, whether that was
// program:quit(x) or program.quit(x).
func (g *Program) arguments(L *glua.LState) []glua.LValue {
	var args []glua.LValue
	for i := 1; i <= L.GetTop(); i++ {
		if arg := L.Get(i); i > 1 || arg != glua.LValue(g.model) {
			args = append(args, arg)
		}
	}
	return args
}

// send implements program:send(msg), which puts a message of any kind in line
// for update.
func (g *Program) send(L *glua.LState) int {
	args := g.arguments(L)
	if len(args) == 0 || args[0] == glua.LNil {
		L.ArgError(1, "a message expected")
	}
	g.push(programMessage{value: args[0]})
	return 0
}

// quit implements program:quit(...), which closes the program with results.
// The code that calls it carries on to its end, while everything else the
// program was waiting for stops.
func (g *Program) quit(L *glua.LState) int {
	if g.ctx.Err() == nil {
		g.results = g.arguments(L)
	}
	if ctx := L.Context(); ctx != nil {
		if spare, ok := ctx.Value(g).(func() bool); ok {
			spare()
		}
	}
	g.Close()
	return 0
}

// wait implements program:wait(), which returns what the program quit with
// once it is off the screen.
func (g *Program) wait(L *glua.LState) int {
	defer pauseTimeLimit(L.Context())()
	g.p.release(L, func(ctx context.Context) {
		select {
		case <-g.gone:
		case <-ctx.Done():
		}
	})
	if len(g.results) == 0 {
		// Not nothing, which tostring(program:wait()) would trip over.
		L.Push(glua.LNil)
		return 1
	}
	for _, result := range g.results {
		L.Push(result)
	}
	return len(g.results)
}

// method returns a function that calls a method of the model with the model
// and its own arguments. The plugin may replace the method at any time, and
// it may come from a metatable, so it is looked up for every call.
func (g *Program) method(L *glua.LState, name string) *glua.LFunction {
	return L.NewFunction(func(L *glua.LState) int {
		fn := L.GetField(g.model, name)
		if fn == glua.LNil {
			return 0
		}
		L.Insert(fn, 1)
		L.Insert(g.model, 2)
		L.Call(L.GetTop()-1, glua.MultRet)
		return L.GetTop()
	})
}

// drawing returns the function behind the program's view. The view runs after
// all code that may have changed the model, so this is where the options are
// read again.
func (g *Program) drawing(L *glua.LState) *glua.LFunction {
	view := g.method(L, "view")
	return L.NewFunction(func(L *glua.LState) int {
		// A program that cannot be drawn is of no use.
		drawn := false
		defer func() {
			if !drawn {
				g.Close()
			}
		}()
		options, err := readProgramOptions(L, g.model)
		if err != nil {
			L.RaiseError("%s", err.Error())
		}
		g.setOptions(options)
		results := view.GFunction(L)
		if !g.Drawn() {
			// The first drawing decides whether there is anything on the
			// screen at all, so it has to be one.
			if _, err := nodeFromLua(L.Get(1)); err != nil {
				L.RaiseError("%s", err.Error())
			}
		}
		drawn = true
		return results
	})
}

// call runs a method of the program for as long as the program lasts. An
// error ends it.
func (g *Program) call(ctx context.Context, method *glua.LFunction, args ...any) {
	if g.ctx.Err() != nil {
		return
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// quit calls this to spare the code that it was called from.
	spare := context.AfterFunc(g.ctx, cancel)
	defer spare()
	err := g.p.call(context.WithValue(ctx, g, spare), method, func(L *glua.LState) []glua.LValue {
		values := make([]glua.LValue, len(args))
		for i, arg := range args {
			values[i] = toLua(L, arg)
		}
		return values
	}, nil)
	if err != nil {
		g.p.report(g.name(), err)
		g.Close()
	}
}

// name is what error messages call the program.
func (g *Program) name() string {
	if title := g.Options().Title; title != "" {
		return fmt.Sprintf("the program %q", title)
	}
	return "a program"
}

// Plugin returns the name of the plugin whose program it is.
func (g *Program) Plugin() string { return g.p.name }

// View returns what the program looks like.
func (g *Program) View() *View { return g.view }

// Drawn reports whether the view has been drawn yet.
func (g *Program) Drawn() bool {
	g.view.mu.Lock()
	defer g.view.mu.Unlock()
	return g.view.drawn
}

// Options returns how the program wants to be shown now. The UI is asked for
// a new frame when that changes.
func (g *Program) Options() ProgramOptions {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.options
}

func (g *Program) setOptions(options ProgramOptions) {
	g.mu.Lock()
	defer g.mu.Unlock()
	options.Where = g.options.Where
	if reflect.DeepEqual(options, g.options) {
		return
	}
	g.options = options
	g.setTicks()
	g.p.m.redraw()
}

// Done is closed when the program is over, whoever ended it.
func (g *Program) Done() <-chan struct{} { return g.ctx.Done() }

// Close ends the program without a result, even while its code runs.
func (g *Program) Close() { g.cancel() }

// Send passes a message to the program's update, in order. The UI sends:
//
//	{ type = "resize", width, height }     first of all, and on every change
//	{ type = "key", key, text, action }    key is a name like "ctrl+a", text
//	                                       what it types, if anything, and
//	                                       action "press", "repeat" or, if
//	                                       asked for, "release"
//	{ type = "paste", text }
//	{ type = "mouse", action, button, x, y }    action is "press", "release",
//	                                       "drag", "move" or "wheel_up",
//	                                       "_down", "_left", "_right"; x and
//	                                       y count from 1 in the program
//	{ type = "focus", focused }            whether the program gets the keys
//
// Keys and the mouse also have ctrl, alt, shift, meta and super, which are
// true while held. A program that is behind only gets the last of several
// sizes or mouse movements in a row. If it has a tick, { type = "tick" }
// comes every so many seconds, except while the last one is being handled.
func (g *Program) Send(msg Event) {
	latest := ""
	switch action := msg.Text("action"); {
	case msg.Text("type") == "resize":
		latest = "resize"
	case action == "move" || action == "drag":
		latest = action
	}
	g.push(programMessage{value: msg, latest: latest})
}

func (g *Program) push(msg programMessage) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.enqueue(msg)
}

// enqueue is push for callers that hold mu.
func (g *Program) enqueue(msg programMessage) {
	if g.ctx.Err() != nil {
		return
	}
	switch last := len(g.queue) - 1; {
	case msg.latest != "" && last >= 0 && g.queue[last].latest == msg.latest:
		g.queue[last] = msg
		return
	case msg.latest == "resize" && !g.sized:
		// The size goes ahead of what the plugin itself has sent, which has
		// been waiting for it.
		g.sized = true
		g.queue = slices.Insert(g.queue, 0, msg)
		g.post()
		return
	}
	g.queue = append(g.queue, msg)
	if g.begun && g.sized {
		g.p.post("", g.step)
	}
}

// step has the program handle one message. It is posted once for each.
func (g *Program) step(ctx context.Context) {
	g.mu.Lock()
	msg := g.queue[0]
	g.queue = g.queue[1:]
	g.mu.Unlock()
	g.call(ctx, g.callUpdate, msg.value)
	if msg.latest == "tick" {
		g.mu.Lock()
		g.ticking = false
		g.mu.Unlock()
	}
}

// SetVisible says whether the program can be seen. While it can't, it gets no
// ticks.
func (g *Program) SetVisible(visible bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.visible = visible
	g.setTicks()
}

// setTicks starts, stops or changes the program's ticks to match its options.
// Callers hold mu.
func (g *Program) setTicks() {
	interval := g.options.tick
	if !g.visible {
		interval = 0
	}
	if interval == g.interval {
		return
	}
	g.interval = interval
	if g.stopTicks != nil {
		g.stopTicks()
		g.stopTicks = nil
	}
	if interval == 0 {
		return
	}
	ctx, stop := context.WithCancel(g.ctx)
	g.stopTicks = stop
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				g.tick()
			}
		}
	}()
}

// tick sends a tick unless the last one is still being handled. So a program
// that takes longer than its interval neither falls behind nor runs more and
// more of its commands at once.
func (g *Program) tick() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.ticking {
		g.ticking = true
		g.enqueue(programMessage{value: Event{"type": "tick"}, latest: "tick"})
	}
}

// readProgramOptions reads the options among the fields of a model.
func readProgramOptions(L *glua.LState, model *glua.LTable) (ProgramOptions, error) {
	// They may come from a metatable, as for a model that is an object.
	fields := L.NewTable()
	for _, name := range []string{
		"title", "where", "anchor", "width", "height", "border", "help",
		"escape", "releases", "tick", "init", "update", "view",
	} {
		fields.RawSetString(name, L.GetField(model, name))
	}
	s := &spec{table: fields}
	s.fn("init")
	s.fn("update")
	if s.fn("view") == nil && s.err == nil {
		return ProgramOptions{}, errors.New("a program needs a view, a function that returns what to show")
	}
	options := ProgramOptions{
		Title:    plainLine(s.str("title", "")),
		Where:    programChoice(s, "where", []string{ProgramOverlay, ProgramEditor, ProgramFull}),
		Anchor:   programChoice(s, "anchor", programAnchors),
		Width:    programSize(s, "width"),
		Height:   programSize(s, "height"),
		Border:   s.flag("border", true),
		Help:     programHelp(s),
		Escape:   s.flag("escape", false),
		Releases: s.flag("releases", false),
		tick:     programTick(s.num("tick", 0)),
	}
	return options, s.err
}

// programTick turns seconds into the interval of a program's ticks, 0 for
// none.
func programTick(n float64) time.Duration {
	if !(n > 0) { // Also catches what is not a number.
		return 0
	}
	const forever = 1e9
	return max(seconds(min(n, forever)), minProgramTick)
}

// programChoice reads a field that has to be one of the choices, the first if
// it is missing.
func programChoice(s *spec, name string, choices []string) string {
	choice := s.str(name, choices[0])
	if !slices.Contains(choices, choice) && s.err == nil {
		s.err = fmt.Errorf("%s can't be %q%s; it is one of %s", name, choice, suggest(choice, choices), joinWords(choices))
	}
	return choice
}

func programSize(s *spec, name string) ProgramSize {
	switch v := s.get(name).(type) {
	case *glua.LNilType:
		return ProgramSize{}
	case glua.LNumber:
		return ProgramSize{Cells: toCells(float64(v))}
	case glua.LString:
		if percent, ok := strings.CutSuffix(string(v), "%"); ok {
			if n, err := strconv.ParseFloat(percent, 64); err == nil && n > 0 {
				return ProgramSize{Share: min(n, 100) / 100}
			}
		}
	}
	if s.err == nil {
		s.err = fmt.Errorf("%s must be a number of cells or a share of the screen such as \"80%%\"", name)
	}
	return ProgramSize{}
}

// programHelp reads the keys to show, a list of { key, what it does }.
func programHelp(s *spec) []ProgramKey {
	value := s.get("help")
	list, ok := value.(*glua.LTable)
	if !ok {
		if value != glua.LNil {
			s.fail("help", `a list such as { { "enter", "open" } }`, value)
		}
		return nil
	}
	keys := make([]ProgramKey, 0, list.Len())
	for i := 1; i <= list.Len(); i++ {
		pair, err := stringsFromLua(list.RawGetInt(i))
		if (err != nil || len(pair) != 2) && s.err == nil {
			s.err = fmt.Errorf(`help must be a list such as { { "enter", "open" } }, but item %d is not a key and what it does`, i)
		}
		if s.err != nil {
			return nil
		}
		keys = append(keys, ProgramKey{Key: plainLine(pair[0]), Does: plainLine(pair[1])})
	}
	return keys
}

// toCells makes a possible width or height out of any number.
func toCells(n float64) int {
	const most = 10_000 // more than any screen has
	if n > 1 {
		return int(min(n, most))
	}
	return 1 // also for what is not a number
}

// plainLine makes text from a plugin fit to be shown in a single line.
func plainLine(s string) string {
	return strings.NewReplacer("\n", " ", "\t", " ").Replace(stringext.Printable(s))
}
