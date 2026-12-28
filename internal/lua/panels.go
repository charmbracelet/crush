package lua

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/charmbracelet/x/ansi"
	glua "github.com/yuin/gopher-lua"
)

// screen holds what plugins do to the main screen: the panels they add, the
// parts of Crush's own that they hide, and the texts and the animation they
// change.
type screen struct {
	panels       registry[*Panel]
	hidden       registry[*override[string]]
	working      registry[*override[Working]]
	placeholders registry[*override[Placeholders]]
}

// Region is a place on the main screen for panels.
type Region string

// Values of [Region].
const (
	// RegionTop and RegionBottom are as wide as the screen, above and below
	// everything else.
	RegionTop    Region = "top"
	RegionBottom Region = "bottom"
	// RegionAboveEditor and RegionBelowEditor are as wide as the input.
	RegionAboveEditor Region = "above_editor"
	RegionBelowEditor Region = "below_editor"
	// RegionSidebar is a section of the sidebar.
	RegionSidebar Region = "sidebar"
	// RegionStatus is a segment of the status line.
	RegionStatus Region = "status"
	// RegionLanding is on the start screen, under the logo.
	RegionLanding Region = "landing"
	// RegionOverlay floats over the chat.
	RegionOverlay Region = "overlay"
)

var regions = []string{
	string(RegionTop), string(RegionBottom),
	string(RegionAboveEditor), string(RegionBelowEditor),
	string(RegionSidebar), string(RegionStatus), string(RegionLanding), string(RegionOverlay),
}

// anchors are where in the chat an overlay can sit.
var anchors = []string{
	"top_left", "top", "top_right",
	"left", "center", "right",
	"bottom_left", "bottom", "bottom_right",
}

// SidebarSections are Crush's own sections of the sidebar from top to bottom.
var SidebarSections = []string{"session", "path", "model", "agents", "files", "lsp", "mcp", "skills", "channels"}

// screenParts is what crush.ui.hide can take off the screen. A dot separates
// a part from what it is a part of.
var screenParts = append([]string{
	"editor.icon",
	"header", "header.logo",
	"help", "help.keys", "help.mode",
	"landing", "landing.logo", "landing.path", "landing.model",
	"landing.lsp", "landing.mcp", "landing.skills", "landing.channels",
	"logo",
	"pills",
	"sidebar", "sidebar.logo",
}, sidebarParts()...)

func sidebarParts() []string {
	parts := make([]string, len(SidebarSections))
	for i, section := range SidebarSections {
		parts[i] = "sidebar." + section
	}
	return parts
}

const (
	// maxPanels is how many panels a plugin can have. More than that comes
	// from adding one where changing the last one was meant.
	maxPanels = 50

	// workingWidth is how wide the text of [Working] can get.
	workingWidth = 60
)

// Panel is a view that a plugin shows in a [Region] of the main screen.
type Panel struct {
	Region Region
	View   *View
	Title  string
	// Order sorts the panels of a region, lower first. When there is no
	// room for all, those with the lowest get theirs first.
	Order float64
	// Height is how many rows the panel takes, title and border included.
	// With 0 it is as tall as what the view shows, up to MaxHeight unless
	// that is 0 too.
	Height, MaxHeight int
	// MinWidth and MinHeight are the smallest terminal to show it in.
	MinWidth, MinHeight int
	// Border draws a frame around the panel.
	Border bool

	// Before and After name the section of the sidebar the panel stands
	// next to. One of them is set.
	Before, After string

	// Right puts a segment of the status line at its right end.
	Right bool

	// Anchor is where in the chat an overlay sits, and X and Y move it from
	// there to the right and down. Width is its width, or 0 to be as wide
	// as what the view shows.
	Anchor      string
	X, Y, Width int

	p       *Plugin
	onClick *glua.LFunction
}

// Panels returns the panels of all plugins in the order they show up in.
func (m *Manager) Panels() []*Panel {
	if m == nil {
		return nil
	}
	panels := m.screen.panels.all()
	slices.SortStableFunc(panels, func(a, b *Panel) int { return cmp.Compare(a.Order, b.Order) })
	return panels
}

// Click tells the plugin that the user clicked on the panel, and reports
// whether it wants to know. As usual in Lua, x and y count from 1, which is
// where the view starts.
func (pl *Panel) Click(x, y int, button string) bool {
	if pl.onClick == nil {
		return false
	}
	pl.p.post("", func(ctx context.Context) {
		pl.p.report(pl.View.what+"'s on_click", pl.p.call(ctx, pl.onClick, func(*glua.LState) []glua.LValue {
			return []glua.LValue{glua.LNumber(x), glua.LNumber(y), glua.LString(button)}
		}, nil))
	})
	return true
}

