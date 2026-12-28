package agent

import (
	"context"
	"errors"
	"iter"
	"log/slog"
	"time"

	"charm.land/fantasy/v2"
)

// defaultRetryAttempts matches v1's DefaultRetryOptions.MaxRetries.
const (
	defaultRetryAttempts = 3
	defaultRetryInitial  = 5 * time.Second
)

// authRefresh remembers the one credential refresh a call may try, so a
// refreshed retry gets a fresh retry budget without refreshing twice.
type authRefresh struct {
	tried bool
	ok    bool
}

// retryOptions configures withRetryModel.
type retryOptions struct {
	onAttempt     func()
	onRetry       func(err error, delay time.Duration)
	onAuthRefresh func(context.Context, *fantasy.Error) error
}

// retryOption sets one behavior of withRetryModel.
type retryOption func(*retryOptions)

// withAttemptNotice reports each attempt right before it is sent.
func withAttemptNotice(fn func()) retryOption {
	return func(o *retryOptions) { o.onAttempt = fn }
}

// withRetryNotice reports each retry before it waits.
func withRetryNotice(fn func(err error, delay time.Duration)) retryOption {
	return func(o *retryOptions) { o.onRetry = fn }
}

// withAuthRefresh refreshes a rejected credential once and retries the call
// with a fresh retry budget. A nil return means the refresh succeeded.
func withAuthRefresh(fn func(context.Context, *fantasy.Error) error) retryOption {
	return func(o *retryOptions) { o.onAuthRefresh = fn }
}

// withRetryModel returns model wrapped with Crush's retry policy: transient
// failures back off and retry, a rejected credential is refreshed once and
// the call restarted with a fresh budget, and a refusal spends the turn's
// refusal budget. The model is resolved through DynamicModel on every attempt
// so a credential refresh reaches the retry.
func withRetryModel(ctx context.Context, model Model, opts ...retryOption) fantasy.Model {
	var o retryOptions
	for _, opt := range opts {
		if opt != nil {
			opt(&o)
		}
	}
	resolve := func(context.Context) (fantasy.Model, error) {
		if o.onAttempt != nil {
			o.onAttempt()
		}
		m := model.latest()
		if m == nil {
			return nil, errors.New("no model configured")
		}
		return m, nil
	}
	return retryModel{ctx: ctx, resolve: resolve, opts: o}
}

type retryModel struct {
	ctx     context.Context
	resolve func(context.Context) (fantasy.Model, error)
	opts    retryOptions
}

// Stream implements [fantasy.Model].
func (m retryModel) Stream(ctx context.Context, req *fantasy.Request) iter.Seq2[fantasy.Event, error] {
	return func(yield func(fantasy.Event, error) bool) {
		if ctx == nil {
			ctx = m.ctx
		}
		auth := &authRefresh{}
		for {
			next := fantasy.WithRetry(m.policy(auth))(fantasy.DynamicModel(m.resolve))
			var streamErr error
			for ev, err := range next.Stream(ctx, req) {
				if err != nil {
					streamErr = err
					break
				}
				if !yield(ev, nil) {
					return
				}
			}
			if streamErr == nil {
				return
			}
			var refused *refusedError
			if errors.As(streamErr, &refused) && refused.IsRetryable() {
				if m.opts.onRetry != nil {
					m.opts.onRetry(streamErr, defaultRetryInitial)
				}
				if !waitRetry(ctx, defaultRetryInitial) {
					yield(fantasy.Event{}, ctx.Err())
					return
				}
				continue
			}
			if auth.ok {
				auth.ok = false
				continue
			}
			fe, ok := errors.AsType[*fantasy.Error](streamErr)
			if !ok || fe.Kind != fantasy.ErrAuth || auth.tried || m.opts.onAuthRefresh == nil || ctx.Err() != nil {
				yield(fantasy.Event{}, streamErr)
				return
			}
			auth.tried = true
			if m.opts.onAuthRefresh(ctx, fe) != nil {
				yield(fantasy.Event{}, streamErr)
				return
			}
		}
	}
}

func (m retryModel) policy(auth *authRefresh) fantasy.RetryPolicy {
	return fantasy.RetryPolicy{
		Attempts: defaultRetryAttempts + 1,
		Delay:    defaultRetryInitial,
		OnRetry: func(ctx context.Context, r fantasy.Retry) *fantasy.Request {
			fe, hasErr := errors.AsType[*fantasy.Error](r.Err)
			if hasErr && fe.Kind == fantasy.ErrAuth && m.opts.onAuthRefresh != nil {
				if auth.tried {
					return nil
				}
				auth.tried = true
				if m.opts.onAuthRefresh(ctx, fe) == nil {
					auth.ok = true
				}
				return nil // Stream restarts with a fresh retry budget
			}
			if !retryable(r.Err) {
				return nil
			}
			delay := r.Delay
			if delay <= 0 {
				delay = defaultRetryInitial << (r.Attempt - 1)
			}
			if m.opts.onRetry != nil {
				m.opts.onRetry(r.Err, delay)
			}
			if r.Delay <= 0 && !waitRetry(ctx, delay) {
				return nil
			}
			return r.Request
		},
	}
}

// generateWithRetry runs a one-shot model call through withRetryModel.
func generateWithRetry(ctx context.Context, model Model, req *fantasy.Request, opts ...retryOption) (*fantasy.Response, error) {
	return fantasy.Generate(ctx, withRetryModel(ctx, model, opts...), req)
}

// retryable reports whether err is worth another attempt.
func retryable(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	if errors.Is(err, fantasy.ErrNoFinish) {
		return true
	}
	var r interface{ IsRetryable() bool }
	if errors.As(err, &r) {
		return r.IsRetryable()
	}
	fe, ok := errors.AsType[*fantasy.Error](err)
	return ok && fe.Retryable()
}

func waitRetry(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}

// setSystem sets the request's system parts: the provider's prefix first,
// then the prompt.
func setSystem(req *fantasy.Request, promptPrefix, system string) {
	if promptPrefix != "" {
		req.System = append(req.System, fantasy.TextPart(promptPrefix))
	}
	if system != "" {
		req.System = append(req.System, fantasy.TextPart(system))
	}
}

// logRetryWarning logs a retry with the readable parts of the error.
func logRetryWarning(err error, delay time.Duration) {
	fields := []any{"retry_delay", delay.String()}
	if err != nil {
		fields = append(fields, "error", err)
		if fe, ok := errors.AsType[*fantasy.Error](err); ok {
			fields = append(fields, "kind", fe.Kind.String(), "status_code", fe.Status)
			if fe.Message != "" {
				fields = append(fields, "message", fe.Message)
			}
		}
	}
	slog.Warn("Provider request failed, retrying", fields...)
}
