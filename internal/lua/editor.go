package lua

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync/atomic"
	"time"
	"unicode"

	glua "github.com/yuin/gopher-lua"
)

const (
	// keyGrace is how long a key handler that ran out of time has to stop.
	keyGrace = 50 * time.Millisecond

	// maxKeyDelay is how long a handler can hold up typing, key after key,
	// before it gets no more of them. That is as long as the UI waits for
	// three keys. A key that had to wait in line leaves less time, which a
	// good handler can miss when the machine is busy, so it counts for less.
	maxKeyDelay = 700 * time.Millisecond

	// completeTimeout bounds one search for completions, so a command that
	// hangs doesn't leave the popup loading for good.
	completeTimeout = 30 * time.Second

	// maxCompletions is how many items of a search count. The popup looks
	// through them for every key, and the user only sees a few.
	maxCompletions = 10_000

	// maxCompletionText is how much of an item's texts can be shown at
	// most, in bytes.
	maxCompletionText = 1000
)

var (
	errSlowKey = errors.New("it held up typing and was stopped; use crush.spawn for what takes time")

	errStuckKey = errors.New("it keeps holding up typing, so it gets no more keys until you load the plugin again in Plugins")
)

// Requests to the UI about the editor, the input the user types prompts in.
type (
	// EditorRead asks what is in the editor. The result is an
	// [EditorState].
	EditorRead struct{}
	// EditorSet replaces the text and puts the cursor behind it.
	EditorSet struct{ Text string }
	// EditorInsert puts text at the cursor, in place of what is selected.
	EditorInsert struct{ Text string }
	// EditorMove puts the cursor somewhere, see [EditorState]. A place
	// that isn't there means the closest one.
	EditorMove struct{ Line, Column int }
	// EditorSubmit does what enter does.
	EditorSubmit struct{}
	// EditorAttach attaches the file at an absolute path.
	EditorAttach struct{ Path string }
	// EditorFocus gives the editor the keyboard, or the chat.
	EditorFocus struct{ Focus bool }
)

// EditorState is the answer to [EditorRead].
type EditorState struct {
	// Text is what the user typed, with the "!" of a shell command.
	Text string
	// Line and Column are where the cursor is, from 1. Columns count
	// bytes, as Lua's string functions do.
	Line, Column int
}

// CursorStyle is a shape of the cursor.
type CursorStyle string

// Values of [CursorStyle].
const (
	CursorBlock     CursorStyle = "block"
	CursorBar       CursorStyle = "bar"
	CursorUnderline CursorStyle = "underline"
)

// Highlight is a text that has a look of its own wherever it is in the
// editor.
type Highlight struct {
	Text string
	// Style are options of a text node, such as bold.
	Style map[string]any
	// Colors are the colors of its characters in turn, starting over when
	// they run out.
	Colors []string
}

// Completion is something a [Completer] offers.
type Completion struct {
	Label  string
	Detail string
	// Insert takes the place of what the user typed, trigger included.
	Insert string
	// Attach is a file to attach as well, "" for none.
	Attach string
}

// editorParts is what plugins added to the editor.
type editorParts struct {
	keys       registry[*keyHandler]
	prompts    registry[*View]
	cursors    registry[CursorStyle]
	highlights registry[*highlighter]
	completers registry[*Completer]
}

// latest returns what was registered last, or nothing.
func latest[T any](r *registry[T]) (value T) {
	if all := r.all(); len(all) > 0 {
		value = all[len(all)-1]
	}
	return value
}

// keyHandler is a function a plugin gave to crush.editor.on_key.
type keyHandler struct {
	p  *Plugin
	fn *glua.LFunction
	// delay is how long it held up typing since it last answered in time, a
	// [time.Duration].
	delay atomic.Int64
}

// keyHandlers returns the ones that get the keys pressed in the editor.
func (m *Manager) keyHandlers() []*keyHandler {
	return slices.DeleteFunc(m.editor.keys.all(), func(h *keyHandler) bool { return h.delay.Load() >= int64(maxKeyDelay) })
}

