package lua

import (
	"context"
	"reflect"
	"slices"
	"sync"

	glua "github.com/yuin/gopher-lua"
)

// Node is one element of what a plugin draws. Plugins describe what they
// want to show as a tree of nodes, and the UI lays it out and styles it, so
// a plugin cannot draw outside its place and follows the theme by itself.
type Node struct {
	// Kind is the name of the function of crush.ui that made it, see
	// elements.
	Kind string
	// Text is the content of nodes that have one, such as text and code.
	Text string
	// Children are the nodes inside this one.
	Children []*Node
	// Props are the options the plugin gave, by name, and content that is
	// neither text nor nodes. What they hold is up to the readers in
	// elements.go.
	Props map[string]any
}

// Str returns a string option, or "" if it is not one.
func (n *Node) Str(name string) string {
	s, _ := n.Props[name].(string)
	return s
}

// Num returns a number option, or fallback if it is not one.
func (n *Node) Num(name string, fallback float64) float64 {
	if f, ok := n.Props[name].(float64); ok {
		return f
	}
	return fallback
}

// Int is Num for whole numbers.
func (n *Node) Int(name string, fallback int) int {
	return int(n.Num(name, float64(fallback)))
}

// Bool returns a boolean option, or false if it is not one.
func (n *Node) Bool(name string) bool {
	b, _ := n.Props[name].(bool)
	return b
}

// Equal reports whether two trees draw the same.
func (n *Node) Equal(other *Node) bool {
	if n == nil || other == nil {
		return n == other
	}
	return n.Kind == other.Kind && n.Text == other.Text &&
		slices.EqualFunc(n.Children, other.Children, (*Node).Equal) &&
		reflect.DeepEqual(n.Props, other.Props)
}

// textNode is a node that shows s as it is.
func textNode(s string) *Node { return &Node{Kind: "text", Text: s} }

// View is something a plugin shows for as long as it is on screen: nodes, or
// a function that returns them for a size.
//
// The UI cannot wait for Lua, so it draws the last finished nodes, and the
// function runs on the plugin's side whenever its state may have changed: the
// size, or anything after code of the plugin ran. If the nodes came out
// different, the UI is asked for a new frame.
type View struct {
	p    *Plugin
	what string // names the view in error messages
	fn   *glua.LFunction
	// args are passed to fn before the size, if set.
	args func(L *glua.LState) []glua.LValue
	// clears means that the view shows nothing after a failure instead of
	// its last nodes, for when the UI has something else to show.
	clears bool

	mu            sync.Mutex
	node          *Node
	drawn         bool // node is what the plugin wants to show
	width, height int
	sized         bool // the UI has asked for a size
	pending       bool // a drawing is queued
}

// newView makes a view of a function, or of nodes that stay as they are. what
// names it in error messages, such as "the sidebar panel".
func newView(p *Plugin, what string, value glua.LValue) (*View, error) {
	v := &View{p: p, what: what}
	return v, v.set(value)
}

// set replaces what the view shows.
func (v *View) set(value glua.LValue) error {
	fn, _ := value.(*glua.LFunction)
	var node *Node
	if fn == nil {
		var err error
		if node, err = nodeFromLua(value); err != nil {
			return err
		}
	}
	v.mu.Lock()
	v.fn = fn
	v.mu.Unlock()
	if fn != nil {
		v.Invalidate()
		return nil
	}
	v.show(node)
	return nil
}

// track redraws the view whenever the plugin's code ran, until the returned
// function is called.
func (v *View) track() (untrack func()) {
	v.p.mu.Lock()
	defer v.p.mu.Unlock()
	v.p.views[v] = struct{}{}
	return func() {
		v.p.mu.Lock()
		defer v.p.mu.Unlock()
		delete(v.p.views, v)
	}
}

// Node returns what to draw in width by height cells, or nil while there is
// nothing yet. It never waits. A new size takes effect in a later frame,
// which the view asks for. As long as it returns the same pointer, there is
// nothing new to draw.
func (v *View) Node(width, height int) *Node {
	v.mu.Lock()
	changed := !v.sized || v.width != width || v.height != height
	v.width, v.height, v.sized = width, height, true
	node := v.node
	v.mu.Unlock()
	if changed {
		v.Invalidate()
	}
	return node
}

// Invalidate has the view drawn again.
func (v *View) Invalidate() {
	v.mu.Lock()
	skip := v.fn == nil || !v.sized || v.pending
	if !skip {
		v.pending = true
	}
	v.mu.Unlock()
	if !skip {
		v.p.post("", v.draw)
	}
}

func (v *View) draw(ctx context.Context) {
	v.mu.Lock()
	// From here on a change needs another drawing.
	v.pending = false
	fn, width, height := v.fn, v.width, v.height
	v.mu.Unlock()
	if fn == nil {
		return
	}
	var node *Node
	err := v.p.exec(context.WithValue(ctx, drawingKey{}, true), fn, func(L *glua.LState) []glua.LValue {
		var args []glua.LValue
		if v.args != nil {
			args = v.args(L)
		}
		return append(args, glua.LNumber(width), glua.LNumber(height))
	}, func(_ *glua.LState, results []glua.LValue) error {
		if len(results) == 0 {
			return nil
		}
		var err error
		node, err = nodeFromLua(results[0])
		return err
	})
	if err != nil {
		v.p.report(v.what, err)
		if !v.clears {
			return
		}
		node = nil
	}
	v.show(node)
}

// show makes node what the view shows.
func (v *View) show(node *Node) {
	v.mu.Lock()
	same := v.drawn && node.Equal(v.node)
	if !same {
		v.node, v.drawn = node, true
	}
	v.mu.Unlock()
	if !same {
		v.p.m.redraw()
	}
}

// Redraw asks the UI for a new frame, for a view that shows the time in some
// way.
func (v *View) Redraw() { v.p.m.redraw() }

// NewTestView makes a view of the function or nodes that a Lua expression
// evaluates to in the named plugin. It is for tests, see luatest.Node.
func (m *Manager) NewTestView(plugin, source string) (*View, error) {
	for _, p := range m.all() {
		if p.name != plugin {
			continue
		}
		p.lock.close()
		defer p.lock.open()
		if err := p.state.DoString("return " + source); err != nil {
			return nil, err
		}
		value := p.state.Get(-1)
		p.state.Pop(1)
		view, err := newView(p, "the test view", value)
		if err == nil {
			view.track()
		}
		return view, err
	}
	return nil, errClosed
}
