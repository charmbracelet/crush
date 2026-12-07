package model

import (
	"image"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/chat"
)

// promptQueue is what the queued messages at the end of the transcript
// show: the user's prompts in the last fetched server queue plus prompts
// submitted behind a busy turn that no fetch has reported yet. Equal-text
// prompts match one to one, so a pending prompt that repeats one already
// queued may briefly under-count until the next fetch.
type promptQueue struct {
	fetched []string
	pending []pendingPrompt
	nextID  uint64
}

// pendingPrompt is a submitted prompt the server queue may not hold yet.
type pendingPrompt struct {
	id      uint64
	prompt  string
	settled bool
}

// Items returns the fetched queue followed by the unreported pending prompts.
func (q *promptQueue) Items() []string {
	if len(q.pending) == 0 {
		return q.fetched
	}
	items := slices.Clone(q.fetched)
	for _, entry := range q.pending {
		items = append(items, entry.prompt)
	}
	return items
}

// Shown returns the number of queued messages shown.
func (q *promptQueue) Shown() int {
	return len(q.fetched) + len(q.pending)
}

// ServerQueued reports whether the server queue holds any of the user's
// prompts. Pending submissions do not count: there is nothing on the server
// to clear yet.
func (q *promptQueue) ServerQueued() bool {
	return len(q.fetched) > 0
}

// SetFetched stores the user's prompts in a fetched queue. Settled pending
// prompts are dropped, as is any pending prompt the fetch reports, since the
// server now owns it.
func (q *promptQueue) SetFetched(fetched []string) {
	q.fetched = slices.DeleteFunc(slices.Clone(fetched), queuedBySystem)
	unmatched := make(map[string]int, len(q.fetched))
	for _, prompt := range q.fetched {
		unmatched[prompt]++
	}
	q.pending = slices.DeleteFunc(q.pending, func(entry pendingPrompt) bool {
		if unmatched[entry.prompt] > 0 {
			unmatched[entry.prompt]--
			return true
		}
		return entry.settled
	})
}

// ClearServer empties the server side after the queue was cleared, along
// with settled submissions.
func (q *promptQueue) ClearServer() {
	q.SetFetched(nil)
}

// Add records a prompt being submitted behind a busy turn and returns its id.
func (q *promptQueue) Add(prompt string) uint64 {
	q.nextID++
	q.pending = append(q.pending, pendingPrompt{id: q.nextID, prompt: prompt})
	return q.nextID
}

// Settle marks a submission as finished. It keeps showing until the next
// fetch, which reports it if the server queued it.
func (q *promptQueue) Settle(id uint64) {
	for idx := range q.pending {
		if q.pending[idx].id == id {
			q.pending[idx].settled = true
		}
	}
}

// Reset empties the queue, pending submissions included.
func (q *promptQueue) Reset() {
	q.fetched = nil
	q.pending = nil
}

// Remove drops the item at index i of Items, which was canceled.
func (q *promptQueue) Remove(i int) {
	if i < len(q.fetched) {
		q.fetched = slices.Delete(slices.Clone(q.fetched), i, i+1)
		return
	}
	if i -= len(q.fetched); i < len(q.pending) {
		q.pending = slices.Delete(q.pending, i, i+1)
	}
}

// queuedBySystem reports whether the system queued prompt, not the user: a
// subagent or background job reporting back, or an event an MCP channel
// pushed. The transcript shows them once the agent reads them.
func queuedBySystem(prompt string) bool {
	if _, ok := message.ParseSubAgentReportPrompt(prompt); ok {
		return true
	}
	return strings.HasPrefix(strings.TrimSpace(prompt), "<channel")
}

