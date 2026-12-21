package lsp

import (
	"context"
	"sync"
	"time"

	"github.com/charmbracelet/crush/internal/pubsub"
)

// EventType represents the type of LSP event.
type EventType string

const (
	EventStateChanged       EventType = "state_changed"
	EventDiagnosticsChanged EventType = "diagnostics_changed"
)

// Event represents an event in the LSP system.
type Event struct {
	Type            EventType
	Name            string
	State           ServerState
	Error           error
	DiagnosticCount int
}

// ClientInfo holds information about an LSP client's state.
type ClientInfo struct {
	Name            string
	State           ServerState
	Error           error
	Client          *Client
	DiagnosticCount int
	ConnectedAt     time.Time
}

// SubscribeEvents returns a channel for this manager's LSP events.
func (s *Manager) SubscribeEvents(ctx context.Context) <-chan pubsub.Event[Event] {
	return s.broker.Subscribe(ctx)
}

// States returns the current state of this manager's LSP clients; a nil
// manager has none.
func (s *Manager) States() map[string]ClientInfo {
	if s == nil {
		return map[string]ClientInfo{}
	}
	return s.states.Copy()
}

// State returns the state of one of this manager's LSP clients.
func (s *Manager) State(name string) (ClientInfo, bool) {
	if s == nil {
		return ClientInfo{}, false
	}
	return s.states.Get(name)
}

// updateState records the state of an LSP client and publishes an event.
func (s *Manager) updateState(name string, state ServerState, client *Client, diagnosticCount int) {
	info := ClientInfo{
		Name:            name,
		State:           state,
		Client:          client,
		DiagnosticCount: diagnosticCount,
	}
	if state == StateReady {
		info.ConnectedAt = time.Now()
	} else if existing, ok := s.states.Get(name); ok {
		info.ConnectedAt = existing.ConnectedAt
	}
	s.states.Set(name, info)
	s.broker.Publish(pubsub.UpdatedEvent, Event{
		Type:            EventStateChanged,
		Name:            name,
		State:           state,
		DiagnosticCount: diagnosticCount,
	})
}

// handleClientUpdate records a client's state only when the client or its
// state changed, as it runs for every running server on every Start.
// Servers start in the background, so a start finishing and StopAll may
// report the same client at once; reading its state under stateMu records
// whichever state is the latest.
func (s *Manager) handleClientUpdate(name string, client *Client) {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	if client == nil {
		s.updateState(name, StateUnstarted, nil, 0)
		return
	}
	state := client.GetServerState()
	if s.onClientUpdate != nil {
		s.onClientUpdate(client, state)
	}
	if existing, ok := s.states.Get(name); ok && existing.Client == client {
		if existing.State == state {
			return
		}
		count := 0
		if stateKeepsDiagnostics(state) {
			count = existing.DiagnosticCount
		}
		s.updateState(name, state, client, count)
		return
	}
	client.SetDiagnosticsCallback(s.updateDiagnostics)
	s.updateState(name, state, client, 0)
}

// stateKeepsDiagnostics reports whether a client in the given state may
// still hold live diagnostics; the manager keeps errored servers running.
func stateKeepsDiagnostics(state ServerState) bool {
	switch state {
	case StateStarting, StateReady, StateError:
		return true
	default:
		return false
	}
}

// diagnosticsPublishInterval caps per-server diagnostics events; servers report file by file.
const diagnosticsPublishInterval = 150 * time.Millisecond

// keyedThrottle runs at most one pending call per key, after interval.
type keyedThrottle struct {
	interval time.Duration
	mu       sync.Mutex
	pending  map[string]bool
}

func newKeyedThrottle(interval time.Duration) *keyedThrottle {
	return &keyedThrottle{interval: interval, pending: map[string]bool{}}
}

func (t *keyedThrottle) trigger(key string, fn func()) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.pending[key] {
		return
	}
	t.pending[key] = true
	time.AfterFunc(t.interval, func() {
		t.mu.Lock()
		delete(t.pending, key)
		t.mu.Unlock()
		fn()
	})
}

// updateDiagnostics stores the count now and publishes the latest one at most once per interval.
func (s *Manager) updateDiagnostics(name string, diagnosticCount int) {
	s.stateMu.Lock()
	info, exists := s.states.Get(name)
	if !exists {
		s.stateMu.Unlock()
		return
	}
	info.DiagnosticCount = diagnosticCount
	s.states.Set(name, info)
	s.stateMu.Unlock()
	s.throttle.trigger(name, func() { s.publishDiagnostics(name) })
}

func (s *Manager) publishDiagnostics(name string) {
	info, exists := s.states.Get(name)
	if !exists {
		return
	}
	s.broker.Publish(pubsub.UpdatedEvent, Event{
		Type:            EventDiagnosticsChanged,
		Name:            name,
		State:           info.State,
		Error:           info.Error,
		DiagnosticCount: info.DiagnosticCount,
	})
}