// HandlesKeys reports whether a plugin wants to see the keys pressed in the
// editor.
func (m *Manager) HandlesKeys() bool {
	return m != nil && len(m.keyHandlers()) > 0
}

// EditorKey shows plugins a key pressed in the editor, one after another, and
// reports whether one of them handled it. ctx bounds how long they may take;
// the answer comes then at the latest, whatever they do.
func (m *Manager) EditorKey(ctx context.Context, key, text string) bool {
	if m == nil {
		return false
	}
	answer := make(chan bool, 1)
	go func() { answer <- m.askKeyHandlers(ctx, key, text) }()
	select {
	case handled := <-answer:
		return handled
	case <-ctx.Done():
	}
	// Lua stops by itself now. Wait for it, as the last thing it did may
	// have been to handle the key.
	select {
	case handled := <-answer:
		return handled
	case <-time.After(keyGrace):
		return false
	}
}

func (m *Manager) askKeyHandlers(ctx context.Context, key, text string) bool {
	for _, h := range m.keyHandlers() {
		handled, start := false, time.Now()
		err := h.p.call(ctx, h.fn, func(*glua.LState) []glua.LValue {
			return []glua.LValue{glua.LString(key), glua.LString(text)}
		}, func(_ *glua.LState, results []glua.LValue) error {
			handled = len(results) > 0 && glua.LVAsBool(results[0])
			return nil
		})
		if !errors.Is(err, context.DeadlineExceeded) {
			h.delay.Store(0)
		} else if err = errSlowKey; h.delay.Add(int64(time.Since(start))) >= int64(maxKeyDelay) {
			err = errStuckKey
		}
		h.p.report("the key handler", err)
		if handled || ctx.Err() != nil {
			return handled
		}
	}
	return false
}

// EditorPrompt returns what a plugin wants to show in place of the marker at
// the left of the editor, or nil.
func (m *Manager) EditorPrompt() *View {
	if m == nil {
		return nil
	}
	return latest(&m.editor.prompts)
}

// EditorCursor returns the shape a plugin gave the cursor, or "".
func (m *Manager) EditorCursor() CursorStyle {
	if m == nil {
		return ""
	}
	return latest(&m.editor.cursors)
}

// EditorHighlights returns the texts that plugins highlight in the editor.
func (m *Manager) EditorHighlights() []Highlight {
	if m == nil {
		return nil
	}
	var all []Highlight
	for _, h := range m.editor.highlights.all() {
		all = append(all, *h.look.Load()...)
	}
	return all
}

// Completer completes what the user types after its trigger.
type Completer struct {
	// Search means that it finds what matches by itself: what it returns
	// for a query is shown as it is, not filtered by the query again.
	Search bool

	p       *Plugin
	trigger string
	fn      *glua.LFunction
	// turn lets one search run at a time. A plugin that keeps what it
	// found then doesn't start over for every key typed meanwhile.
	turn gate
}

// Completers returns what completes the text after trigger.
func (m *Manager) Completers(trigger string) []*Completer {
	if m == nil {
		return nil
	}
	return slices.DeleteFunc(m.editor.completers.all(), func(c *Completer) bool { return c.trigger != trigger })
}

// Complete returns what the plugin offers for query. It waits for an earlier
// search to end, which ctx can give up on, but a search that has begun runs
// to its end: what it finds may serve the next one. A failure is reported.
func (c *Completer) Complete(ctx context.Context, query string) []Completion {
	if c.turn.closeOr(ctx) != nil {
		return nil
	}
	defer c.turn.open()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), completeTimeout)
	defer cancel()
	var found []Completion
	err := c.p.call(ctx, c.fn, func(*glua.LState) []glua.LValue {
		return []glua.LValue{glua.LString(query)}
	}, func(_ *glua.LState, results []glua.LValue) error {
		if len(results) == 0 {
			return nil
		}
		var err error
		found, err = c.read(results[0])
		return err
	})
	c.p.report(fmt.Sprintf("the completion of %q", c.trigger), err)
	return found
}

