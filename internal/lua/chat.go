package lua

import (
	"encoding/json"
	"fmt"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"charm.land/fantasy/schema"
	glua "github.com/yuin/gopher-lua"
)

// Drawer is a function a plugin gave to have a say in the chat: it draws tool
// calls or cards, or rewrites the text of messages.
type Drawer struct {
	p     *Plugin
	what  string // names it in error messages
	match string // the tools as a glob, the kind of card, or the role
	fn    *glua.LFunction
	// bare is what [Drawing.Bare] is for its drawings.
	bare bool
}

// drawTool has fn draw the calls of a tool until the returned function is
// called.
func (p *Plugin) drawTool(tool string, fn *glua.LFunction) (remove func()) {
	return p.addDrawer(&p.m.drawers, &Drawer{what: drawingOf(tool), match: tool, fn: fn})
}

func drawingOf(tool string) string { return fmt.Sprintf("the drawing of %q calls", tool) }

func (p *Plugin) addDrawer(r *registry[*Drawer], d *Drawer) (remove func()) {
	d.p = p
	return p.keep(register(p, r, d))
}

// ToolDrawers returns what draws the calls of a tool, in the order to ask
// them: the first that returns something wins. A Drawer stays the same pointer
// until it is removed.
func (m *Manager) ToolDrawers(tool string) []*Drawer {
	if m == nil {
		return nil
	}
	return drawersFor(&m.drawers, func(d *Drawer) bool {
		ok, err := path.Match(d.match, tool)
		return err == nil && ok
	})
}

// CardDrawers is [Manager.ToolDrawers] for the cards of a kind.
func (m *Manager) CardDrawers(kind string) []*Drawer {
	if m == nil {
		return nil
	}
	return drawersFor(&m.cards, func(d *Drawer) bool { return d.match == kind })
}

// Rewriters returns what rewrites the texts of a role, in the order they take
// turns.
func (m *Manager) Rewriters(role string) []*Drawer {
	if m == nil {
		return nil
	}
	rewriters := drawersFor(&m.rewriters, func(d *Drawer) bool { return d.match == role })
	slices.Reverse(rewriters)
	return rewriters
}

// drawersFor returns the matching drawers, the newest first.
func drawersFor(r *registry[*Drawer], matches func(*Drawer) bool) []*Drawer {
	drawers := slices.DeleteFunc(r.all(), func(d *Drawer) bool { return !matches(d) })
	slices.Reverse(drawers)
	return drawers
}

// DrawsChat reports whether any plugin has a [Drawer] of any sort.
func (m *Manager) DrawsChat() bool {
	return m != nil && len(m.drawers.all())+len(m.cards.all())+len(m.rewriters.all()) > 0
}

// ToolExpansion returns whether plugins want the output of tools expanded, or
// nil if none has said. Each time one does, it is another pointer.
func (m *Manager) ToolExpansion() *bool {
	if m == nil {
		return nil
	}
	all := m.expansions.all()
	if len(all) == 0 {
		return nil
	}
	return all[len(all)-1]
}

// Subject is what a [Drawing] is of: a [ChatCall], [ChatCard] or [ChatText].
// Subjects can be compared.
type Subject interface {
	args(L *glua.LState, seen *seenJSON) []glua.LValue
}

// seenJSON keeps the values of a subject's JSON texts, which mostly stay the
// same from one drawing to the next. The plugin's lock guards it.
type seenJSON struct{ input, data seenText }

type seenText struct {
	text  string
	value any
}

func (s *seenText) get(text string, parse func(string) any) any {
	if s.text != text || s.value == nil {
		s.text, s.value = text, parse(text)
	}
	return s.value
}

// Values of [ChatCall.Status].
const (
	// CallPending calls are still being written by the model, or wait for
	// their turn or for the user's permission.
	CallPending  = "pending"
	CallRunning  = "running"
	CallDone     = "done"
	CallFailed   = "failed"
	CallCanceled = "canceled"
)

// ChatCall is a call of a tool as the chat shows it.
type ChatCall struct {
	ID, Name, Session string
	Status            string
	// Input is JSON, cut off where the model is while it writes it.
	Input string
	// Output is the text of the result, or what the tool has printed so far.
	Output string
	// Metadata is the JSON object the tool attached to its result, if any.
	Metadata string
	Expanded bool
	// Elapsed is how long the call has been running, or ran in the end.
	Elapsed time.Duration
}