// HiddenParts are the parts of the main screen that plugins hid.
type HiddenParts map[string]bool

// Has reports whether part is hidden: by itself, along with what it is a part
// of, or, if it is a logo, along with every other.
func (h HiddenParts) Has(part string) bool {
	if len(h) == 0 {
		return false
	}
	whole, name, _ := strings.Cut(part, ".")
	return h[part] || h[whole] || h[name]
}

// Hidden returns what plugins hid.
func (m *Manager) Hidden() HiddenParts {
	if m == nil {
		return nil
	}
	hidden := make(HiddenParts)
	for _, s := range m.screen.hidden.all() {
		hidden[s.value] = true
	}
	return hidden
}

// Working is how plugins show that the model works.
type Working struct {
	// Frames take the place of Crush's animation, one after another, each
	// for Interval. Nil keeps the animation, and an empty list is none.
	Frames   []*Node
	Interval time.Duration

	text *workingText
}

// workingText is what a plugin writes next to the animation.
type workingText struct {
	view    *View
	seconds atomic.Int64
}

// Working returns how to show that the model works. Of several plugins that
// change the same thing the last one wins.
func (m *Manager) Working() Working {
	var w Working
	if m == nil {
		return w
	}
	for _, s := range m.screen.working.all() {
		if s.value.Frames != nil {
			w.Frames, w.Interval = s.value.Frames, s.value.Interval
		}
		if s.value.text != nil {
			w.text = s.value.text
		}
	}
	return w
}

// HasText reports whether a plugin replaced the text next to the animation.
func (w Working) HasText() bool { return w.text != nil }

// Text returns that text for a model that has worked for some seconds, or nil
// while there is none yet. Like [View.Node] it never waits: a text that
// depends on the seconds takes effect in a later frame.
func (w Working) Text(seconds int) *Node {
	changed := w.text.seconds.Swap(int64(seconds)) != int64(seconds)
	node := w.text.view.Node(workingWidth, 1)
	if changed {
		w.text.view.Invalidate()
	}
	return node
}

// Placeholders are texts for the empty editor, one of which is picked every
// time. A nil list keeps Crush's own.
type Placeholders struct {
	Ready, Working []string
}

// Placeholders returns the texts to show in the empty editor.
func (m *Manager) Placeholders() Placeholders {
	var p Placeholders
	if m == nil {
		return p
	}
	for _, s := range m.screen.placeholders.all() {
		if s.value.Ready != nil {
			p.Ready = s.value.Ready
		}
		if s.value.Working != nil {
			p.Working = s.value.Working
		}
	}
	return p
}

// override is something of Crush's own that a plugin changes. It has one value
// per plugin, unlike what plugins add.
type override[T any] struct {
	p      *Plugin
	value  T
	remove func()
}

// setOverride registers value for the plugin in place of what it had set
// before. undo runs when it goes, unless it is nil.
func setOverride[T any](p *Plugin, r *registry[*override[T]], value T, undo func()) (remove func()) {
	o := &override[T]{p: p, value: value}
	unregister := register(p, r, o)
	o.remove = p.keep(func() {
		unregister()
		if undo != nil {
			undo()
		}
	})
	dropOverrides(p, r, func(other *override[T]) bool { return other != o })
	return o.remove
}

// dropOverrides takes back what the plugin set, as far as it matches.
func dropOverrides[T any](p *Plugin, r *registry[*override[T]], match func(*override[T]) bool) {
	for _, o := range r.all() {
		if o.p == p && match(o) {
			o.remove()
		}
	}
}

// screenModule adds the part of crush.ui that changes the main screen.
func screenModule(p *Plugin, L *glua.LState, crush *glua.LTable) {
	L.SetFuncs(namespace(L, crush, "ui"), map[string]glua.LGFunction{
		"panel":       p.addPanel,
		"hide":        p.hideParts,
		"show":        p.showParts,
		"working":     p.setWorking,
		"placeholder": p.setPlaceholders,
	})
}