// syncQueuedItems makes the queued messages at the end of the transcript
// match the prompt queue. A prompt still queued keeps its item, so its
// markdown renders once. It runs at the tail of every update, which covers
// any path that changed the queue or rebuilt the transcript.
func (m *UI) syncQueuedItems() {
	if m.chat == nil {
		return
	}
	prompts := m.promptQueue.Items()
	shown := m.chat.Queued()
	if slices.EqualFunc(prompts, shown, func(prompt string, item *chat.QueuedUserItem) bool {
		return item.Prompt() == prompt
	}) {
		return
	}
	kept := make(map[string][]*chat.QueuedUserItem, len(shown))
	for _, item := range shown {
		kept[item.Prompt()] = append(kept[item.Prompt()], item)
	}
	items := make([]*chat.QueuedUserItem, len(prompts))
	for i, prompt := range prompts {
		if same := kept[prompt]; len(same) > 0 {
			items[i], kept[prompt] = same[0], same[1:]
			continue
		}
		m.queuedSeq++
		items[i] = chat.NewQueuedUserItem(m.com.Styles, chat.QueuedUserID(m.queuedSeq), prompt)
	}
	m.chat.SetQueued(items)
	if m.chat.Follow() {
		m.chat.ScrollToBottom()
	}
	m.invalidateFrames()
}

// cancelQueued takes the prompt item shows out of the queue. The agent
// tells equal prompts apart by how many come before, so that is what it is
// told; it asks the agent directly, like clearing the queue does, so a
// fetch cannot bring the prompt back in between.
func (m *UI) cancelQueued(item *chat.QueuedUserItem) tea.Cmd {
	if item == nil || !m.hasSession() || m.com.Workspace == nil {
		return nil
	}
	prompts := m.promptQueue.Items()
	i := slices.Index(m.chat.Queued(), item)
	if i < 0 || i >= len(prompts) || prompts[i] != item.Prompt() {
		return nil
	}
	nth := 0
	for _, prompt := range prompts[:i] {
		if prompt == item.Prompt() {
			nth++
		}
	}
	m.com.Workspace.AgentCancelQueuedPrompt(m.session.ID, item.Prompt(), nth)
	m.promptQueue.Remove(i)
	// A fetch started before the cancel must not bring the prompt back;
	// the one below confirms what is left.
	m.invalidatePromptQueue()
	return m.dispatchPromptQueueRefresh()
}

// clearPromptQueue throws away every prompt waiting in the queue.
func (m *UI) clearPromptQueue() {
	if !m.hasSession() || m.com.Workspace == nil {
		return
	}
	m.com.Workspace.AgentClearQueue(m.session.ID)
	m.promptQueue.ClearServer()
	m.promptQueueCheckedAt = time.Now()
	// Bump the queue generation so a fetch started before this clear
	// cannot land and repopulate the queue we just emptied.
	m.invalidatePromptQueue()
}

// queuedHoverable reports whether queued messages show, whose cancel
// buttons light up under the pointer and so take motion reports without a
// button held. An open dialog takes the pointer, so they wait until it
// closes.
func (m *UI) queuedHoverable() bool {
	return m.state == uiChat && m.chat != nil && m.chat.HasQueued() && !m.dialog.HasDialogs()
}

// hoverQueuedCancel lights up the cancel button of the queued prompt under
// the pointer at x, y, and reports whether that changed any.
func (m *UI) hoverQueuedCancel(x, y int) bool {
	if m.chat == nil || !m.chat.HasQueued() {
		return false
	}
	if m.state != uiChat || m.dialog.HasDialogs() || !image.Pt(x, y).In(m.layout.main) {
		x, y = -1, -1
	}
	return m.chat.HoverQueuedCancel(x-m.layout.main.Min.X, y-m.layout.main.Min.Y)
}

// queuedCancelAt returns the queued prompt whose cancel button is at x, y
// on screen, or nil.
func (m *UI) queuedCancelAt(x, y int) *chat.QueuedUserItem {
	if m.state != uiChat || m.chat == nil || !image.Pt(x, y).In(m.layout.main) {
		return nil
	}
	return m.chat.QueuedCancelAt(x-m.layout.main.Min.X, y-m.layout.main.Min.Y)
}
