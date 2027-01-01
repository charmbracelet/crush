package agent

import (
	"slices"
	"sync"

	"github.com/charmbracelet/crush/internal/agent/notify"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/pubsub"
)

// messageQueue holds the calls waiting for each session's agent. It reports
// every change to the prompts a session has waiting, so clients need not
// poll for them.
type messageQueue struct {
	// mu also keeps the reports in the order of the changes.
	mu      sync.Mutex
	queues  map[string]sessionQueue
	changed pubsub.Publisher[notify.QueueChanged]
}

// sessionQueue is one session's waiting calls, and the prompts among them that
// a user sees. labels are those prompts as text.
type sessionQueue struct {
	calls   []SessionAgentCall
	prompts []message.QueuedPrompt
	labels  []string
}

// newMessageQueue returns an empty queue that reports to changed, which may
// be nil.
func newMessageQueue(changed pubsub.Publisher[notify.QueueChanged]) *messageQueue {
	return &messageQueue{queues: make(map[string]sessionQueue), changed: changed}
}

// Get returns the calls waiting for the session and whether it has a queue.
func (q *messageQueue) Get(sessionID string) ([]SessionAgentCall, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	queue, ok := q.queues[sessionID]
	return queue.calls, ok
}

// Prompts returns the prompts waiting for the session that a user sees.
// Hidden continuations are left out, as they are in the transcript.
func (q *messageQueue) Prompts(sessionID string) []message.QueuedPrompt {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.queues[sessionID].prompts
}

// Set replaces the calls waiting for the session.
func (q *messageQueue) Set(sessionID string, calls []SessionAgentCall) {
	next := sessionQueue{calls: calls, labels: make([]string, 0, len(calls))}
	for _, call := range calls {
		if !call.HiddenUserMessage {
			prompt := message.NewQueuedPrompt(call.Prompt, call.Attachments)
			next.prompts = append(next.prompts, prompt)
			next.labels = append(next.labels, prompt.Label())
		}
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	was := q.queues[sessionID]
	q.queues[sessionID] = next
	q.report(sessionID, was, next)
}

// Del removes the session's queue.
func (q *messageQueue) Del(sessionID string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	was := q.queues[sessionID]
	delete(q.queues, sessionID)
	q.report(sessionID, was, sessionQueue{labels: []string{}})
}

// report publishes the session's queue, unless a client sees no difference.
// A queue is set again unchanged at every step of a run that prompts wait
// behind.
func (q *messageQueue) report(sessionID string, was, now sessionQueue) {
	if q.changed == nil || (len(was.calls) == len(now.calls) && slices.Equal(was.labels, now.labels)) {
		return
	}
	q.changed.Publish(pubsub.UpdatedEvent, notify.QueueChanged{
		SessionID: sessionID,
		Count:     len(now.calls),
		Prompts:   now.labels,
	})
}