// addPanel implements crush.ui.panel(region, view), or with options:
//
//	local deploys = crush.ui.panel("sidebar", { title = "Deploys", view = ... })
//	deploys.set(another_view)
//	deploys.remove()
//
// All regions have the options order, min_width, min_height and on_click, a
// function that gets x, y and the button. All but the status line have title,
// border, height and max_height. Besides, the sidebar has before and after,
// the status line has align, and overlays have anchor, x, y and width.
func (p *Plugin) addPanel(L *glua.LState) int {
	region := L.CheckString(1)
	if !slices.Contains(regions, region) {
		L.ArgError(1, fmt.Sprintf("there is no region %q%s; the regions are %s", region, suggest(region, regions), joinWords(regions)))
	}
	mine := 0
	for _, other := range p.m.screen.panels.all() {
		if other.p == p {
			mine++
		}
	}
	if mine >= maxPanels {
		L.RaiseError("this plugin has %d panels already; to change one, keep what crush.ui.panel returned and call its set(view) or remove()", mine)
	}

	panel := &Panel{p: p, Region: Region(region), Before: "files", Anchor: "top_right"}
	shown := L.Get(2)
	if options, ok := shown.(*glua.LTable); ok && isOptions(options) {
		shown = options.RawGetString("view")
		if err := panel.read(&spec{table: options}); err != nil {
			L.ArgError(2, err.Error())
		}
	}
	view, err := newView(p, "the "+region+" panel", shown)
	if err != nil {
		L.ArgError(2, err.Error())
	}
	panel.View = view

	untrack := view.track()
	unregister := register(p, &p.m.screen.panels, panel)
	var handle *glua.LTable
	handle = p.newHandle(L, p.keep(func() {
		unregister()
		untrack()
	}), map[string]glua.LGFunction{
		"set": func(L *glua.LState) int {
			arg := 1
			if L.Get(1) == handle {
				arg = 2 // Called as panel:set(view).
			}
			if err := view.set(L.Get(arg)); err != nil {
				L.ArgError(arg, err.Error())
			}
			return 0
		},
	})
	L.Push(handle)
	return 1
}

// isOptions tells a table of options from one that is itself a view: a node,
// or a list of what to show.
func isOptions(table *glua.LTable) bool {
	if table.RawGetString(kindField) != glua.LNil {
		return false
	}
	named := false
	table.ForEach(func(key, _ glua.LValue) { named = named || key.Type() == glua.LTString })
	return named
}

// read takes over the options of the panel. Each region has only those that
// mean something there.
func (pl *Panel) read(s *spec) error {
	s.get("view")
	pl.Order = s.num("order", 0)
	pl.MinWidth, pl.MinHeight = cellField(s, "min_width"), cellField(s, "min_height")
	pl.onClick = s.fn("on_click")
	if pl.Region != RegionStatus {
		pl.Title = lineText(s.str("title", ""))
		pl.Height, pl.MaxHeight = cellField(s, "height"), cellField(s, "max_height")
		pl.Border = s.flag("border", false)
	}
	switch pl.Region {
	case RegionSidebar:
		before, after := choiceField(s, "before", SidebarSections), choiceField(s, "after", SidebarSections)
		if before != "" || after != "" {
			pl.Before, pl.After = before, after
		}
		if before != "" && after != "" {
			return errors.New("a panel goes before a section or after one, not both")
		}
	case RegionStatus:
		pl.Right = choiceField(s, "align", []string{"left", "right"}) == "right"
	case RegionOverlay:
		pl.Width = cellField(s, "width")
		pl.X, pl.Y = offsetField(s, "x"), offsetField(s, "y")
		if s.table.RawGetString("x") != glua.LNil || s.table.RawGetString("y") != glua.LNil {
			// A position by itself counts from the chat's corner.
			pl.Anchor = "top_left"
		}
		pl.Anchor = cmp.Or(choiceField(s, "anchor", anchors), pl.Anchor)
	}
	return s.done()
}

// cellField reads a number of cells, 0 when it is missing.
func cellField(s *spec, name string) int {
	n := s.num(name, 0)
	if !(n >= 0) && s.err == nil {
		s.err = fmt.Errorf("%s must be 0 or more, not %v", name, n)
	}
	return int(min(max(n, 0), maxCells))
}

// offsetField reads a number of cells that can be negative.
func offsetField(s *spec, name string) int {
	n := s.num(name, 0)
	if math.IsNaN(n) {
		return 0
	}
	return int(min(max(n, -maxCells), maxCells))
}

// choiceField reads a string that is one of names, "" when it is missing.
func choiceField(s *spec, name string, names []string) string {
	value := s.str(name, "")
	if value != "" && !slices.Contains(names, value) && s.err == nil {
		s.err = fmt.Errorf("%s can't be %q%s; it is one of %s", name, value, suggest(value, names), joinWords(names))
	}
	return value
}

// lineText makes a text of a plugin fit for a single line of the screen.
func lineText(text string) string {
	return strings.Join(strings.FieldsFunc(ansi.Strip(strings.ToValidUTF8(text, "�")), func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}), " ")
}

// hideParts implements crush.ui.hide(part), or with a list of parts. They
// come back with the handle's remove(), crush.ui.show(part), or the end of
// the plugin.
func (p *Plugin) hideParts(L *glua.LState) int {
	parts := checkParts(L)
	for _, part := range parts {
		hidden := slices.ContainsFunc(p.m.screen.hidden.all(), func(o *override[string]) bool {
			return o.p == p && o.value == part
		})
		if !hidden {
			o := &override[string]{p: p, value: part}
			o.remove = p.keep(register(p, &p.m.screen.hidden, o))
		}
	}
	L.Push(p.newHandle(L, func() { p.unhide(parts) }, nil))
	return 1
}