// insertion returns what an item puts into the text unless it says so itself:
// the trigger and its label, which may start with the trigger already.
func (c *Completer) insertion(label string) string {
	if strings.HasPrefix(label, c.trigger) {
		return label
	}
	return c.trigger + label
}

// read reads what the plugin's function returned: a list of strings or of
// tables with label, detail, insert and attach.
func (c *Completer) read(value glua.LValue) ([]Completion, error) {
	if value == glua.LNil {
		return nil, nil
	}
	list, ok := value.(*glua.LTable)
	if !ok {
		return nil, fmt.Errorf("it must return a list, not %s", describe(value))
	}
	clip := func(s string) string { return s[:min(len(s), maxCompletionText)] }
	count := min(list.Len(), maxCompletions)
	found := make([]Completion, 0, count)
	for i := 1; i <= count; i++ {
		switch item := list.RawGetInt(i).(type) {
		case glua.LString:
			found = append(found, Completion{Label: clip(string(item)), Insert: c.insertion(string(item))})
		case *glua.LTable:
			s := spec{table: item}
			label := s.str("label", "")
			completion := Completion{
				Label:  clip(label),
				Detail: clip(s.str("detail", "")),
				Insert: s.str("insert", c.insertion(label)),
				Attach: c.p.projectPath(s.str("attach", "")),
			}
			if err := s.done(); err != nil {
				return nil, at(fmt.Sprintf("item %d", i), err)
			}
			if label == "" {
				return nil, fmt.Errorf("item %d has no label", i)
			}
			found = append(found, completion)
		default:
			return nil, fmt.Errorf("item %d must be a string or a table, not %s", i, describe(item))
		}
	}
	return found, nil
}

// projectPath makes a path a plugin gave absolute: it is relative to the
// project, and "~" is the user's home. "" stays "".
func (p *Plugin) projectPath(path string) string {
	if path == "" {
		return ""
	}
	return p.abs(path)
}