func (c ChatCall) args(L *glua.LState, seen *seenJSON) []glua.LValue {
	return []glua.LValue{toLua(L, map[string]any{
		"id":       c.ID,
		"name":     c.Name,
		"session":  c.Session,
		"status":   c.Status,
		"input":    seen.input.get(c.Input, drawnInput),
		"output":   c.Output,
		"data":     seen.data.get(c.Metadata, drawnData),
		"expanded": c.Expanded,
		"seconds":  c.Elapsed.Seconds(),
	})}
}

// drawnInput reads the input of a call as far as it has arrived. It is always
// a table, so that plugins can look for a field right away.
func drawnInput(text string) any {
	value, _, _ := schema.ParsePartialJSON(text)
	if input, ok := value.(map[string]any); ok {
		return input
	}
	return map[string]any{}
}

// drawnData is what a tool attached to its result for whoever shows it: the
// data of a plugin's tool, or the metadata of any other. Crush keeps what
// hooks did in the metadata too, which is not the tool's.
func drawnData(metadata string) any {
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

// ChatCard is a card that a plugin added to the chat.
type ChatCard struct {
	ID, Session string
	// Data is JSON.
	Data     string
	Expanded bool
}

func (c ChatCard) args(L *glua.LState, seen *seenJSON) []glua.LValue {
	data := seen.data.get(c.Data, func(text string) any {
		var value any
		_ = json.Unmarshal([]byte(text), &value)
		return value
	})
	return []glua.LValue{toLua(L, data), toLua(L, map[string]any{
		"id":       c.ID,
		"session":  c.Session,
		"expanded": c.Expanded,
	})}
}

// Values of [ChatText.Role].
const (
	UserText      = "user"
	AssistantText = "assistant"
	ThinkingText  = "thinking"
)

var textRoles = []string{UserText, AssistantText, ThinkingText}

// ChatText is a text of a message.
type ChatText struct {
	Role, Text string
	// Version tells the texts of a message apart, see [Drawing.Rewritten].
	Version int
	// ID and Session are the message's.
	ID, Session string
	// Done means that no more text is coming.
	Done bool
}

func (t ChatText) args(L *glua.LState, _ *seenJSON) []glua.LValue {
	return []glua.LValue{glua.LString(t.Text), toLua(L, map[string]any{
		"id":      t.ID,
		"session": t.Session,
		"role":    t.Role,
		"done":    t.Done,
	}), glua.LNumber(t.Version)}
}

// Drawing is a [View] of one thing in the chat, which [Drawing.Set] says and
// changes while the chat goes on.
//
// It has no nodes while the plugin has nothing to show and after it failed.
// Crush draws the thing itself then, as if there were no plugin.
//
// All methods are for the UI's goroutine.
type Drawing struct {
	*View
	// Bare means that there is nothing of Crush's around the drawing. That
	// of a tool call goes below Crush's header line for it otherwise.
	Bare bool

	untrack func()

	subjectMu sync.Mutex
	subject   Subject
}

// Draw returns a drawing by the plugin. Set what it is of before asking for an
// answer, which is what the plugin starts to draw for.
func (d *Drawer) Draw() *Drawing {
	drawing := &Drawing{Bare: d.bare}
	var seen seenJSON
	drawing.View = &View{p: d.p, what: d.what, fn: d.fn, clears: true, args: func(L *glua.LState) []glua.LValue {
		return drawing.current().args(L, &seen)
	}}
	return drawing
}

func (d *Drawing) current() Subject {
	d.subjectMu.Lock()
	defer d.subjectMu.Unlock()
	return d.subject
}

// Set changes what the drawing is of. Setting the same again costs nothing.
func (d *Drawing) Set(s Subject) {
	d.subjectMu.Lock()
	same := d.subject == s
	d.subject = s
	d.subjectMu.Unlock()
	if !same {
		d.Invalidate()
	}
}

// Show keeps the drawing up to date with the plugin's state until Hide. A
// hidden one stays as it is and costs nothing.
func (d *Drawing) Show() {
	if d.untrack == nil {
		d.untrack = d.track()
		d.Invalidate()
	}
}

// Hide undoes Show.
func (d *Drawing) Hide() {
	if d.untrack != nil {
		d.untrack()
		d.untrack = nil
	}
}

// Close gives up on the drawing. The plugin does not start on it anymore if it
// has not yet.
func (d *Drawing) Close() {
	d.Hide()
	d.mu.Lock()
	defer d.mu.Unlock()
	d.fn = nil
}

// Answer returns what the plugin last drew for a width, as [View.Node] does. It
// is not ok until there is an answer. After that, no node means that the plugin
// has nothing to show.
func (d *Drawing) Answer(width int) (node *Node, ok bool) {
	d.Node(width, 0)
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.node, d.drawn
}

// Rewritten returns what a rewriter last made of a [ChatText] and which
// version of it that was, or version 0 until there is an answer. A rewriter
// that failed leaves the text as it is.
func (d *Drawing) Rewritten() (text string, version int) {
	node, ok := d.Answer(1)
	switch {
	case !ok:
		return "", 0
	case node == nil:
		original := d.current().(ChatText)
		return original.Text, original.Version
	}
	return node.Text, node.Int(rewrittenVersion, 0)
}

// The answer of a rewriter is a node of rewrittenKind, whose option
// rewrittenVersion says which version of the text it is of.
const (
	rewrittenKind    = "rewritten"
	rewrittenVersion = "version"
)

// Requests to the [Host] about cards.
type (
	// AddCard puts a card at the end of a session. The result is its ID.
	AddCard struct {
		Session string
		// Kind is "plugin/kind", so that two plugins can use the same
		// name.
		Kind string
		Data json.RawMessage
		// Tell is what the model hears of the card with the next prompt,
		// if anything.
		Tell string
	}

	// UpdateCard changes the data of one of a plugin's cards.
	UpdateCard struct {
		Plugin, ID string
		Data       json.RawMessage
	}

	// RemoveCard deletes one of a plugin's cards.
	RemoveCard struct{ Plugin, ID string }
)

// chatModule adds what changes the chat: crush.ui.draw, rewrite and
// expand_tools, and the cards of crush.chat.
func chatModule(p *Plugin, L *glua.LState, crush *glua.LTable) {
	L.SetFuncs(namespace(L, crush, "ui"), map[string]glua.LGFunction{
		"draw":         p.uiDraw,
		"rewrite":      p.uiRewrite,
		"expand_tools": p.uiExpandTools(),
	})
	L.SetFuncs(namespace(L, crush, "chat"), map[string]glua.LGFunction{
		"card": p.chatCard,
		"add":  p.chatAdd,
		"update": func(L *glua.LState) int {
			return p.changeCard(L, UpdateCard{Plugin: p.name, ID: L.CheckString(1), Data: cardData(L, 2)})
		},
		"remove": func(L *glua.LState) int {
			return p.changeCard(L, RemoveCard{Plugin: p.name, ID: L.CheckString(1)})
		},
	})
}

// uiDraw implements crush.ui.draw(tool, fn, { header = false }). tool may be a
// glob.
func (p *Plugin) uiDraw(L *glua.LState) int {
	tool, fn := L.CheckString(1), L.CheckFunction(2)
	if _, err := path.Match(tool, ""); err != nil {
		L.ArgError(1, fmt.Sprintf("%q is not a valid pattern", tool))
	}
	opts := spec{table: L.OptTable(3, L.NewTable())}
	bare := !opts.flag("header", true)
	if err := opts.done(); err != nil {
		L.ArgError(3, err.Error())
	}
	remove := p.addDrawer(&p.m.drawers, &Drawer{what: drawingOf(tool), match: tool, fn: fn, bare: bare})
	L.Push(p.newHandle(L, remove, nil))
	return 1
}

// uiRewrite implements crush.ui.rewrite(role, fn).
func (p *Plugin) uiRewrite(L *glua.LState) int {
	role, fn := L.CheckString(1), L.CheckFunction(2)
	if !slices.Contains(textRoles, role) {
		L.ArgError(1, fmt.Sprintf("there is no %q text%s; the roles are %s", role, suggest(role, textRoles), joinWords(textRoles)))
	}
	// The answer is a node that also says which version of the text it is of.
	answer := L.NewFunction(func(L *glua.LState) int {
		text, message, version := L.Get(1), L.Get(2), L.Get(3)
		L.Push(fn)
		L.Push(text)
		L.Push(message)
		L.Call(2, 1)
		switch result := L.Get(-1).(type) {
		case *glua.LNilType:
			// Nothing to change.
		case glua.LString, glua.LNumber:
			text = glua.LString(result.String())
		default:
			L.RaiseError("it must return the text to show, not %s", describe(result))
		}
		node := L.NewTable()
		node.RawSetString(kindField, glua.LString(rewrittenKind))
		node.RawSetString(rewrittenVersion, version)
		node.RawSetInt(1, text)
		L.Push(node)
		return 1
	})
	remove := p.addDrawer(&p.m.rewriters, &Drawer{what: "the rewriting of " + role + " text", match: role, fn: answer})
	L.Push(p.newHandle(L, remove, nil))
	return 1
}

// uiExpandTools returns crush.ui.expand_tools(expand).
func (p *Plugin) uiExpandTools() glua.LGFunction {
	undo := func() {}
	return func(L *glua.LState) int {
		expand := L.CheckBool(1)
		previous := undo
		undo = p.keep(register(p, &p.m.expansions, &expand))
		previous()
		return 0
	}
}

// chatCard implements crush.chat.card(kind, fn), which says how the plugin's
// cards of a kind look.
func (p *Plugin) chatCard(L *glua.LState) int {
	kind, fn := L.CheckString(1), L.CheckFunction(2)
	if kind == "" {
		L.ArgError(1, `a card needs a kind, such as "deploy"`)
	}
	// The function gets the data, the width and the card, in this order.
	ordered := L.NewFunction(func(L *glua.LState) int {
		data, card, width := L.Get(1), L.Get(2), L.Get(3)
		L.Push(fn)
		L.Push(data)
		L.Push(width)
		L.Push(card)
		L.Call(3, 1)
		return 1
	})
	remove := p.addDrawer(&p.m.cards, &Drawer{
		what:  fmt.Sprintf("the drawing of %q cards", kind),
		match: p.cardKind(kind),
		fn:    ordered,
		bare:  true,
	})
	L.Push(p.newHandle(L, remove, nil))
	return 1
}

// cardKind is the name that one of the plugin's kinds of card is stored under.
func (p *Plugin) cardKind(kind string) string { return p.name + "/" + kind }

// chatAdd implements crush.chat.add(kind, data, { tell, session }).
func (p *Plugin) chatAdd(L *glua.LState) int {
	kind, data := L.CheckString(1), cardData(L, 2)
	if len(p.m.CardDrawers(p.cardKind(kind))) == 0 {
		L.ArgError(1, p.unknownCard(kind))
	}
	opts := spec{table: L.OptTable(3, L.NewTable())}
	request := AddCard{
		Session: opts.str("session", p.m.Session()),
		Kind:    p.cardKind(kind),
		Data:    data,
		Tell:    opts.str("tell", ""),
	}
	if err := opts.done(); err != nil {
		L.ArgError(3, err.Error())
	}
	if request.Session == "" {
		return cardFailure(L, "no session is open to add the card to")
	}
	id, err := p.askHost(L, request)
	if err != nil {
		return cardFailure(L, err.Error())
	}
	L.Push(toLua(L, id))
	return 1
}

// unknownCard explains that the plugin has no such kind of card.
func (p *Plugin) unknownCard(kind string) string {
	var kinds []string
	for _, d := range p.m.cards.all() {
		if d.p == p {
			kinds = append(kinds, strings.TrimPrefix(d.match, p.cardKind("")))
		}
	}
	if len(kinds) == 0 {
		return fmt.Sprintf("say how %q cards look with crush.chat.card first", kind)
	}
	return fmt.Sprintf("there is no %q card%s; the kinds are %s", kind, suggest(kind, kinds), joinWords(kinds))
}

// changeCard asks the host to change one of the plugin's cards. It returns
// true, or nil and what went wrong.
func (p *Plugin) changeCard(L *glua.LState, request any) int {
	if _, err := p.askHost(L, request); err != nil {
		return cardFailure(L, err.Error())
	}
	L.Push(glua.LTrue)
	return 1
}

func cardFailure(L *glua.LState, message string) int {
	L.Push(glua.LNil)
	L.Push(glua.LString(message))
	return 2
}

// cardData returns argument n as JSON.
func cardData(L *glua.LState, n int) json.RawMessage {
	value, err := fromLua(L.Get(n))
	if err != nil {
		L.ArgError(n, err.Error())
	}
	data, err := json.Marshal(value)
	if err != nil {
		L.ArgError(n, err.Error())
	}
	return data
}
