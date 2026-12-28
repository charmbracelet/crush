package chat

import (
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/plan"
	"github.com/charmbracelet/crush/internal/ui/nodes"
	"github.com/charmbracelet/crush/internal/ui/styles"
)

// PluginItem is an item that Lua plugins can have a say in: they draw tool
// calls and cards, and rewrite the text of messages.
//
// Plugins answer in their own time. An item looks as if there were none until
// the first answer, and keeps the last one while it waits for the next. Asking
// has its cost, so the chat only does it for items on screen or about to be.
type PluginItem interface {
	MessageItem

	// SyncPlugins tells the plugins what is new about the item, and takes
	// over what they have answered since the last time. It reports whether
	// that changed the item.
	SyncPlugins(s PluginSync) (changed bool)

	// LeavePlugins ends the syncs until the item is needed again. It stays
	// as it is.
	LeavePlugins()
}

// PluginSync is what [PluginItem.SyncPlugins] goes by.
type PluginSync struct {
	Plugins *lua.Manager
	// Generation is another number, never 0, after plugins registered or
	// removed something.
	Generation int
	// Width is the list's.
	Width int
	// Visible items follow the state of the plugins. Others get just one
	// answer, to be ready for when they are.
	Visible bool
}

var (
	_ PluginItem = (*baseToolMessageItem)(nil)
	_ PluginItem = (*AssistantMessageItem)(nil)
	_ PluginItem = (*UserMessageItem)(nil)
	_ PluginItem = (*CardItem)(nil)
)

// pluginAnswers are what plugins have to say about one thing.
type pluginAnswers struct {
	generation int
	drawers    []*lua.Drawer
	drawings   []*lua.Drawing // one of each drawer
	visible    bool
	// settled means that no answer is missing.
	settled bool
}

// begin starts a sync. It reports whether there are other plugins to ask than
// before, and whether there is anything to do.
func (a *pluginAnswers) begin(s PluginSync, drawers func() []*lua.Drawer) (others, busy bool) {
	if a.generation != s.Generation {
		a.generation = s.Generation
		if now := drawers(); !slices.Equal(now, a.drawers) {
			a.close()
			others, a.drawers, a.drawings, a.settled = true, now, nil, false
			for _, drawer := range now {
				a.drawings = append(a.drawings, drawer.Draw())
			}
		}
	}
	if s.Visible && (others || !a.visible) {
		for _, drawing := range a.drawings {
			drawing.Show()
		}
	} else if !s.Visible {
		a.hide()
	}
	a.visible = s.Visible
	return others, len(a.drawings) > 0 && (s.Visible || !a.settled)
}

func (a *pluginAnswers) hide() {
	a.visible = false
	for _, drawing := range a.drawings {
		drawing.Hide()
	}
}

func (a *pluginAnswers) close() {
	for _, drawing := range a.drawings {
		drawing.Close()
	}
}

// leave ends the syncs for now. Without an answer to keep, it takes the
// question back, so a user who scrolls by does not leave the plugins with work
// nobody needs.
func (a *pluginAnswers) leave(answered bool) {
	if answered {
		a.hide()
		return
	}
	a.close()
	*a = pluginAnswers{}
}

// pluginDrawing is what plugins draw in place of a tool call or a card.
type pluginDrawing struct {
	pluginAnswers
	blocks []*nodes.Block // of the drawings

	pluginLook
	// top is the index of the drawing that shows, and node what it shows.
	top  int
	node *lua.Node
}

// pluginLook is how a drawing looked in the last sync.
type pluginLook struct {
	// drawn means that a plugin draws the item, and bare that it draws all
	// of it, without anything of Crush's around.
	drawn, bare bool
	out         string
}

// hidden reports whether the plugin draws the item as nothing at all.
func (l pluginLook) hidden() bool { return l.bare && l.out == "" }

