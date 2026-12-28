package credprompt

import (
	"context"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/stretchr/testify/require"
)

type testRequest struct {
	ID   string
	Kind string
}

func (r testRequest) GetID() string { return r.ID }

func (r testRequest) WithDefaults(id string) testRequest {
	if r.ID == "" {
		r.ID = id
	}
	if r.Kind == "" {
		r.Kind = "password"
	}
	return r
}

func TestRegistryHasNoFallback(t *testing.T) {
	t.Parallel()
	var reg Registry[testRequest]
	a, b := New[testRequest](), New[testRequest]()

	unregisterA := reg.Register("a", a)
	got, ok := reg.For("a")
	require.True(t, ok)
	require.Same(t, a, got)
	_, ok = reg.For("")
	require.False(t, ok, "an untagged request never reaches an app, even the only one")
	_, ok = reg.For("closed")
	require.False(t, ok)

	unregisterB := reg.Register("b", b)
	unregisterA()
	_, ok = reg.For("a")
	require.False(t, ok)
	got, ok = reg.For("b")
	require.True(t, ok)
	require.Same(t, b, got)

	// A stale unregister leaves a newer registration alone.
	reg.Register("b", a)
	unregisterB()
	got, ok = reg.For("b")
	require.True(t, ok)
	require.Same(t, a, got)
}

func TestServicesStayApart(t *testing.T) {
	t.Parallel()
	a, b := New[testRequest](), New[testRequest]()
	subA, subB := a.Subscribe(t.Context()), b.Subscribe(t.Context())

	secret := make(chan string, 1)
	go func() {
		s, _ := a.Prompt(t.Context(), testRequest{ID: "req-a"})
		secret <- s
	}()
	select {
	case ev := <-subA:
		require.Equal(t, testRequest{ID: "req-a", Kind: "password"}, ev.Payload)
	case <-time.After(5 * time.Second):
		t.Fatal("the prompt was never published")
	}
	require.Equal(t, []testRequest{{ID: "req-a", Kind: "password"}}, a.Pending())
	require.Empty(t, b.Pending())
	require.False(t, b.Respond("req-a", "stolen"))
	require.False(t, b.Cancel("req-a"))
	select {
	case ev := <-subB:
		t.Fatalf("the prompt leaked to another service: %+v", ev.Payload)
	default:
	}

	require.True(t, a.Respond("req-a", "s3cret"))
	require.Equal(t, "s3cret", <-secret)
}

func TestCanAnswer(t *testing.T) {
	t.Parallel()
	svc := New[testRequest]()
	_, err := svc.Prompt(t.Context(), testRequest{})
	require.ErrorIs(t, err, ErrNoPrompter, "nobody subscribed")

	_ = svc.Subscribe(t.Context())
	canAnswer := false
	svc.SetCanAnswer(func() bool { return canAnswer })
	_, err = svc.Prompt(t.Context(), testRequest{})
	require.ErrorIs(t, err, ErrNoPrompter, "a subscriber alone is not enough once replaced")

	done := make(chan struct{})
	go func() {
		svc.Notice(t.Context(), testRequest{})
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("a notice nobody can see did not return")
	}
	require.Empty(t, svc.Pending())
}

func TestNilServiceIsSafe(t *testing.T) {
	t.Parallel()
	var svc *Service[testRequest]
	require.False(t, svc.Respond("x", "y"))
	require.False(t, svc.Cancel("x"))
	require.Empty(t, svc.Pending())
	svc.SetCanAnswer(func() bool { return true })
}

func TestServiceResponds(t *testing.T) {
	svc := New[testRequest]()
	ctx := t.Context()
	ch := svc.Subscribe(ctx)

	type result struct {
		secret string
		err    error
	}
	res := make(chan result, 1)
	go func() {
		s, err := svc.Prompt(ctx, testRequest{})
		res <- result{secret: s, err: err}
	}()

	ev := <-ch
	require.Equal(t, "password", ev.Payload.Kind, "defaults are filled in")
	require.NotEmpty(t, ev.Payload.ID)

	require.True(t, svc.Respond(ev.Payload.ID, "s3cret"))
	r := <-res
	require.NoError(t, r.err)
	require.Equal(t, "s3cret", r.secret)

	// Resolving twice reports false.
	require.False(t, svc.Respond(ev.Payload.ID, "again"))
}

func TestServiceCancel(t *testing.T) {
	svc := New[testRequest]()
	ctx := t.Context()
	ch := svc.Subscribe(ctx)

	type result struct {
		secret string
		err    error
	}
	res := make(chan result, 1)
	go func() {
		s, err := svc.Prompt(ctx, testRequest{})
		res <- result{secret: s, err: err}
	}()
	ev := <-ch
	require.True(t, svc.Cancel(ev.Payload.ID))
	r := <-res
	require.ErrorIs(t, r.err, ErrCancelled)
}

func TestServicePublishesNotification(t *testing.T) {
	svc := New[testRequest]()
	ctx := t.Context()
	ch := svc.Subscribe(ctx)
	notifs := svc.SubscribeNotifications(ctx)

	go svc.Prompt(ctx, testRequest{})
	ev := <-ch
	got := make(chan pubsub.Event[Notification[testRequest]], 1)
	go func() {
		got <- <-notifs
	}()
	require.True(t, svc.Respond(ev.Payload.ID, "x"))
	n := <-got
	require.Equal(t, ev.Payload.ID, n.Payload.RequestID)
}

func TestServiceNoSubscribers(t *testing.T) {
	svc := New[testRequest]()
	ctx := t.Context()
	// No subscribers: Prompt must fail fast instead of hanging.
	_, err := svc.Prompt(ctx, testRequest{})
	require.ErrorIs(t, err, ErrNoPrompter)
}

func TestServiceQueuesConcurrentPrompts(t *testing.T) {
	svc := New[testRequest]()
	ctx := t.Context()
	ch := svc.Subscribe(ctx)

	go svc.Prompt(ctx, testRequest{ID: "first"})
	first := <-ch

	second := make(chan string, 1)
	go func() {
		s, _ := svc.Prompt(ctx, testRequest{ID: "second"})
		second <- s
	}()

	// The second prompt waits for the first instead of failing...
	select {
	case ev := <-ch:
		t.Fatalf("second prompt published while the first is pending: %q", ev.Payload.ID)
	case <-time.After(50 * time.Millisecond):
	}
	require.True(t, svc.Respond(first.Payload.ID, "one"))

	// ...then gets its turn.
	ev := <-ch
	require.Equal(t, "second", ev.Payload.ID)
	require.True(t, svc.Respond(ev.Payload.ID, "two"))
	require.Equal(t, "two", <-second)
}

func TestServiceRespectsContext(t *testing.T) {
	svc := New[testRequest]()
	ctx := t.Context()
	ch := svc.Subscribe(ctx)
	notifs := svc.SubscribeNotifications(ctx)

	childCtx, cancel := context.WithCancel(ctx)
	res := make(chan error, 1)
	go func() {
		_, err := svc.Prompt(childCtx, testRequest{})
		res <- err
	}()
	ev := <-ch
	cancel()
	require.ErrorIs(t, <-res, context.Canceled)
	// The abandoned prompt's dialog is dismissed.
	require.Equal(t, ev.Payload.ID, (<-notifs).Payload.RequestID)
}