// showParts implements crush.ui.show(part), which takes back what this plugin
// hid.
func (p *Plugin) showParts(L *glua.LState) int {
	p.unhide(checkParts(L))
	return 0
}

func (p *Plugin) unhide(parts []string) {
	dropOverrides(p, &p.m.screen.hidden, func(o *override[string]) bool { return slices.Contains(parts, o.value) })
}

func checkParts(L *glua.LState) []string {
	parts, err := stringsFromLua(L.Get(1))
	if err == nil && len(parts) == 0 {
		err = fmt.Errorf("expected a part of the screen: %s", joinWords(screenParts))
	}
	for _, part := range parts {
		if !slices.Contains(screenParts, part) {
			err = fmt.Errorf("there is no part %q%s; the parts are %s", part, suggest(part, screenParts), joinWords(screenParts))
			break
		}
	}
	if err != nil {
		L.ArgError(1, err.Error())
	}
	return parts
}

// setWorking implements crush.ui.working(options): what the chat shows while
// the model works. False is a text that stands still, and nothing at all goes
// back to Crush's own animation.
func (p *Plugin) setWorking(L *glua.LState) int {
	overrides := &p.m.screen.working
	var w Working
	var untrack func()
	switch value := L.Get(1).(type) {
	case *glua.LNilType:
		dropOverrides(p, overrides, func(*override[Working]) bool { return true })
		return 0
	case glua.LBool:
		if value {
			L.ArgError(1, "expected options, false for no animation, or nothing for Crush's own")
		}
		w.Frames = []*Node{}
	case *glua.LTable:
		s := &spec{table: value}
		var err error
		w.Frames, err = framesFromLua(s)
		interval, text := s.num("interval", 0.1), s.get("text")
		err = cmp.Or(err, s.done())
		switch {
		case err != nil:
		case !(interval > 0):
			err = fmt.Errorf("interval must be more than 0 seconds, not %v", interval)
		case w.Frames == nil && text == glua.LNil:
			err = errors.New("there is nothing to change; give it frames, text or both")
		}
		if err != nil {
			L.ArgError(1, err.Error())
		}
		w.Interval = seconds(min(interval, 3600))
		if text != glua.LNil {
			t := &workingText{}
			t.view = &View{p: p, what: "the working text", args: func(*glua.LState) []glua.LValue {
				return []glua.LValue{glua.LNumber(t.seconds.Load())}
			}}
			if err := t.view.set(text); err != nil {
				L.ArgError(1, "text: "+err.Error())
			}
			untrack = t.view.track()
			w.text = t
		}
	default:
		L.ArgError(1, "expected options, false for no animation, or nothing for Crush's own, not "+describe(value))
	}
	L.Push(p.newHandle(L, setOverride(p, overrides, w, untrack), nil))
	return 1
}

// framesFromLua reads the pictures of an animation, which are strings or
// nodes.
func framesFromLua(s *spec) ([]*Node, error) {
	switch list := s.get("frames").(type) {
	case *glua.LNilType:
		return nil, nil
	case *glua.LTable:
		frames := make([]*Node, 0, list.Len())
		for i := 1; i <= list.Len(); i++ {
			frame, err := nodeFromLua(list.RawGetInt(i))
			if err != nil {
				return nil, fmt.Errorf("frames: %w", err)
			}
			frames = append(frames, frame)
		}
		return frames, nil
	default:
		return nil, fmt.Errorf("frames must be a list, not %s", describe(list))
	}
}

// setPlaceholders implements crush.ui.placeholder(options): the texts in the
// empty editor. Nothing at all goes back to Crush's own.
func (p *Plugin) setPlaceholders(L *glua.LState) int {
	overrides := &p.m.screen.placeholders
	if L.Get(1) == glua.LNil {
		dropOverrides(p, overrides, func(*override[Placeholders]) bool { return true })
		return 0
	}
	s := &spec{table: L.CheckTable(1)}
	texts := func(name string) []string {
		values, err := stringsFromLua(s.get(name))
		if err != nil && s.err == nil {
			s.err = fmt.Errorf("%s: %w", name, err)
		}
		for i, value := range values {
			values[i] = lineText(value)
		}
		return values
	}
	value := Placeholders{Ready: texts("ready"), Working: texts("working")}
	if err := s.done(); err != nil {
		L.ArgError(1, err.Error())
	}
	L.Push(p.newHandle(L, setOverride(p, overrides, value, nil), nil))
	return 1
}