// sync does the work of [PluginItem.SyncPlugins] for a drawing of subject that
// has width cells.
func (d *pluginDrawing) sync(s PluginSync, sty *styles.Styles, width int, drawers func() []*lua.Drawer, subject func() lua.Subject) (changed bool) {
	others, busy := d.begin(s, drawers)
	if others {
		d.blocks = nil
		for _, drawing := range d.drawings {
			d.blocks = append(d.blocks, nodes.NewBlock(drawing.View, false))
		}
	}
	if !others && !busy {
		return false
	}

	before := d.pluginLook
	d.pluginLook, d.settled = pluginLook{}, true
	for i, drawing := range d.drawings {
		drawing.Set(subject())
		node, ok := drawing.Answer(drawingWidth(drawing, width))
		if node != nil {
			d.top, d.node = i, node
			d.pluginLook = pluginLook{drawn: true, bare: drawing.Bare, out: d.render(sty, width)}
			break
		}
		if !ok {
			// It may still cover the ones after it.
			d.settled = false
			break
		}
	}
	return d.pluginLook != before
}

// drawingWidth returns how much of an item's width a drawing gets. Below
// Crush's header line it lines up with what Crush shows there.
func drawingWidth(drawing *lua.Drawing, width int) int {
	if !drawing.Bare {
		width -= toolBodyLeftPaddingTotal
	}
	return max(width, 1)
}

// render draws what the plugin shows.
func (d *pluginDrawing) render(sty *styles.Styles, width int) string {
	width = drawingWidth(d.drawings[d.top], width)
	if !d.visible {
		// The block would ask the plugin for this width.
		return nodes.Render(sty, d.node, width, 0)
	}
	return d.blocks[d.top].Render(sty, width, 0)
}

func (d *pluginDrawing) leave() { d.pluginAnswers.leave(d.settled || d.drawn) }

// textPatience is how long to wait for a plugin to rewrite a text.
const textPatience = time.Second

// pluginText is a text of a message as plugins want it shown.
type pluginText struct {
	pluginAnswers
	// given is what the drawings are of: the first of the text, and each
	// other of what the one before made of it.
	given []lua.ChatText

	// answer is the last one, and shown what the item shows.
	answer, shown string
	// since is when the wait for the next answer began. An overdue one is
	// not waited for: the text shows as it is until the plugins have caught
	// up with it.
	since   time.Time
	overdue bool
}

// rewritten reports whether plugins have a hand in the text.
func (t *pluginText) rewritten() bool { return len(t.drawings) > 0 }

// of returns what to show for a text of the message.
func (t *pluginText) of(text string) string {
	if t.rewritten() {
		return t.shown
	}
	return text
}

// sync does the work of [PluginItem.SyncPlugins] for source. The text shown can
// be behind while the message is written, but never goes back to an earlier
// one.
func (t *pluginText) sync(s PluginSync, source lua.ChatText) (changed bool) {
	if source.Text == "" && t.generation == 0 {
		return false
	}
	before, waited, seen := t.of(source.Text), !t.settled, t.generation != 0
	others, busy := t.begin(s, func() []*lua.Drawer { return s.Plugins.Rewriters(source.Role) })
	if others {
		*t = pluginText{
			pluginAnswers: t.pluginAnswers,
			given:         make([]lua.ChatText, len(t.drawings)),
			// The user has seen it without these plugins.
			overdue: seen,
		}
		waited = false
	}
	if !busy {
		return t.of(source.Text) != before
	}

	next, answered := source, true
	t.settled = true
	for i, drawing := range t.drawings {
		next.Version = t.given[i].Version
		if next != t.given[i] {
			next.Version++
			t.given[i] = next
			drawing.Set(next)
		}
		text, version := drawing.Rewritten()
		t.settled = t.settled && version == next.Version
		if version == 0 {
			answered, text = false, ""
		}
		next.Text = text
		if !answered {
			break
		}
	}

	switch {
	case t.settled:
		t.overdue = false
	case !waited || next.Text != t.answer:
		t.since = time.Now()
	case time.Since(t.since) > textPatience:
		t.overdue = true
	}
	t.answer, t.shown = next.Text, next.Text
	// A text that is still being written can wait for its first answer. One
	// that was there before would leave a hole.
	if t.overdue || !answered && source.Done {
		t.shown = source.Text
	}
	return t.shown != before
}