// editorModule adds crush.editor, the input the user types prompts in.
func editorModule(p *Plugin, L *glua.LState, crush *glua.LTable) {
	var prompt, cursor setting
	L.SetFuncs(namespace(L, crush, "editor"), map[string]glua.LGFunction{
		// text() returns what the user typed.
		"text": func(L *glua.LState) int {
			L.Push(glua.LString(p.readEditor(L).Text))
			return 1
		},
		// cursor() returns where the cursor is as { line, column }.
		"cursor": func(L *glua.LState) int {
			state := p.readEditor(L)
			L.Push(toLua(L, map[string]any{"line": state.Line, "column": state.Column}))
			return 1
		},
		// set(text) replaces the text.
		"set": func(L *glua.LState) int {
			return p.askEditor(L, EditorSet{Text: L.CheckString(1)})
		},
		// insert(text) types text at the cursor.
		"insert": func(L *glua.LState) int {
			return p.askEditor(L, EditorInsert{Text: L.CheckString(1)})
		},
		// set_cursor(line, column) moves the cursor.
		"set_cursor": func(L *glua.LState) int {
			return p.askEditor(L, EditorMove{Line: whole(L.CheckNumber(1)), Column: whole(L.CheckNumber(2))})
		},
		// submit() sends the prompt, as enter does.
		"submit": func(L *glua.LState) int { return p.askEditor(L, EditorSubmit{}) },
		// focus() gives the editor the keyboard and blur() the chat.
		"focus": func(L *glua.LState) int { return p.askEditor(L, EditorFocus{Focus: true}) },
		"blur":  func(L *glua.LState) int { return p.askEditor(L, EditorFocus{}) },
		// attach(path) attaches a file to the prompt. It returns true, or
		// nil and what is wrong with the file.
		"attach": func(L *glua.LState) int {
			if _, err := p.askUI(L, EditorAttach{Path: p.projectPath(L.CheckString(1))}); err != nil {
				L.Push(glua.LNil)
				L.Push(glua.LString(err.Error()))
				return 2
			}
			L.Push(glua.LTrue)
			return 1
		},
		// on_key(fn) calls fn(key, text) for every key pressed in the
		// editor. The key goes no further if fn returns true.
		"on_key": func(L *glua.LState) int {
			h := &keyHandler{p: p, fn: L.CheckFunction(1)}
			L.Push(p.newHandle(L, p.keep(register(p, &p.m.editor.keys, h)), nil))
			return 1
		},
		// prompt(view) shows something in place of the marker at the left
		// of the editor. nil, also from a function, is Crush's own marker.
		"prompt": func(L *glua.LState) int {
			value := L.Get(1)
			if value == glua.LNil {
				prompt.set(nil)
				return 0
			}
			view, err := newView(p, "the editor's prompt", value)
			if err != nil {
				L.ArgError(1, err.Error())
			}
			untrack, unregister := view.track(), register(p, &p.m.editor.prompts, view)
			prompt.set(p.keep(func() {
				untrack()
				unregister()
			}))
			return 0
		},
		// cursor_style(style) gives the cursor a shape, and with nil the
		// usual one.
		"cursor_style": func(L *glua.LState) int {
			if L.Get(1) == glua.LNil {
				cursor.set(nil)
				return 0
			}
			style := CursorStyle(L.CheckString(1))
			if !slices.Contains([]CursorStyle{CursorBlock, CursorBar, CursorUnderline}, style) {
				L.ArgError(1, fmt.Sprintf("there is no cursor style %q; the styles are block, bar and underline", style))
			}
			cursor.set(p.keep(register(p, &p.m.editor.cursors, style)))
			return 0
		},
		// highlight(words, style) draws words in the editor in a style.
		"highlight": p.highlight,
		// complete(trigger, fn) opens a popup when trigger is typed at the
		// start of a word, with what fn(query) returns.
		"complete": func(L *glua.LState) int {
			c, err := newCompleter(p, L.CheckString(1), L.Get(2))
			if err != nil {
				L.RaiseError("%s", err.Error())
			}
			L.Push(p.newHandle(L, p.keep(register(p, &p.m.editor.completers, c)), nil))
			return 1
		},
	})
}

// readEditor asks the UI what is in the editor. Without a UI that is nothing.
func (p *Plugin) readEditor(L *glua.LState) EditorState {
	answer, err := p.askUI(L, EditorRead{})
	if err != nil && !errors.Is(err, ErrNoUI) {
		L.RaiseError("%s", err.Error())
	}
	if state, ok := answer.(EditorState); ok {
		return state
	}
	return EditorState{Line: 1, Column: 1}
}

// askEditor sends the UI a request that has no result. Without a UI it does
// nothing.
func (p *Plugin) askEditor(L *glua.LState, request any) int {
	if _, err := p.askUI(L, request); err != nil && !errors.Is(err, ErrNoUI) {
		L.RaiseError("%s", err.Error())
	}
	return 0
}

// whole converts a number from Lua, which may be anything, to an int.
func whole(n glua.LNumber) int {
	if n != n {
		return 0
	}
	return int(min(max(float64(n), math.MinInt32), math.MaxInt32))
}

// setting is something a plugin has one of, such as its prompt marker.
type setting struct{ remove func() }

// set makes the thing that remove takes back the plugin's, nil for none. The
// one before goes away only now, so there is no moment without either.
func (s *setting) set(remove func()) {
	if s.remove != nil {
		s.remove()
	}
	s.remove = remove
}

// highlighter is what one call of crush.editor.highlight draws.
type highlighter struct{ look atomic.Pointer[[]Highlight] }

