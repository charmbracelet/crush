// Package credprompt is the request/response service behind Crush's
// integrated ssh and gpg credential prompts: it publishes a request,
// blocks until a client answers it, and routes each command's prompts to
// the app that ran it by scope.
package credprompt

import (
	"context"
	"errors"
	"sync"

	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/google/uuid"
)

// ScopeEnv tags a Crush-spawned command with the scope of the app that
// ran it, so its ssh and gpg prompts reach that app and no other.
const ScopeEnv = "CRUSH_PROMPT_SCOPE"

// ErrCancelled is returned when the user cancelled the prompt.
var ErrCancelled = errors.New("credential prompt cancelled by user")

// ErrNoPrompter is returned when no client can answer prompts, so
// callers abort or fall back instead of hanging.
var ErrNoPrompter = errors.New("no credential prompt listener available")

// Request is a prompt request a Service can publish.
type Request[R any] interface {
	GetID() string
	// WithDefaults fills in unset fields, using id when the request has none.
	WithDefaults(id string) R
}

// Notification tells clients a prompt of type R was resolved or abandoned, so they dismiss its dialog.
type Notification[R any] struct {
	RequestID string `json:"request_id"`
}

type response struct {
	id        string
	secret    string
	cancelled bool
}

// Service publishes credential prompts and delivers each answer to the
// one caller waiting on it; the secret is never published. One prompt is
// pending at a time and concurrent callers queue for their turn.
type Service[R Request[R]] struct {
	broker             *pubsub.Broker[R]
	notificationBroker *pubsub.Broker[Notification[R]]

	// turn holds a token while a prompt is pending.
	turn chan struct{}

	mu         sync.Mutex
	pending    chan response
	pendingReq R
	notices    map[string]R
	canAnswer  func() bool
}

// New creates a prompt service.
func New[R Request[R]]() *Service[R] {
	s := &Service[R]{
		broker:             pubsub.NewBroker[R](),
		notificationBroker: pubsub.NewBroker[Notification[R]](),
		turn:               make(chan struct{}, 1),
		notices:            make(map[string]R),
	}
	s.canAnswer = func() bool { return s.broker.GetSubscriberCount() > 0 }
	return s
}

// SetCanAnswer replaces the default subscriber check for a client that can answer prompts. Nil-safe.
func (s *Service[R]) SetCanAnswer(canAnswer func() bool) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.canAnswer = canAnswer
}

// Subscribe returns a channel for prompt requests.
func (s *Service[R]) Subscribe(ctx context.Context) <-chan pubsub.Event[R] {
	return s.broker.Subscribe(ctx)
}

// SubscribeNotifications returns a channel for resolution notifications.
func (s *Service[R]) SubscribeNotifications(ctx context.Context) <-chan pubsub.Event[Notification[R]] {
	return s.notificationBroker.Subscribe(ctx)
}

// Pending returns the requests still waiting on the user, for a newly attached client. Nil-safe.
func (s *Service[R]) Pending() []R {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var reqs []R
	if s.pending != nil {
		reqs = append(reqs, s.pendingReq)
	}
	for _, req := range s.notices {
		reqs = append(reqs, req)
	}
	return reqs
}

// Prompt publishes req and blocks until the user answers or cancels it, or ctx ends.
func (s *Service[R]) Prompt(ctx context.Context, req R) (string, error) {
	req, ok := s.stamp(req)
	if !ok {
		return "", ErrNoPrompter
	}

	select {
	case s.turn <- struct{}{}:
	case <-ctx.Done():
		return "", ctx.Err()
	}
	defer func() { <-s.turn }()

	respCh := make(chan response, 1)
	s.mu.Lock()
	s.pending = respCh
	s.pendingReq = req
	s.mu.Unlock()
	defer func() {
		var zero R
		s.mu.Lock()
		s.pending = nil
		s.pendingReq = zero
		s.mu.Unlock()
	}()

	// Losing a prompt to a full buffer would hang the command.
	s.broker.PublishMustDeliver(context.Background(), pubsub.CreatedEvent, req)

	select {
	case resp := <-respCh:
		if resp.cancelled {
			return "", ErrCancelled
		}
		return resp.secret, nil
	case <-ctx.Done():
		// The command went away unanswered: dismiss the stale dialog.
		s.notify(req.GetID())
		return "", ctx.Err()
	}
}

// Notice publishes a request that needs no answer, holding it until ctx ends without taking a turn.
func (s *Service[R]) Notice(ctx context.Context, req R) {
	req, ok := s.stamp(req)
	if !ok {
		return
	}
	id := req.GetID()
	s.mu.Lock()
	s.notices[id] = req
	s.mu.Unlock()
	s.broker.PublishMustDeliver(context.Background(), pubsub.CreatedEvent, req)
	<-ctx.Done()
	s.mu.Lock()
	delete(s.notices, id)
	s.mu.Unlock()
	s.notify(id)
}

// Respond answers the pending prompt id, reporting false when it is not pending. Nil-safe.
func (s *Service[R]) Respond(id, secret string) bool {
	return s.resolve(response{id: id, secret: secret})
}

// Cancel dismisses the pending prompt id, reporting false when it is not pending. Nil-safe.
func (s *Service[R]) Cancel(id string) bool {
	return s.resolve(response{id: id, cancelled: true})
}

// stamp fills in req's defaults, reporting false when nobody can answer it.
func (s *Service[R]) stamp(req R) (R, bool) {
	s.mu.Lock()
	canAnswer := s.canAnswer
	s.mu.Unlock()
	if !canAnswer() {
		return req, false
	}
	return req.WithDefaults(uuid.NewString()), true
}

func (s *Service[R]) notify(id string) {
	s.notificationBroker.Publish(pubsub.UpdatedEvent, Notification[R]{RequestID: id})
}

// resolve delivers at most one response to the matching pending prompt.
func (s *Service[R]) resolve(resp response) bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	ch, ok := s.pending, s.pending != nil && s.pendingReq.GetID() == resp.id
	s.mu.Unlock()
	if !ok {
		return false
	}
	select {
	case ch <- resp:
	default:
		return false
	}
	s.notify(resp.id)
	return true
}

// Registry routes the prompts of commands tagged with a scope (see ScopeEnv) to its service.
type Registry[R Request[R]] struct {
	mu     sync.RWMutex
	scopes map[string]*Service[R]
}

// Register routes scope's prompts to s until the returned func runs.
func (r *Registry[R]) Register(scope string, s *Service[R]) (unregister func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.scopes == nil {
		r.scopes = make(map[string]*Service[R])
	}
	r.scopes[scope] = s
	return func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.scopes[scope] == s {
			delete(r.scopes, scope)
		}
	}
}

// For returns the service registered for scope.
func (r *Registry[R]) For(scope string) (*Service[R], bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	s, ok := r.scopes[scope]
	return s, ok
}