func (t *pluginText) leave() { t.pluginAnswers.leave(t.settled || t.answer != "") }

// SyncPlugins implements [PluginItem].
func (t *baseToolMessageItem) SyncPlugins(s PluginSync) (changed bool) {
	drawers := func() []*lua.Drawer { return s.Plugins.ToolDrawers(t.toolCall.Name) }
	subject := func() lua.Subject { return t.pluginCall(s.Plugins.Session()) }
	if !t.drawing.sync(s, t.sty, t.bareWidth(t.itemWidth(s.Width)), drawers, subject) {
		return false
	}
	t.clearCache()
	t.Bump()
	return true
}

// LeavePlugins implements [PluginItem].
func (t *baseToolMessageItem) LeavePlugins() { t.drawing.leave() }

// Hidden implements [list.Hideable].
func (t *baseToolMessageItem) Hidden() bool { return t.drawing.hidden() }

// SpinnerCovered reports whether item has a spinner that cannot be seen because
// a plugin draws the item. Crush's header line has one, but only while the
// input of the call arrives.
func SpinnerCovered(item MessageItem) bool {
	tool, ok := item.(interface{ spinnerCovered() bool })
	return ok && tool.spinnerCovered()
}

func (t *baseToolMessageItem) spinnerCovered() bool {
	return t.drawing.bare || t.drawing.drawn && t.toolCall.Finished
}

// SetExpanded expands or collapses the item.
func (t *baseToolMessageItem) SetExpanded(expanded bool) {
	if t.expandedContent != expanded {
		t.ToggleExpanded()
	}
}

// bareWidth is how much of the item's width is for drawing the call, whoever
// does it.
func (t *baseToolMessageItem) bareWidth(itemWidth int) int {
	if t.hasCappedWidth {
		return cappedMessageWidth(itemWidth)
	}
	return itemWidth
}

// renderDrawing renders the call as a plugin draws it.
func (t *baseToolMessageItem) renderDrawing(itemWidth int) string {
	// The picture of the result is part of what the drawing replaces.
	t.image.cols, t.image.rows = 0, 0
	drawing := t.drawing.render(t.sty, t.bareWidth(itemWidth))
	if t.drawing.bare {
		return drawing
	}
	header := t.renderTool(itemWidth, true)
	if drawing == "" {
		return header
	}
	return joinToolParts(header, indentLines(drawing, toolBodyLeftPaddingTotal))
}

// pluginResult is what plugins get to see of a result. It is kept because it
// takes some work.
type pluginResult struct {
	of             *message.ToolResult
	status, output string
}

// pluginCall returns the call as plugins see it.
func (t *baseToolMessageItem) pluginCall(sessionID string) lua.ChatCall {
	call := lua.ChatCall{
		ID:       t.toolCall.ID,
		Name:     t.toolCall.Name,
		Session:  sessionID,
		Input:    t.toolCall.Input,
		Expanded: t.expandedContent,
		Elapsed:  t.elapsed(),
	}
	if t.result == nil {
		call.Output = t.liveOutput
		switch {
		case t.status == ToolStatusCanceled:
			call.Status = lua.CallCanceled
		case t.status == ToolStatusAwaitingPermission || t.toolCall.StartedAtMs == 0:
			call.Status = lua.CallPending
		default:
			call.Status = lua.CallRunning
		}
		return call
	}
	if t.pluginResult.of != t.result {
		t.pluginResult = pluginResult{of: t.result, status: t.pluginOutcome(), output: t.pluginOutput()}
	}
	call.Status, call.Output, call.Metadata = t.pluginResult.status, t.pluginResult.output, t.result.Metadata
	if took := t.result.FinishedAtMs - t.toolCall.StartedAtMs; t.toolCall.StartedAtMs != 0 && took > 0 {
		call.Elapsed = time.Duration(took) * time.Millisecond
	}
	return call
}