// highlight implements crush.editor.highlight(words, style). words is a string
// or a list of them. style has the options of a text, and its fg can be a list
// of colors, one per character. The handle's set(style) changes the look.
func (p *Plugin) highlight(L *glua.LState) int {
	words, err := stringsFromLua(L.Get(1))
	if err != nil {
		L.ArgError(1, err.Error())
	}
	h := &highlighter{}
	set := func(L *glua.LState, style glua.LValue) {
		look, err := readHighlights(words, style)
		if err != nil {
			L.RaiseError("%s", err.Error())
		}
		h.look.Store(&look)
	}
	set(L, L.Get(2))
	L.Push(p.newHandle(L, p.keep(register(p, &p.m.editor.highlights, h)), map[string]glua.LGFunction{
		"set": func(L *glua.LState) int {
			// The last argument, for h.set(style) and h:set(style) alike.
			set(L, L.Get(L.GetTop()))
			p.m.redraw()
			return 0
		},
	}))
	return 1
}

func readHighlights(words []string, value glua.LValue) ([]Highlight, error) {
	table, ok := value.(*glua.LTable)
	if !ok {
		return nil, fmt.Errorf("the style must be a table, not %s", describe(value))
	}
	s := spec{table: table}
	style := make(map[string]any)
	for _, name := range []string{"bold", "italic", "underline", "strike", "faint", "reverse"} {
		if s.flag(name, false) {
			style[name] = true
		}
	}
	bg, err := colorsFromLua(s.get("bg"))
	if err != nil {
		return nil, at("bg", err)
	}
	if len(bg) > 0 {
		style["bg"] = bg[0]
	}
	colors, err := colorsFromLua(s.get("fg"))
	if err != nil {
		return nil, at("fg", err)
	}
	if err := s.done(); err != nil {
		return nil, err
	}
	var highlights []Highlight
	for _, word := range words {
		if word != "" {
			highlights = append(highlights, Highlight{Text: word, Style: style, Colors: colors})
		}
	}
	return highlights, nil
}

// colorsFromLua reads a color or a list of them. A number is one of the
// terminal's 256 colors.
func colorsFromLua(value glua.LValue) ([]string, error) {
	values := []glua.LValue{value}
	if list, ok := value.(*glua.LTable); ok {
		values = nil
		for i := 1; i <= list.Len(); i++ {
			values = append(values, list.RawGetInt(i))
		}
	}
	var colors []string
	for _, value := range values {
		switch v := value.(type) {
		case *glua.LNilType:
		case glua.LString:
			colors = append(colors, string(v))
		case glua.LNumber:
			colors = append(colors, keyString(v))
		default:
			return nil, fmt.Errorf("expected a color, got %s", describe(value))
		}
	}
	return colors, nil
}

// newCompleter reads the arguments of crush.editor.complete. value is a
// function, or a table with it as items and with filter = false if it searches
// by itself.
func newCompleter(p *Plugin, trigger string, value glua.LValue) (*Completer, error) {
	if trigger == "" || strings.ContainsFunc(trigger, func(r rune) bool { return unicode.IsSpace(r) || !unicode.IsPrint(r) }) {
		return nil, fmt.Errorf("%q can't open a popup; use one or more characters without spaces, such as \"#\"", trigger)
	}
	c := &Completer{p: p, trigger: trigger, turn: make(gate, 1)}
	switch v := value.(type) {
	case *glua.LFunction:
		c.fn = v
	case *glua.LTable:
		s := spec{table: v}
		c.fn = s.fn("items")
		c.Search = !s.flag("filter", true)
		if err := s.done(); err != nil {
			return nil, err
		}
		if c.fn == nil {
			return nil, errors.New("items is missing, the function that returns what to offer")
		}
	default:
		return nil, fmt.Errorf("crush.editor.complete needs a function that returns what to offer, not %s", describe(value))
	}
	return c, nil
}