// pluginOutcome says how the call ended.
func (t *baseToolMessageItem) pluginOutcome() string {
	switch t.computeStatus() {
	case ToolStatusSuccess:
		return lua.CallDone
	case ToolStatusCanceled:
		return lua.CallCanceled
	}
	switch toolWarningOutcome(t.result) {
	case message.ToolResultOutcomeCancelled, message.ToolResultOutcomeInterrupted:
		return lua.CallCanceled
	}
	return lua.CallFailed
}

// pluginOutput returns the text of the result, without what some tools add to
// it for the model.
func (t *baseToolMessageItem) pluginOutput() string {
	switch t.toolCall.Name {
	case tools.BashToolName:
		var meta tools.BashResponseMetadata
		_ = json.Unmarshal([]byte(t.result.Metadata), &meta)
		return tools.BashDisplayOutput(t.result.Content, meta)
	case tools.ViewToolName:
		var meta tools.ViewResponseMetadata
		_ = json.Unmarshal([]byte(t.result.Metadata), &meta)
		content, _ := tools.ViewFileContent(t.result.Content, meta)
		return content
	}
	return t.result.Content
}

// SyncPlugins implements [PluginItem].
func (a *AssistantMessageItem) SyncPlugins(s PluginSync) (changed bool) {
	if a.message.IsSummaryMessage {
		return false
	}
	done, reasoning := a.message.IsFinished(), a.message.ReasoningContent()
	thinking := a.thinkingText.sync(s, lua.ChatText{
		Role: lua.ThinkingText, Text: reasoning.Thinking, Done: done || reasoning.FinishedAt != 0,
		ID: a.message.ID, Session: a.message.SessionID,
	})
	answer := a.answerText.sync(s, lua.ChatText{
		Role: lua.AssistantText, Text: plan.StripMarkers(a.message.Content().Text), Done: done,
		ID: a.message.ID, Session: a.message.SessionID,
	})
	if !thinking && !answer {
		return false
	}
	a.Bump()
	return true
}

// LeavePlugins implements [PluginItem].
func (a *AssistantMessageItem) LeavePlugins() {
	a.thinkingText.leave()
	a.answerText.leave()
}

// Hidden implements [list.Hideable]. Plugins can leave nothing of the text.
func (a *AssistantMessageItem) Hidden() bool {
	return a.empty && (a.thinkingText.rewritten() || a.answerText.rewritten())
}

// SyncPlugins implements [PluginItem].
func (m *UserMessageItem) SyncPlugins(s PluginSync) (changed bool) {
	text := m.message.Content().Text
	if m.ID() == PendingUserID || isLoadedSkill(text) || IsChannelMessage(m.message) {
		// A pending message is about to give way to the stored one, which
		// would have to wait for its answer again. The others are drawn
		// from data that nobody typed.
		return false
	}
	if !m.text.sync(s, lua.ChatText{Role: lua.UserText, Text: text, Done: true, ID: m.message.ID, Session: m.message.SessionID}) {
		return false
	}
	m.clearCache()
	m.Bump()
	return true
}

// LeavePlugins implements [PluginItem].
func (m *UserMessageItem) LeavePlugins() { m.text.leave() }

func isLoadedSkill(text string) bool {
	return strings.HasPrefix(strings.TrimSpace(text), "<loaded_skill>")
}

// Hidden implements [list.Hideable]. Plugins can leave nothing of the text.
func (m *UserMessageItem) Hidden() bool {
	return m.text.rewritten() && m.text.shown == "" && len(m.message.BinaryContent()) == 0
}
